package main

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/propagation"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"mcp-runtime/pkg/events"
)

// The batcher's consumer-side interfaces must stay satisfiable by the concrete
// Kafka reader that main() wires in.
var _ offsetCommitter = (*kafka.Reader)(nil)

type insertCall struct {
	envelopes   []events.Envelope
	ctxErr      error
	hasDeadline bool
}

// fakeEventStore records every InsertEvents call. The batch slice is copied
// because the batcher reuses its backing array after a successful flush.
type fakeEventStore struct {
	mu    sync.Mutex
	err   error
	calls []insertCall
}

func (s *fakeEventStore) InsertEvents(ctx context.Context, batch []events.Envelope) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, hasDeadline := ctx.Deadline()
	s.calls = append(s.calls, insertCall{
		envelopes:   append([]events.Envelope(nil), batch...),
		ctxErr:      ctx.Err(),
		hasDeadline: hasDeadline,
	})
	return s.err
}

func (s *fakeEventStore) setErr(err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.err = err
}

func (s *fakeEventStore) inserts() []insertCall {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]insertCall(nil), s.calls...)
}

// fakeOffsetCommitter records every CommitMessages call and how many inserts
// the store had seen when the commit happened.
type fakeOffsetCommitter struct {
	mu             sync.Mutex
	err            error
	store          *fakeEventStore
	calls          [][]kafka.Message
	insertsAtCalls []int
}

