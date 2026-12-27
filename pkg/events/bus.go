package events

import (
	"context"
	"sync"
)

// Subscriber receives every event published on a Bus. Handle runs on the
// publisher's goroutine, before Publish returns, so it must not block: do the
// slow work (a network post, a disk write) on a queue of its own.
type Subscriber interface {
	Handle(ctx context.Context, event Envelope)
}

// SubscriberFunc adapts a function to Subscriber.
type SubscriberFunc func(ctx context.Context, event Envelope)

// Handle calls f.
func (f SubscriberFunc) Handle(ctx context.Context, event Envelope) { f(ctx, event) }

// Bus is a process-local event bus. Each service owns one. A publisher builds
// an Envelope and calls Publish; it does not know who consumes the event or
// how it leaves the process. Kafka, behind ingest, stays the cross-process bus.
type Bus struct {
	mu          sync.RWMutex
	subscribers []Subscriber
}

// NewBus returns an empty bus.
func NewBus() *Bus { return &Bus{} }

// Subscribe registers a subscriber for every later Publish. A nil subscriber
// is ignored.
func (b *Bus) Subscribe(subscriber Subscriber) {
	if b == nil || subscriber == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.subscribers = append(b.subscribers, subscriber)
}

// Publish hands the event to each subscriber in subscription order, on the
// caller's goroutine. The context is the publisher's: a subscriber can read the
// active trace from it. Publishing on a nil bus does nothing.
func (b *Bus) Publish(ctx context.Context, event Envelope) {
	if b == nil {
		return
	}
	b.mu.RLock()
	subscribers := b.subscribers
	b.mu.RUnlock()
	for _, subscriber := range subscribers {
		subscriber.Handle(ctx, event)
	}
}
