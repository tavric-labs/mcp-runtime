package eventsink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mcp-runtime/pkg/events"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	"go.opentelemetry.io/otel/trace"
)

type countingObserver struct {
	dropped  atomic.Int64
	mu       sync.Mutex
	failures []string
}

func (o *countingObserver) EventDropped() { o.dropped.Add(1) }
func (o *countingObserver) EventDeliveryFailed(reason string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.failures = append(o.failures, reason)
}
func (o *countingObserver) failureReasons() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.failures...)
}

func TestIngestPostsTheEnvelopeWithCredentials(t *testing.T) {
	t.Parallel()

	type seen struct {
		method, contentType, apiKey, authorization string
		body                                       events.Envelope
	}
	got := make(chan seen, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body events.Envelope
		_ = json.NewDecoder(r.Body).Decode(&body)
		got <- seen{r.Method, r.Header.Get("content-type"), r.Header.Get("x-api-key"), r.Header.Get("authorization"), body}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)

	ingest := NewIngest(IngestConfig{
		URL: server.URL, APIKey: "key", Client: server.Client(),
		Token: func() (string, error) { return "sa-token", nil },
	})
	ingest.Handle(context.Background(), events.Envelope{Source: "platform-api", EventType: "membership.changed", Payload: json.RawMessage(`{"ok":true}`)})
	ingest.Close()

	select {
	case request := <-got:
		if request.method != http.MethodPost || request.contentType != "application/json" || request.apiKey != "key" || request.authorization != "Bearer sa-token" {
			t.Fatalf("request = %+v", request)
		}
		if request.body.Source != "platform-api" || request.body.EventType != "membership.changed" || string(request.body.Payload) != `{"ok":true}` {
			t.Fatalf("body = %+v", request.body)
		}
	default:
		t.Fatal("ingest did not receive the event")
	}
}

func TestIngestCloseDrainsQueuedEvents(t *testing.T) {
	t.Parallel()

	var received atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		received.Add(1)
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)

	ingest := NewIngest(IngestConfig{URL: server.URL, Client: server.Client()})
	for i := 0; i < 3; i++ {
		ingest.Handle(context.Background(), events.Envelope{Source: "svc", EventType: "x"})
	}
	ingest.Close()
	ingest.Close()

	if got := received.Load(); got != 3 {
		t.Fatalf("received = %d, want 3", got)
	}
}

func TestIngestDropsWithoutBlockingWhenTheQueueIsFull(t *testing.T) {
	t.Parallel()

	entered := make(chan struct{}, 8)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		entered <- struct{}{}
		<-release
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)
	t.Cleanup(unblock)

	observer := &countingObserver{}
	var logs []string
	var logMu sync.Mutex
	ingest := NewIngest(IngestConfig{
		Name: "gateway", URL: server.URL, Client: server.Client(), QueueSize: 1, Workers: 1, Observer: observer,
		Logf: func(format string, args ...any) {
			logMu.Lock()
			defer logMu.Unlock()
			logs = append(logs, fmt.Sprintf(format, args...))
		},
	})
	ingest.Handle(context.Background(), events.Envelope{Source: "in-flight", EventType: "x"})
	select {
	case <-entered:
	case <-time.After(5 * time.Second):
		t.Fatal("worker never picked up the first event")
	}
	ingest.Handle(context.Background(), events.Envelope{Source: "queued", EventType: "x"})

	done := make(chan struct{})
	go func() {
		ingest.Handle(context.Background(), events.Envelope{Source: "dropped", EventType: "x"})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Handle() blocked with a full queue")
	}
	if got := ingest.Dropped(); got != 1 {
		t.Fatalf("Dropped() = %d, want 1", got)
	}
	if got := observer.dropped.Load(); got != 1 {
		t.Fatalf("observer drops = %d, want 1", got)
	}
	logMu.Lock()
	if len(logs) != 1 || logs[0] != `gateway analytics queue full; dropped event total=1 source="dropped" event_type="x"` {
		t.Fatalf("logs = %v", logs)
	}
	logMu.Unlock()
	unblock()
	ingest.Close()
}

