package main

import (
	"bytes"
	"context"
	"errors"
	"log"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/segmentio/kafka-go"
	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

func newTestSpanContext(seed byte) trace.SpanContext {
	return trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{seed, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1},
		SpanID:     trace.SpanID{seed, 2, 2, 2, 2, 2, 2, 2},
		TraceFlags: trace.FlagsSampled,
	})
}

func newRecordingTracer(t *testing.T) (trace.Tracer, *tracetest.SpanRecorder) {
	t.Helper()
	recorder := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	return provider.Tracer("processor-test"), recorder
}

func TestClickHouseBatchTraceAttributes(t *testing.T) {
	tests := []struct {
		name     string
		messages []kafka.Message
		size     int
		want     map[string]attribute.Value
		absent   []string
	}{
		{
			name:     "empty batch only reports batch size",
			messages: nil,
			size:     0,
			want:     map[string]attribute.Value{"batch.size": attribute.IntValue(0)},
			absent:   []string{"kafka.topic", "kafka.topics", "kafka.partition", "kafka.partitions", "kafka.offset_ranges", "kafka.first_offset"},
		},
		{
			name: "single topic and partition use scalar attributes",
			messages: []kafka.Message{
				{Topic: "mcp.events", Partition: 1, Offset: 7},
				{Topic: "mcp.events", Partition: 1, Offset: 5},
			},
			size: 2,
			want: map[string]attribute.Value{
				"batch.size":                attribute.IntValue(2),
				"kafka.batch.message_count": attribute.IntValue(2),
				"kafka.first_offset":        attribute.Int64Value(5),
				"kafka.last_offset":         attribute.Int64Value(7),
				"kafka.partition_count":     attribute.IntValue(1),
				"kafka.topic":               attribute.StringValue("mcp.events"),
				"kafka.partition":           attribute.IntValue(1),
				"kafka.offset_ranges":       attribute.StringValue("mcp.events/1:5-7"),
			},
			absent: []string{"kafka.topics", "kafka.partitions"},
		},
		{
			name: "multiple topics and partitions are sorted and joined",
			messages: []kafka.Message{
				{Topic: "b.events", Partition: 10, Offset: 100},
				{Topic: "a.events", Partition: 2, Offset: 9},
				{Topic: "a.events", Partition: 2, Offset: 3},
				{Topic: "b.events", Partition: 10, Offset: 50},
			},
			size: 4,
			want: map[string]attribute.Value{
				"batch.size":                attribute.IntValue(4),
				"kafka.batch.message_count": attribute.IntValue(4),
				"kafka.first_offset":        attribute.Int64Value(3),
				"kafka.last_offset":         attribute.Int64Value(100),
				"kafka.partition_count":     attribute.IntValue(2),
				"kafka.topics":              attribute.StringValue("a.events,b.events"),
				"kafka.partitions":          attribute.StringValue("2,10"),
				"kafka.offset_ranges":       attribute.StringValue("a.events/2:3-9,b.events/10:50-100"),
			},
			absent: []string{"kafka.topic", "kafka.partition"},
		},
		{
			name: "same partition number on two topics keeps separate ranges",
			messages: []kafka.Message{
				{Topic: "t1", Partition: 0, Offset: 1},
				{Topic: "t2", Partition: 0, Offset: 8},
			},
			size: 2,
			want: map[string]attribute.Value{
				"kafka.topics":        attribute.StringValue("t1,t2"),
				"kafka.partition":     attribute.IntValue(0),
				"kafka.offset_ranges": attribute.StringValue("t1/0:1-1,t2/0:8-8"),
			},
			absent: []string{"kafka.partitions"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := attributeMap(clickhouseBatchTraceAttributes(tc.messages, tc.size))
			for key, want := range tc.want {
				value, ok := got[key]
				if !ok {
					t.Fatalf("attribute %q missing; got %v", key, got)
				}
				if value != want {
					t.Errorf("attribute %q = %v, want %v", key, value.Emit(), want.Emit())
				}
			}
			for _, key := range tc.absent {
				if _, ok := got[key]; ok {
					t.Errorf("attribute %q present, want absent", key)
				}
			}
		})
	}
}

