// Package eventsink delivers platform events to the ingest service.
//
// Ingest is the audit subscriber for an events.Bus: it queues each published
// envelope and posts it to ingest off the publisher's goroutine. Any service
// that owns a bus can attach one; none of them needs its own queue, token
// handling or drop policy.
package eventsink

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/propagation"

	"mcp-runtime/pkg/events"
	"mcp-runtime/pkg/telemetry"
)

const (
	defaultIngestQueueSize = 256
	defaultIngestWorkers   = 4
	defaultIngestTimeout   = 5 * time.Second
)

// Delivery failure reasons passed to IngestObserver.EventDeliveryFailed. The
// set is closed so it is safe as a metric label.
const (
	DeliveryFailureTransport    = "transport"
	DeliveryFailureUnauthorized = "unauthorized"
	DeliveryFailureRejected     = "rejected"
)

// IngestObserver is told about events that never reached ingest, so the
// owning service can count them in its own metrics.
type IngestObserver interface {
	// EventDropped is called when an event is discarded because the queue is
	// full or the subscriber is closed.
	EventDropped()
	// EventDeliveryFailed is called when a post fails. reason is one of the
	// DeliveryFailure constants.
	EventDeliveryFailed(reason string)
}

// IngestConfig configures an Ingest subscriber.
type IngestConfig struct {
	// Name identifies the owning service in log lines and names its tracer
	// ("mcp-runtime/<name>") and delivery span ("<name>.analytics.dispatch").
	Name string
	// URL is the ingest events endpoint. Empty disables the subscriber.
	URL string
	// APIKey, when set, is sent as x-api-key.
	APIKey string
	// Token, when set, supplies a bearer token for each post. An error or an
	// empty token sends the post without one.
	Token func() (string, error)
	// Client performs the posts. Defaults to http.DefaultClient.
	Client *http.Client
	// QueueSize, Workers and Timeout default to 256, 4 and 5s.
	QueueSize int
	Workers   int
	Timeout   time.Duration
	// Observer receives drop and delivery-failure notifications. Optional.
	Observer IngestObserver
	// Logf defaults to log.Printf.
	Logf func(format string, args ...any)
}

type queuedEvent struct {
	envelope     events.Envelope
	traceContext map[string]string
}

// Ingest is the audit subscriber: it delivers every event it is handed to the
// ingest service. Handle only enqueues, so a publisher never waits on the
// network. A full queue or a closed subscriber drops the event and counts the
// drop. Workers post the envelope with the publisher's trace context.
type Ingest struct {
	cfg IngestConfig

	mu      sync.Mutex
	queue   chan queuedEvent
	closed  bool
	once    sync.Once
	workers sync.WaitGroup
	dropped atomic.Uint64
}

// NewIngest returns an Ingest subscriber. Workers start on the first Handle or
// Start call.
func NewIngest(cfg IngestConfig) *Ingest {
	if cfg.QueueSize <= 0 {
		cfg.QueueSize = defaultIngestQueueSize
	}
	if cfg.Workers <= 0 {
		cfg.Workers = defaultIngestWorkers
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = defaultIngestTimeout
	}
	if cfg.Client == nil {
		cfg.Client = http.DefaultClient
	}
	if cfg.Logf == nil {
		cfg.Logf = log.Printf
	}
	if cfg.Name == "" {
		cfg.Name = "events"
	}
	return &Ingest{cfg: cfg}
}

// Start launches the delivery workers. It is safe to call more than once and
// does nothing when the subscriber is disabled or already closed.
func (i *Ingest) Start() {
	if i == nil || i.cfg.URL == "" {
		return
	}
	i.once.Do(func() {
		i.mu.Lock()
		if i.closed {
			i.mu.Unlock()
			return
		}
		i.queue = make(chan queuedEvent, i.cfg.QueueSize)
		queue := (<-chan queuedEvent)(i.queue)
		i.workers.Add(i.cfg.Workers)
		i.mu.Unlock()
		for worker := 0; worker < i.cfg.Workers; worker++ {
			go func() {
				defer i.workers.Done()
				for event := range queue {
					i.deliver(event)
				}
			}()
		}
	})
}