func (c *fakeOffsetCommitter) CommitMessages(_ context.Context, msgs ...kafka.Message) error {
	insertsSoFar := 0
	if c.store != nil {
		insertsSoFar = len(c.store.inserts())
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.calls = append(c.calls, append([]kafka.Message(nil), msgs...))
	c.insertsAtCalls = append(c.insertsAtCalls, insertsSoFar)
	return c.err
}

func (c *fakeOffsetCommitter) commits() [][]kafka.Message {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([][]kafka.Message(nil), c.calls...)
}

func newTestBatcher(t *testing.T, batchSize int) (*batcher, *fakeEventStore, *fakeOffsetCommitter, *recordedSpans) {
	t.Helper()
	tracer, recorder := newRecordingTracer(t)
	store := &fakeEventStore{}
	committer := &fakeOffsetCommitter{store: store}
	return newBatcher(store, committer, tracer, batchSize), store, committer, &recordedSpans{ended: recorder.Ended}
}

type recordedSpans struct {
	ended func() []sdktrace.ReadOnlySpan
}

func (r *recordedSpans) named(name string) []sdktrace.ReadOnlySpan {
	var out []sdktrace.ReadOnlySpan
	for _, span := range r.ended() {
		if span.Name() == name {
			out = append(out, span)
		}
	}
	return out
}

func testEventMessage(offset int64, marker string) kafka.Message {
	return kafka.Message{
		Topic:     "mcp.events",
		Partition: 0,
		Offset:    offset,
		Value: []byte(fmt.Sprintf(
			`{"timestamp":"2026-01-02T03:04:05Z","source":"mcp-gateway","event_type":"mcp.request","payload":{"marker":%q}}`, marker)),
	}
}

func envelopeMarkers(envelopes []events.Envelope) []string {
	out := make([]string, 0, len(envelopes))
	for _, envelope := range envelopes {
		out = append(out, string(envelope.Payload))
	}
	return out
}

func messageOffsets(msgs []kafka.Message) []int64 {
	out := make([]int64, 0, len(msgs))
	for _, msg := range msgs {
		out = append(out, msg.Offset)
	}
	return out
}

func hasExceptionEvent(span sdktrace.ReadOnlySpan) bool {
	for _, event := range span.Events() {
		if event.Name == "exception" {
			return true
		}
	}
	return false
}

func TestBatcherFlushesAtBatchSize(t *testing.T) {
	b, store, committer, spans := newTestBatcher(t, 3)
	ctx := context.Background()

	b.add(ctx, testEventMessage(10, "a"))
	b.add(ctx, testEventMessage(11, "b"))
	if got := len(store.inserts()); got != 0 {
		t.Fatalf("inserts before batch size reached = %d, want 0", got)
	}
	b.add(ctx, testEventMessage(12, "c"))

	inserts := store.inserts()
	if len(inserts) != 1 {
		t.Fatalf("inserts = %d, want exactly 1", len(inserts))
	}
	wantMarkers := []string{`{"marker":"a"}`, `{"marker":"b"}`, `{"marker":"c"}`}
	if got := envelopeMarkers(inserts[0].envelopes); !reflect.DeepEqual(got, wantMarkers) {
		t.Fatalf("inserted payloads = %v, want %v", got, wantMarkers)
	}
	commits := committer.commits()
	if len(commits) != 1 {
		t.Fatalf("commits = %d, want exactly 1", len(commits))
	}
	if got := messageOffsets(commits[0]); !reflect.DeepEqual(got, []int64{10, 11, 12}) {
		t.Fatalf("committed offsets = %v, want [10 11 12]", got)
	}
	if committer.insertsAtCalls[0] != 1 {
		t.Fatalf("commit happened after %d inserts, want it after the insert", committer.insertsAtCalls[0])
	}
	if len(b.batch) != 0 || len(b.batchMessages) != 0 || len(b.batchSpanContexts) != 0 {
		t.Fatalf("batch not cleared after flush: %d envelopes, %d messages, %d span contexts",
			len(b.batch), len(b.batchMessages), len(b.batchSpanContexts))
	}

	if got := len(spans.named("kafka.consume")); got != 3 {
		t.Fatalf("kafka.consume spans = %d, want 3", got)
	}
	batchSpans := spans.named("clickhouse.insert_batch")
	if len(batchSpans) != 1 {
		t.Fatalf("clickhouse.insert_batch spans = %d, want 1", len(batchSpans))
	}
	batchAttrs := attributeMap(batchSpans[0].Attributes())
	if got := batchAttrs["batch.size"].AsInt64(); got != 3 {
		t.Errorf("insert_batch batch.size = %d, want 3", got)
	}
	if got := batchAttrs["kafka.batch.message_count"].AsInt64(); got != 3 {
		t.Errorf("insert_batch kafka.batch.message_count = %d, want 3", got)
	}
	if got := batchAttrs["kafka.offset_ranges"].AsString(); got != "mcp.events/0:10-12" {
		t.Errorf("insert_batch kafka.offset_ranges = %q, want mcp.events/0:10-12", got)
	}
	if batchSpans[0].SpanKind() != trace.SpanKindClient {
		t.Errorf("insert_batch span kind = %v, want client", batchSpans[0].SpanKind())
	}
	eventSpans := spans.named("clickhouse.insert_event")
	if len(eventSpans) != 3 {
		t.Fatalf("clickhouse.insert_event spans = %d, want 3", len(eventSpans))
	}
	for _, span := range eventSpans {
		if got := attributeMap(span.Attributes())["batch.size"].AsInt64(); got != 3 {
			t.Errorf("insert_event batch.size = %d, want 3", got)
		}
	}
}

func TestBatcherInsertFailureKeepsBatchAndSkipsCommit(t *testing.T) {
	b, store, committer, spans := newTestBatcher(t, 10)
	ctx := context.Background()
	store.setErr(errors.New("clickhouse down"))

	b.add(ctx, testEventMessage(1, "a"))
	b.add(ctx, testEventMessage(2, "b"))
	b.flush(ctx)

	if got := len(store.inserts()); got != 1 {
		t.Fatalf("inserts = %d, want 1", got)
	}
	if got := len(committer.commits()); got != 0 {
		t.Fatalf("commits after failed insert = %d, want 0", got)
	}
	if len(b.batch) != 2 || len(b.batchMessages) != 2 || len(b.batchSpanContexts) != 2 {
		t.Fatalf("batch not retained after failed insert: %d envelopes, %d messages, %d span contexts",
			len(b.batch), len(b.batchMessages), len(b.batchSpanContexts))
	}
	batchSpans := spans.named("clickhouse.insert_batch")
	if len(batchSpans) != 1 || !hasExceptionEvent(batchSpans[0]) {
		t.Fatalf("failed insert_batch span should be ended with a recorded error; spans=%d", len(batchSpans))
	}
	for _, span := range spans.named("clickhouse.insert_event") {
		if !hasExceptionEvent(span) {
			t.Errorf("insert_event span for failed insert has no recorded error")
		}
	}

	store.setErr(nil)
	b.flush(ctx)

	inserts := store.inserts()
	if len(inserts) != 2 {
		t.Fatalf("inserts after retry = %d, want 2", len(inserts))
	}
	if !reflect.DeepEqual(inserts[0].envelopes, inserts[1].envelopes) {
		t.Fatalf("retry inserted %v, want the same envelopes as the failed attempt %v",
			inserts[1].envelopes, inserts[0].envelopes)
	}
	commits := committer.commits()
	if len(commits) != 1 {
		t.Fatalf("commits after successful retry = %d, want 1", len(commits))
	}
	if got := messageOffsets(commits[0]); !reflect.DeepEqual(got, []int64{1, 2}) {
		t.Fatalf("committed offsets = %v, want [1 2]", got)
	}
	if len(b.batch) != 0 {
		t.Fatalf("batch length after successful retry = %d, want 0", len(b.batch))
	}
}

// Pins current behaviour: a failed offset commit is logged and recorded on the
// span, but the already-inserted batch is still cleared and not retried.
func TestBatcherCommitFailureClearsBatch(t *testing.T) {
	b, store, committer, spans := newTestBatcher(t, 10)
	ctx := context.Background()
	committer.err = errors.New("rebalance in progress")

	b.add(ctx, testEventMessage(1, "a"))
	b.add(ctx, testEventMessage(2, "b"))
	b.flush(ctx)

	if got := len(store.inserts()); got != 1 {
		t.Fatalf("inserts = %d, want 1", got)
	}
	if got := len(committer.commits()); got != 1 {
		t.Fatalf("commit attempts = %d, want 1", got)
	}
	if len(b.batch) != 0 || len(b.batchMessages) != 0 || len(b.batchSpanContexts) != 0 {
		t.Fatalf("batch not cleared after commit failure: %d envelopes, %d messages, %d span contexts",
			len(b.batch), len(b.batchMessages), len(b.batchSpanContexts))
	}
	batchSpans := spans.named("clickhouse.insert_batch")
	if len(batchSpans) != 1 || !hasExceptionEvent(batchSpans[0]) {
		t.Fatalf("insert_batch span should record the commit error; spans=%d", len(batchSpans))
	}
	for _, span := range spans.named("clickhouse.insert_event") {
		if hasExceptionEvent(span) {
			t.Errorf("insert_event span records an error although the insert succeeded")
		}
	}

	b.flush(ctx)
	if got := len(store.inserts()); got != 1 {
		t.Fatalf("inserts after second flush = %d, want still 1 (no re-insert)", got)
	}
	if got := len(committer.commits()); got != 1 {
		t.Fatalf("commit attempts after second flush = %d, want still 1 (no commit retry)", got)
	}
}

func TestBatcherInvalidJSONCommittedNotInserted(t *testing.T) {
	b, store, committer, spans := newTestBatcher(t, 10)
	ctx := context.Background()

	b.add(ctx, testEventMessage(1, "a"))
	invalid := kafka.Message{Topic: "mcp.events", Partition: 0, Offset: 2, Value: []byte(`{not json`)}
	b.add(ctx, invalid)

	// Pins current behaviour: the invalid message's offset is committed
	// immediately, before the earlier pending event has been inserted.
	commits := committer.commits()
	if len(commits) != 1 {
		t.Fatalf("commits after invalid message = %d, want 1", len(commits))
	}
	if got := messageOffsets(commits[0]); !reflect.DeepEqual(got, []int64{2}) {
		t.Fatalf("committed offsets = %v, want only the invalid message [2]", got)
	}
	if committer.insertsAtCalls[0] != 0 {
		t.Fatalf("invalid message commit happened after %d inserts, want 0", committer.insertsAtCalls[0])
	}
	if got := len(store.inserts()); got != 0 {
		t.Fatalf("inserts after invalid message = %d, want 0", got)
	}
	if len(b.batch) != 1 || len(b.batchMessages) != 1 || len(b.batchSpanContexts) != 1 {
		t.Fatalf("pending batch = %d envelopes, %d messages, %d span contexts; want only the valid event",
			len(b.batch), len(b.batchMessages), len(b.batchSpanContexts))
	}
	consumeSpans := spans.named("kafka.consume")
	if len(consumeSpans) != 2 {
		t.Fatalf("kafka.consume spans = %d, want 2", len(consumeSpans))
	}
	if hasExceptionEvent(consumeSpans[0]) || !hasExceptionEvent(consumeSpans[1]) {
		t.Fatalf("only the invalid message's kafka.consume span should record an error")
	}

	b.flush(ctx)

	inserts := store.inserts()
	if len(inserts) != 1 {
		t.Fatalf("inserts after flush = %d, want 1", len(inserts))
	}
	if got := envelopeMarkers(inserts[0].envelopes); !reflect.DeepEqual(got, []string{`{"marker":"a"}`}) {
		t.Fatalf("inserted payloads = %v, want only the valid event", got)
	}
	commits = committer.commits()
	if len(commits) != 2 {
		t.Fatalf("commits after flush = %d, want 2", len(commits))
	}
	if got := messageOffsets(commits[1]); !reflect.DeepEqual(got, []int64{1}) {
		t.Fatalf("flush committed offsets = %v, want [1]", got)
	}
}

func TestBatcherInvalidJSONOnlyNeverInserts(t *testing.T) {
	b, store, committer, _ := newTestBatcher(t, 1)
	ctx := context.Background()

	b.add(ctx, kafka.Message{Topic: "mcp.events", Offset: 7, Value: []byte(`nope`)})
	b.flush(ctx)

	if got := len(store.inserts()); got != 0 {
		t.Fatalf("inserts = %d, want 0", got)
	}
	if got := len(committer.commits()); got != 1 {
		t.Fatalf("commits = %d, want 1", got)
	}
}

func TestBatcherStampsTimestampAndTraceIDFromHeaders(t *testing.T) {
	previous := otel.GetTextMapPropagator()
	otel.SetTextMapPropagator(propagation.TraceContext{})
	t.Cleanup(func() { otel.SetTextMapPropagator(previous) })

	b, store, _, spans := newTestBatcher(t, 10)
	ctx := context.Background()

	traceID := trace.TraceID{48, 47, 46, 45, 44, 43, 42, 41, 40, 39, 38, 37, 36, 35, 34, 33}
	parentSpanID := trace.SpanID{3, 6, 9, 12, 15, 18, 21, 24}
	traceparent := "00-" + traceID.String() + "-" + parentSpanID.String() + "-01"

	before := time.Now().UTC()
	b.add(ctx, kafka.Message{
		Topic:   "mcp.events",
		Offset:  1,
		Headers: []kafka.Header{{Key: "traceparent", Value: []byte(traceparent)}},
		Value:   []byte(`{"source":"mcp-gateway","event_type":"mcp.request","trace_id":"stale","payload":{"marker":"traced"}}`),
	})
	b.add(ctx, testEventMessage(2, "untraced"))
	after := time.Now().UTC()
	b.flush(ctx)

	inserts := store.inserts()
	if len(inserts) != 1 || len(inserts[0].envelopes) != 2 {
		t.Fatalf("inserts = %+v, want one insert of 2 envelopes", inserts)
	}
	traced, untraced := inserts[0].envelopes[0], inserts[0].envelopes[1]

	if traced.TraceID != traceID.String() {
		t.Errorf("trace_id = %q, want the traceparent trace ID %s", traced.TraceID, traceID)
	}
	stamped, err := time.Parse(time.RFC3339Nano, traced.Timestamp)
	if err != nil {
		t.Fatalf("stamped timestamp %q is not RFC3339Nano: %v", traced.Timestamp, err)
	}
	if stamped.Before(before) || stamped.After(after) {
		t.Errorf("stamped timestamp %s outside processing window [%s, %s]", stamped, before, after)
	}
	if untraced.Timestamp != "2026-01-02T03:04:05Z" {
		t.Errorf("existing timestamp rewritten to %q", untraced.Timestamp)
	}

	consumeSpans := spans.named("kafka.consume")
	if len(consumeSpans) != 2 {
		t.Fatalf("kafka.consume spans = %d, want 2", len(consumeSpans))
	}
	tracedConsume, untracedConsume := consumeSpans[0], consumeSpans[1]
	if tracedConsume.SpanContext().TraceID() != traceID {
		t.Errorf("kafka.consume trace ID = %s, want %s", tracedConsume.SpanContext().TraceID(), traceID)
	}
	if tracedConsume.Parent().SpanID() != parentSpanID || !tracedConsume.Parent().IsRemote() {
		t.Errorf("kafka.consume parent = %v, want remote span %s", tracedConsume.Parent(), parentSpanID)
	}
	if tracedConsume.SpanKind() != trace.SpanKindConsumer {
		t.Errorf("kafka.consume span kind = %v, want consumer", tracedConsume.SpanKind())
	}
	consumeAttrs := attributeMap(tracedConsume.Attributes())
	if consumeAttrs["kafka.topic"].AsString() != "mcp.events" || consumeAttrs["kafka.offset"].AsInt64() != 1 || consumeAttrs["kafka.partition"].AsInt64() != 0 {
		t.Errorf("kafka.consume attributes = %v", consumeAttrs)
	}
	// A message without trace headers starts its own trace at kafka.consume and
	// the stored event is stamped with that new trace ID.
	if untracedConsume.SpanContext().TraceID() == traceID || untracedConsume.Parent().IsValid() {
		t.Errorf("untraced kafka.consume span should be a new root trace")
	}
	if untraced.TraceID != untracedConsume.SpanContext().TraceID().String() {
		t.Errorf("untraced trace_id = %q, want kafka.consume trace %s", untraced.TraceID, untracedConsume.SpanContext().TraceID())
	}

	eventSpans := spans.named("clickhouse.insert_event")
	if len(eventSpans) != 2 {
		t.Fatalf("clickhouse.insert_event spans = %d, want 2", len(eventSpans))
	}
	if eventSpans[0].SpanContext().TraceID() != traceID || eventSpans[0].Parent().SpanID() != tracedConsume.SpanContext().SpanID() {
		t.Errorf("first insert_event span is not a child of the traced kafka.consume span")
	}
	if eventSpans[1].Parent().SpanID() != untracedConsume.SpanContext().SpanID() {
		t.Errorf("second insert_event span is not a child of the untraced kafka.consume span")
	}
	batchSpans := spans.named("clickhouse.insert_batch")
	if len(batchSpans) != 1 {
		t.Fatalf("clickhouse.insert_batch spans = %d, want 1", len(batchSpans))
	}
	// The batch span joins the first event's trace and links the others.
	if batchSpans[0].SpanContext().TraceID() != traceID || batchSpans[0].Parent().SpanID() != tracedConsume.SpanContext().SpanID() {
		t.Errorf("insert_batch span is not a child of the first kafka.consume span")
	}
	links := batchSpans[0].Links()
	if len(links) != 1 || links[0].SpanContext.SpanID() != untracedConsume.SpanContext().SpanID() {
		t.Errorf("insert_batch links = %v, want one link to the second kafka.consume span", links)
	}
}

// loopHarness runs batcher.run on unbuffered channels so every send is a
// synchronisation point: a completed send means the loop finished handling
// everything sent before it and is back in its select.
type loopHarness struct {
	t      *testing.T
	cancel context.CancelFunc
	msgs   chan kafka.Message
	errs   chan error
	ticks  chan time.Time
	done   chan struct{}
}

func startLoop(t *testing.T, b *batcher) *loopHarness {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := &loopHarness{
		t:      t,
		cancel: cancel,
		msgs:   make(chan kafka.Message),
		errs:   make(chan error),
		ticks:  make(chan time.Time),
		done:   make(chan struct{}),
	}
	go func() {
		defer close(h.done)
		b.run(ctx, h.msgs, h.errs, h.ticks)
	}()
	t.Cleanup(h.stop)
	return h
}

func (h *loopHarness) send(msg kafka.Message) {
	h.t.Helper()
	select {
	case h.msgs <- msg:
	case <-time.After(5 * time.Second):
		h.t.Fatalf("loop did not accept message at offset %d", msg.Offset)
	}
}

func (h *loopHarness) tick() {
	h.t.Helper()
	select {
	case h.ticks <- time.Now():
	case <-time.After(5 * time.Second):
		h.t.Fatal("loop did not accept tick")
	}
}

// sync returns once the loop has fully handled everything sent earlier. The
// error branch only logs, so it does not disturb the batch.
func (h *loopHarness) sync() {
	h.t.Helper()
	select {
	case h.errs <- errors.New("test sync"):
	case <-time.After(5 * time.Second):
		h.t.Fatal("loop did not reach its select")
	}
}

func (h *loopHarness) stop() {
	h.cancel()
	select {
	case <-h.done:
	case <-time.After(5 * time.Second):
		h.t.Error("loop did not return after context cancellation")
	}
}

func TestBatcherFlushesOnTickBelowSize(t *testing.T) {
	b, store, committer, _ := newTestBatcher(t, 10)
	h := startLoop(t, b)

	h.tick()
	h.sync()
	if got := len(store.inserts()); got != 0 {
		t.Fatalf("inserts after empty tick = %d, want 0", got)
	}
	if got := len(committer.commits()); got != 0 {
		t.Fatalf("commits after empty tick = %d, want 0", got)
	}

	h.send(testEventMessage(1, "a"))
	h.send(testEventMessage(2, "b"))
	h.sync()
	if got := len(store.inserts()); got != 0 {
		t.Fatalf("inserts below batch size before tick = %d, want 0", got)
	}

	h.tick()
	h.sync()
	inserts := store.inserts()
	if len(inserts) != 1 {
		t.Fatalf("inserts after tick = %d, want 1", len(inserts))
	}
	if got := envelopeMarkers(inserts[0].envelopes); !reflect.DeepEqual(got, []string{`{"marker":"a"}`, `{"marker":"b"}`}) {
		t.Fatalf("inserted payloads = %v, want a then b", got)
	}
	commits := committer.commits()
	if len(commits) != 1 || !reflect.DeepEqual(messageOffsets(commits[0]), []int64{1, 2}) {
		t.Fatalf("commits = %v, want one commit of offsets [1 2]", commits)
	}

	h.tick()
	h.sync()
	if got := len(store.inserts()); got != 1 {
		t.Fatalf("inserts after second, empty tick = %d, want still 1", got)
	}
	if got := len(committer.commits()); got != 1 {
		t.Fatalf("commits after second, empty tick = %d, want still 1", got)
	}
}

func TestRunLoopFinalFlushOnShutdown(t *testing.T) {
	b, store, committer, _ := newTestBatcher(t, 10)
	h := startLoop(t, b)

	h.send(testEventMessage(1, "a"))
	h.send(testEventMessage(2, "b"))
	h.sync()
	if got := len(store.inserts()); got != 0 {
		t.Fatalf("inserts before shutdown = %d, want 0", got)
	}

	h.stop()

	inserts := store.inserts()
	if len(inserts) != 1 {
		t.Fatalf("inserts after shutdown = %d, want 1 final flush", len(inserts))
	}
	if got := envelopeMarkers(inserts[0].envelopes); !reflect.DeepEqual(got, []string{`{"marker":"a"}`, `{"marker":"b"}`}) {
		t.Fatalf("final flush payloads = %v, want a then b", got)
	}
	// The final flush must not reuse the cancelled loop context.
	if inserts[0].ctxErr != nil {
		t.Errorf("final flush context error = %v, want a live context", inserts[0].ctxErr)
	}
	if !inserts[0].hasDeadline {
		t.Errorf("final flush context has no deadline, want the shutdown timeout")
	}
	commits := committer.commits()
	if len(commits) != 1 || !reflect.DeepEqual(messageOffsets(commits[0]), []int64{1, 2}) {
		t.Fatalf("commits = %v, want one commit of offsets [1 2]", commits)
	}
}

func TestRunLoopShutdownWithEmptyBatchInsertsNothing(t *testing.T) {
	b, store, committer, _ := newTestBatcher(t, 10)
	h := startLoop(t, b)
	h.sync()
	h.stop()
	if len(store.inserts()) != 0 || len(committer.commits()) != 0 {
		t.Fatalf("empty shutdown inserted %d and committed %d, want 0 and 0", len(store.inserts()), len(committer.commits()))
	}
}

func gatheredMetricValue(t *testing.T, name string) float64 {
	t.Helper()
	families, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather metrics: %v", err)
	}
	for _, family := range families {
		if family.GetName() != name {
			continue
		}
		metric := family.GetMetric()[0]
		if gauge := metric.GetGauge(); gauge != nil {
			return gauge.GetValue()
		}
		return metric.GetCounter().GetValue()
	}
	t.Fatalf("metric %q not registered", name)
	return 0
}