func TestClickHouseFlushTraceContext(t *testing.T) {
	first, second, third := newTestSpanContext(1), newTestSpanContext(2), newTestSpanContext(3)
	tests := []struct {
		name       string
		contexts   []trace.SpanContext
		wantParent trace.SpanContext
		wantLinks  []trace.SpanContext
	}{
		{name: "no contexts keeps parent without links", contexts: nil},
		{name: "only invalid contexts keep parent without links", contexts: []trace.SpanContext{{}, {}}},
		{name: "single context becomes parent without links", contexts: []trace.SpanContext{first}, wantParent: first},
		{
			name:       "extra contexts become links and invalid ones are skipped",
			contexts:   []trace.SpanContext{{}, first, {}, second, third},
			wantParent: first,
			wantLinks:  []trace.SpanContext{second, third},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tracer, recorder := newRecordingTracer(t)
			attrs := []attribute.KeyValue{attribute.Int("batch.size", 5)}
			ctx, opts := clickhouseFlushTraceContext(context.Background(), tc.contexts, attrs)
			_, span := tracer.Start(ctx, "flush", opts...)
			span.End()

			ended := recorder.Ended()
			if len(ended) != 1 {
				t.Fatalf("ended spans = %d, want 1", len(ended))
			}
			got := ended[0]
			if got.SpanKind() != trace.SpanKindClient {
				t.Errorf("span kind = %v, want client", got.SpanKind())
			}
			if v, ok := attributeMap(got.Attributes())["batch.size"]; !ok || v.AsInt64() != 5 {
				t.Errorf("batch.size attribute = %v (present=%v), want 5", v.Emit(), ok)
			}
			if tc.wantParent.IsValid() {
				if got.Parent().TraceID() != tc.wantParent.TraceID() || got.Parent().SpanID() != tc.wantParent.SpanID() {
					t.Errorf("parent = %v, want %v", got.Parent(), tc.wantParent)
				}
			} else if got.Parent().IsValid() {
				t.Errorf("parent = %v, want none", got.Parent())
			}
			links := got.Links()
			if len(links) != len(tc.wantLinks) {
				t.Fatalf("links = %d, want %d", len(links), len(tc.wantLinks))
			}
			for i, want := range tc.wantLinks {
				if links[i].SpanContext.SpanID() != want.SpanID() {
					t.Errorf("link %d span ID = %s, want %s", i, links[i].SpanContext.SpanID(), want.SpanID())
				}
			}
		})
	}
}

func TestClickHouseFlushTraceContextOmitsAttributesWhenNone(t *testing.T) {
	tracer, recorder := newRecordingTracer(t)
	ctx, opts := clickhouseFlushTraceContext(context.Background(), nil, nil)
	_, span := tracer.Start(ctx, "flush", opts...)
	span.End()
	if got := recorder.Ended()[0].Attributes(); len(got) != 0 {
		t.Fatalf("attributes = %v, want none", got)
	}
}

func TestClickHouseEventSpans(t *testing.T) {
	valid1, valid2 := newTestSpanContext(4), newTestSpanContext(5)
	boom := errors.New("insert failed")
	tests := []struct {
		name      string
		contexts  []trace.SpanContext
		err       error
		wantSpans int
	}{
		{name: "no contexts starts no spans", contexts: nil, wantSpans: 0},
		{name: "invalid contexts are skipped", contexts: []trace.SpanContext{{}, valid1, {}}, wantSpans: 1},
		{name: "success records no error", contexts: []trace.SpanContext{valid1, valid2}, wantSpans: 2},
		{name: "failure records an exception event", contexts: []trace.SpanContext{valid1, valid2}, err: boom, wantSpans: 2},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tracer, recorder := newRecordingTracer(t)
			spans := startClickHouseEventSpans(tracer, context.Background(), tc.contexts, 9)
			if len(spans) != tc.wantSpans {
				t.Fatalf("started spans = %d, want %d", len(spans), tc.wantSpans)
			}
			if len(recorder.Ended()) != 0 {
				t.Fatalf("spans ended before endClickHouseEventSpans")
			}
			endClickHouseEventSpans(spans, tc.err)

			ended := recorder.Ended()
			if len(ended) != tc.wantSpans {
				t.Fatalf("ended spans = %d, want %d", len(ended), tc.wantSpans)
			}
			for _, s := range ended {
				if s.Name() != "clickhouse.insert_event" {
					t.Errorf("span name = %q, want clickhouse.insert_event", s.Name())
				}
				if s.SpanKind() != trace.SpanKindClient {
					t.Errorf("span kind = %v, want client", s.SpanKind())
				}
				if v := attributeMap(s.Attributes())["batch.size"]; v.AsInt64() != 9 {
					t.Errorf("batch.size = %v, want 9", v.Emit())
				}
				hasErrEvent := false
				for _, ev := range s.Events() {
					if ev.Name == "exception" {
						hasErrEvent = true
					}
				}
				if hasErrEvent != (tc.err != nil) {
					t.Errorf("exception event present = %v, want %v", hasErrEvent, tc.err != nil)
				}
			}
		})
	}
}