// Close stops accepting events, delivers what is already queued and waits for
// the workers. Later events are dropped and counted.
func (i *Ingest) Close() {
	if i == nil {
		return
	}
	i.mu.Lock()
	if !i.closed {
		i.closed = true
		if i.queue != nil {
			close(i.queue)
			i.queue = nil
		}
	}
	i.mu.Unlock()
	i.workers.Wait()
}

// Dropped reports how many events were discarded.
func (i *Ingest) Dropped() uint64 {
	if i == nil {
		return 0
	}
	return i.dropped.Load()
}

// Handle implements events.Subscriber. It never blocks.
func (i *Ingest) Handle(ctx context.Context, event events.Envelope) {
	if i == nil || i.cfg.URL == "" {
		return
	}
	i.Start()
	item := queuedEvent{envelope: event, traceContext: telemetry.CaptureTraceContext(ctx)}
	i.mu.Lock()
	if i.closed || i.queue == nil {
		i.mu.Unlock()
		i.drop("dispatcher closed", event)
		return
	}
	select {
	case i.queue <- item:
		i.mu.Unlock()
	default:
		i.mu.Unlock()
		i.drop("queue full", event)
	}
}

func (i *Ingest) drop(why string, event events.Envelope) {
	dropped := i.dropped.Add(1)
	if i.cfg.Observer != nil {
		i.cfg.Observer.EventDropped()
	}
	if shouldLogDrop(dropped) {
		i.cfg.Logf("%s analytics %s; dropped event total=%d source=%q event_type=%q", i.cfg.Name, why, dropped, event.Source, event.EventType)
	}
}

// shouldLogDrop samples drop logs at powers of two so a sustained outage does
// not flood the log.
func shouldLogDrop(dropped uint64) bool {
	return dropped != 0 && dropped&(dropped-1) == 0
}

func (i *Ingest) deliver(event queuedEvent) {
	parent := telemetry.ContextWithTraceContext(context.Background(), event.traceContext)
	ctx, cancel := context.WithTimeout(parent, i.cfg.Timeout)
	defer cancel()
	ctx, span := otel.Tracer("mcp-runtime/"+i.cfg.Name).Start(ctx, i.cfg.Name+".analytics.dispatch")
	defer span.End()
	span.SetAttributes(attribute.Bool("mcp.async", true))
	i.Post(ctx, event.envelope)
}

// Post sends one envelope to ingest synchronously. Handle is the normal entry
// point; Post is exported for callers that already run off the request path.
func (i *Ingest) Post(ctx context.Context, event events.Envelope) {
	data, err := json.Marshal(event)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, i.cfg.URL, bytes.NewReader(data))
	if err != nil {
		return
	}
	req.Header.Set("content-type", "application/json")
	if i.cfg.APIKey != "" {
		req.Header.Set("x-api-key", i.cfg.APIKey)
	}
	if i.cfg.Token != nil {
		if token, err := i.cfg.Token(); err != nil {
			i.cfg.Logf("%s analytics service account token unavailable: %v", i.cfg.Name, err)
		} else if token != "" {
			req.Header.Set("authorization", "Bearer "+token)
		}
	}
	otel.GetTextMapPropagator().Inject(ctx, propagation.HeaderCarrier(req.Header))

	resp, err := i.cfg.Client.Do(req)
	if err != nil {
		i.failed(DeliveryFailureTransport)
		i.cfg.Logf("failed to emit %s analytics event to %s: %v", i.cfg.Name, i.cfg.URL, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		reason := DeliveryFailureRejected
		if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
			reason = DeliveryFailureUnauthorized
		}
		i.failed(reason)
		i.cfg.Logf("%s analytics emission failed with status %d to %s", i.cfg.Name, resp.StatusCode, i.cfg.URL)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
}

func (i *Ingest) failed(reason string) {
	if i.cfg.Observer != nil {
		i.cfg.Observer.EventDeliveryFailed(reason)
	}
}