func TestIngestDropsAfterClose(t *testing.T) {
	t.Parallel()

	observer := &countingObserver{}
	ingest := NewIngest(IngestConfig{URL: "http://ingest.invalid", Observer: observer, Logf: func(string, ...any) {}})
	ingest.Close()
	ingest.Handle(context.Background(), events.Envelope{Source: "closed", EventType: "x"})

	if ingest.Dropped() != 1 || observer.dropped.Load() != 1 {
		t.Fatalf("drops = %d observer = %d, want 1 and 1", ingest.Dropped(), observer.dropped.Load())
	}
}

func TestIngestWithoutURLIsDisabled(t *testing.T) {
	t.Parallel()

	observer := &countingObserver{}
	ingest := NewIngest(IngestConfig{Observer: observer})
	ingest.Handle(context.Background(), events.Envelope{Source: "svc", EventType: "x"})
	ingest.Close()
	if ingest.Dropped() != 0 || observer.dropped.Load() != 0 {
		t.Fatal("a disabled ingest subscriber must ignore events, not count drops")
	}
}

func TestIngestReportsDeliveryFailures(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct {
		name   string
		status int
		want   string
	}{
		{"unauthorized", http.StatusUnauthorized, "unauthorized"},
		{"forbidden", http.StatusForbidden, "unauthorized"},
		{"rejected", http.StatusBadRequest, "rejected"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(tc.status) }))
			t.Cleanup(server.Close)
			observer := &countingObserver{}
			ingest := NewIngest(IngestConfig{URL: server.URL, Client: server.Client(), Observer: observer, Logf: func(string, ...any) {}})
			ingest.Post(context.Background(), events.Envelope{Source: "svc", EventType: "x"})
			if got := observer.failureReasons(); len(got) != 1 || got[0] != tc.want {
				t.Fatalf("failures = %v, want [%s]", got, tc.want)
			}
		})
	}

	t.Run("transport", func(t *testing.T) {
		t.Parallel()
		observer := &countingObserver{}
		client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, errors.New("down") })}
		ingest := NewIngest(IngestConfig{URL: "http://ingest.invalid", Client: client, Observer: observer, Logf: func(string, ...any) {}})
		ingest.Post(context.Background(), events.Envelope{Source: "svc", EventType: "x"})
		if got := observer.failureReasons(); len(got) != 1 || got[0] != "transport" {
			t.Fatalf("failures = %v, want [transport]", got)
		}
	})
}

func TestIngestSendsWithoutBearerWhenTheTokenIsUnavailable(t *testing.T) {
	t.Parallel()

	authorization := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authorization <- r.Header.Get("authorization")
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)

	ingest := NewIngest(IngestConfig{
		URL: server.URL, Client: server.Client(), Logf: func(string, ...any) {},
		Token: func() (string, error) { return "", errors.New("unreadable") },
	})
	ingest.Post(context.Background(), events.Envelope{Source: "svc", EventType: "x"})
	if got := <-authorization; got != "" {
		t.Fatalf("authorization = %q, want none", got)
	}
}

func TestIngestCarriesThePublishersTraceToTheAsyncPost(t *testing.T) {
	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })

	traceparents := make(chan string, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceparents <- r.Header.Get("traceparent")
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(server.Close)

	traceID := trace.TraceID{16, 15, 14, 13, 12, 11, 10, 9, 8, 7, 6, 5, 4, 3, 2, 1}
	ctx := trace.ContextWithSpanContext(context.Background(), trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: traceID, SpanID: trace.SpanID{1, 3, 5, 7, 9, 11, 13, 15}, TraceFlags: trace.FlagsSampled,
	}))
	ingest := NewIngest(IngestConfig{URL: server.URL, Client: server.Client()})
	ingest.Handle(ctx, events.Envelope{Source: "svc", EventType: "x"})
	ingest.Close()

	select {
	case traceparent := <-traceparents:
		if !strings.Contains(traceparent, traceID.String()) {
			t.Fatalf("traceparent = %q, want trace ID %s", traceparent, traceID)
		}
	default:
		t.Fatal("ingest did not receive the event")
	}
}

func TestShouldLogDropSamplesPowersOfTwo(t *testing.T) {
	t.Parallel()

	for dropped, want := range map[uint64]bool{0: false, 1: true, 2: true, 3: false, 4: true, 7: false, 8: true} {
		if got := shouldLogDrop(dropped); got != want {
			t.Fatalf("shouldLogDrop(%d) = %v, want %v", dropped, got, want)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