// Uses the package-global intake gauges, so it must not run in parallel.
func TestRunLoopPauseMetrics(t *testing.T) {
	b, store, committer, _ := newTestBatcher(t, 2)
	store.setErr(errors.New("clickhouse down"))
	transitionsBefore := gatheredMetricValue(t, "processor_intake_pause_transitions_total")
	h := startLoop(t, b)

	h.sync()
	if got := gatheredMetricValue(t, "processor_intake_paused"); got != 0 {
		t.Fatalf("processor_intake_paused with empty batch = %v, want 0", got)
	}

	h.send(testEventMessage(1, "a"))
	h.send(testEventMessage(2, "b"))
	h.sync()
	if got := len(store.inserts()); got != 1 {
		t.Fatalf("inserts at batch size = %d, want 1 failed attempt", got)
	}
	if got := gatheredMetricValue(t, "processor_intake_paused"); got != 1 {
		t.Fatalf("processor_intake_paused with a full unflushed batch = %v, want 1", got)
	}
	if got := gatheredMetricValue(t, "processor_intake_pause_transitions_total") - transitionsBefore; got != 1 {
		t.Fatalf("pause transitions = %v, want 1", got)
	}

	// While paused the loop must not take messages, and staying paused across
	// further iterations is not another transition.
	select {
	case h.msgs <- testEventMessage(3, "c"):
		t.Fatal("loop accepted a message while intake was paused")
	case <-time.After(50 * time.Millisecond):
	}
	h.tick()
	h.sync()
	if got := len(store.inserts()); got != 2 {
		t.Fatalf("inserts after tick while paused = %d, want 2 (retry)", got)
	}
	if got := gatheredMetricValue(t, "processor_intake_pause_transitions_total") - transitionsBefore; got != 1 {
		t.Fatalf("pause transitions while still paused = %v, want 1", got)
	}
	if got := len(committer.commits()); got != 0 {
		t.Fatalf("commits while inserts fail = %d, want 0", got)
	}

	store.setErr(nil)
	h.tick()
	h.sync()
	if got := gatheredMetricValue(t, "processor_intake_paused"); got != 0 {
		t.Fatalf("processor_intake_paused after successful flush = %v, want 0", got)
	}
	if got := len(committer.commits()); got != 1 {
		t.Fatalf("commits after recovery = %d, want 1", got)
	}
	h.send(testEventMessage(3, "c"))
	h.sync()
	if got := gatheredMetricValue(t, "processor_intake_pause_transitions_total") - transitionsBefore; got != 1 {
		t.Fatalf("pause transitions after resume = %v, want 1", got)
	}
}
