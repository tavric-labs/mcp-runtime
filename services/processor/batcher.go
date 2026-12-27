package main

import (
	"context"
	"encoding/json"
	"log"
	"time"

	"github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"mcp-runtime/pkg/events"
	"mcp-runtime/pkg/telemetry"
	"mcp-runtime/pkg/telemetry/kafkatrace"
)

// eventStore is the ClickHouse side of the batching loop.
type eventStore interface {
	InsertEvents(context.Context, []events.Envelope) error
}

// offsetCommitter is the Kafka consumer-group side of the batching loop.
type offsetCommitter interface {
	CommitMessages(context.Context, ...kafka.Message) error
}

// batcher accumulates decoded Kafka events and writes them to the event store
// in batches, committing Kafka offsets only after a successful insert.
type batcher struct {
	store     eventStore
	committer offsetCommitter
	tracer    trace.Tracer
	batchSize int

	batch             []events.Envelope
	batchMessages     []kafka.Message
	batchSpanContexts []trace.SpanContext
	pausedForFlush    bool
}

func newBatcher(store eventStore, committer offsetCommitter, tracer trace.Tracer, batchSize int) *batcher {
	return &batcher{
		store:             store,
		committer:         committer,
		tracer:            tracer,
		batchSize:         batchSize,
		batch:             make([]events.Envelope, 0, batchSize),
		batchMessages:     make([]kafka.Message, 0, batchSize),
		batchSpanContexts: make([]trace.SpanContext, 0, batchSize),
	}
}

// flush inserts the pending batch and commits its Kafka offsets. A failed
// insert keeps the batch for the next flush and commits nothing.
func (b *batcher) flush(parent context.Context) {
	if len(b.batch) == 0 {
		return
	}
	batchAttributes := clickhouseBatchTraceAttributes(b.batchMessages, len(b.batch))
	eventSpans := startClickHouseEventSpans(b.tracer, parent, b.batchSpanContexts, len(b.batch))
	flushCtx, spanOpts := clickhouseFlushTraceContext(parent, b.batchSpanContexts, batchAttributes)
	flushCtx, span := b.tracer.Start(flushCtx, "clickhouse.insert_batch", spanOpts...)
	if err := b.store.InsertEvents(flushCtx, b.batch); err != nil {
		log.Printf("insert failed: %v", err)
		span.RecordError(err)
		span.End()
		endClickHouseEventSpans(eventSpans, err)
		return
	}
	if err := b.committer.CommitMessages(flushCtx, b.batchMessages...); err != nil {
		log.Printf("commit failed: %v", err)
		span.RecordError(err)
	}
	span.End()
	endClickHouseEventSpans(eventSpans, nil)
	b.batch = b.batch[:0]
	b.batchMessages = b.batchMessages[:0]
	b.batchSpanContexts = b.batchSpanContexts[:0]
}

// add decodes one Kafka message into the pending batch and flushes when the
// batch reaches its configured size. An undecodable message is committed and
// skipped.
func (b *batcher) add(ctx context.Context, msg kafka.Message) {
	consumeCtx := kafkatrace.ExtractKafkaHeaders(ctx, msg.Headers)
	consumeCtx, span := b.tracer.Start(consumeCtx, "kafka.consume",
		trace.WithSpanKind(trace.SpanKindConsumer),
		trace.WithAttributes(
			attribute.String("kafka.topic", msg.Topic),
			attribute.Int("kafka.partition", msg.Partition),
			attribute.Int64("kafka.offset", msg.Offset),
		),
	)

	var payload events.Envelope
	if err := json.Unmarshal(msg.Value, &payload); err != nil {
		log.Printf("invalid message: %v", err)
		span.RecordError(err)
		span.End()
		if err := b.committer.CommitMessages(ctx, msg); err != nil {
			log.Printf("commit failed: %v", err)
		}
		return
	}

	payload.EnsureTimestamp(time.Now().UTC())
	payload.SetTraceID(telemetry.TraceIDFromContext(consumeCtx))

	b.batch = append(b.batch, payload)
	b.batchMessages = append(b.batchMessages, msg)
	b.batchSpanContexts = append(b.batchSpanContexts, trace.SpanContextFromContext(consumeCtx))
	span.End()
	if len(b.batch) >= b.batchSize {
		b.flush(ctx)
	}
}

// run drives the batcher until ctx is cancelled: it flushes on every tick,
// logs read errors, pauses intake while a full batch is waiting for a
// successful insert, and flushes the final batch on shutdown.
func (b *batcher) run(ctx context.Context, msgChan <-chan kafka.Message, errChan <-chan error, tick <-chan time.Time) {
	for {
		messageInput := messageInputForBatch(len(b.batch), b.batchSize, msgChan)
		if messageInput == nil && !b.pausedForFlush {
			log.Printf("batch reached BATCH_SIZE=%d; pausing Kafka intake until ClickHouse insert succeeds", b.batchSize)
			b.pausedForFlush = true
			processorIntakePaused.Set(1)
			processorIntakePauseTransitions.Inc()
		} else if messageInput != nil {
			b.pausedForFlush = false
			processorIntakePaused.Set(0)
		}

		select {
		case <-tick:
			b.flush(ctx)
		case err := <-errChan:
			log.Printf("read failed: %v", err)
		case <-ctx.Done():
			log.Printf("shutdown signal received, flushing final batch...")
			shutdownFlushCtx, shutdownFlushCancel := context.WithTimeout(context.Background(), 10*time.Second)
			b.flush(shutdownFlushCtx)
			shutdownFlushCancel()
			return
		case msg := <-messageInput:
			b.add(ctx, msg)
		}
	}
}