func TestMessageInputForBatchBoundaries(t *testing.T) {
	input := make(chan kafka.Message)
	tests := []struct {
		name      string
		batchLen  int
		batchSize int
		wantOpen  bool
	}{
		{name: "empty batch reads", batchLen: 0, batchSize: 2, wantOpen: true},
		{name: "one below limit reads", batchLen: 1, batchSize: 2, wantOpen: true},
		{name: "at limit pauses", batchLen: 2, batchSize: 2, wantOpen: false},
		{name: "zero batch size pauses immediately", batchLen: 0, batchSize: 0, wantOpen: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := messageInputForBatch(tc.batchLen, tc.batchSize, input)
			if tc.wantOpen {
				if got == nil || got != (<-chan kafka.Message)(input) {
					t.Fatalf("got %v, want the input channel", got)
				}
			} else if got != nil {
				t.Fatalf("got non-nil channel, want nil (paused)")
			}
		})
	}
}

func TestNormalizeBatchConfig(t *testing.T) {
	tests := []struct {
		name         string
		batchSize    int
		flush        time.Duration
		wantSize     int
		wantFlush    time.Duration
		wantLogParts []string
	}{
		{name: "valid values are kept", batchSize: 10, flush: 5 * time.Second, wantSize: 10, wantFlush: 5 * time.Second},
		{name: "smallest valid values are kept", batchSize: 1, flush: time.Nanosecond, wantSize: 1, wantFlush: time.Nanosecond},
		{name: "zero batch size defaults to 500", batchSize: 0, flush: time.Second, wantSize: 500, wantFlush: time.Second,
			wantLogParts: []string{"invalid BATCH_SIZE=0; using default 500"}},
		{name: "negative batch size defaults to 500", batchSize: -3, flush: time.Second, wantSize: 500, wantFlush: time.Second,
			wantLogParts: []string{"invalid BATCH_SIZE=-3; using default 500"}},
		{name: "zero flush interval defaults to 2s", batchSize: 7, flush: 0, wantSize: 7, wantFlush: 2 * time.Second,
			wantLogParts: []string{"invalid FLUSH_INTERVAL=0s; using default 2s"}},
		{name: "negative flush interval defaults to 2s", batchSize: 7, flush: -time.Second, wantSize: 7, wantFlush: 2 * time.Second,
			wantLogParts: []string{"invalid FLUSH_INTERVAL=-1s; using default 2s"}},
		{name: "both invalid default together", batchSize: 0, flush: 0, wantSize: 500, wantFlush: 2 * time.Second,
			wantLogParts: []string{"invalid BATCH_SIZE=0; using default 500", "invalid FLUSH_INTERVAL=0s; using default 2s"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			log.SetOutput(&buf)
			t.Cleanup(func() { log.SetOutput(os.Stderr) })

			gotSize, gotFlush := normalizeBatchConfig(tc.batchSize, tc.flush)
			if gotSize != tc.wantSize {
				t.Errorf("batch size = %d, want %d", gotSize, tc.wantSize)
			}
			if gotFlush != tc.wantFlush {
				t.Errorf("flush interval = %s, want %s", gotFlush, tc.wantFlush)
			}
			for _, part := range tc.wantLogParts {
				if !strings.Contains(buf.String(), part) {
					t.Errorf("log %q missing %q", buf.String(), part)
				}
			}
			if len(tc.wantLogParts) == 0 && buf.Len() != 0 {
				t.Errorf("unexpected log output %q", buf.String())
			}
		})
	}
}
