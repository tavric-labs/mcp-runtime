package events

import (
	"context"
	"testing"
)

type ctxKey struct{}

func TestBusDeliversToEverySubscriberBeforePublishReturns(t *testing.T) {
	t.Parallel()

	bus := NewBus()
	var order []string
	bus.Subscribe(SubscriberFunc(func(ctx context.Context, event Envelope) {
		order = append(order, "first:"+event.EventType+":"+ctx.Value(ctxKey{}).(string))
	}))
	bus.Subscribe(SubscriberFunc(func(_ context.Context, event Envelope) {
		order = append(order, "second:"+event.EventType)
	}))

	bus.Publish(context.WithValue(context.Background(), ctxKey{}, "request"), Envelope{Source: "svc", EventType: "mcp.request"})

	want := []string{"first:mcp.request:request", "second:mcp.request"}
	if len(order) != len(want) || order[0] != want[0] || order[1] != want[1] {
		t.Fatalf("delivery = %v, want %v", order, want)
	}
}

func TestBusWithoutSubscribersAndNilBusAreNoOps(t *testing.T) {
	t.Parallel()

	NewBus().Publish(context.Background(), Envelope{Source: "svc", EventType: "x"})
	var bus *Bus
	bus.Publish(context.Background(), Envelope{Source: "svc", EventType: "x"})
}

func TestBusIgnoresNilSubscriber(t *testing.T) {
	t.Parallel()

	bus := NewBus()
	bus.Subscribe(nil)
	bus.Publish(context.Background(), Envelope{Source: "svc", EventType: "x"})
}
