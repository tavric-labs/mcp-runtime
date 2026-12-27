package agentadapter

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type b3TimeoutErr struct{}

func (b3TimeoutErr) Error() string   { return "i/o timeout" }
func (b3TimeoutErr) Timeout() bool   { return true }
func (b3TimeoutErr) Temporary() bool { return true }

func TestB3IsRetryableError(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "nil", want: false},
		{name: "non-timeout net error", err: &net.OpError{Op: "dial", Err: errors.New("refused")}, want: true},
		{name: "wrapped non-timeout net error", err: fmt.Errorf("round trip: %w", &net.OpError{Op: "read", Err: errors.New("eof")}), want: true},
		{name: "timeout net error", err: b3TimeoutErr{}, want: false},
		{name: "plain connection reset", err: errors.New("read tcp: connection reset by peer"), want: true},
		{name: "other error", err: errors.New("tls: bad certificate"), want: false},
		{name: "context canceled", err: context.Canceled, want: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := isRetryableError(tc.err); got != tc.want {
				t.Fatalf("isRetryableError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestB3RuntimeTransportNetworkErrors(t *testing.T) {
	t.Parallel()
	connErr := &net.OpError{Op: "read", Err: errors.New("connection reset by peer")}
	cases := []struct {
		name         string
		method       string
		failWith     error
		failAttempts int32 // consecutive failures before success
		wantAttempts int32
		wantErr      bool
	}{
		{name: "retryable method recovers after a network error", method: "tools/list", failWith: connErr, failAttempts: 1, wantAttempts: 2},
		{name: "retryable method gives up after max attempts", method: "ping", failWith: connErr, failAttempts: 99, wantAttempts: retryMaxAttempts, wantErr: true},
		{name: "mutating method is never retried", method: "tools/call", failWith: connErr, failAttempts: 1, wantAttempts: 1, wantErr: true},
		{name: "timeout is not retried", method: "tools/list", failWith: b3TimeoutErr{}, failAttempts: 1, wantAttempts: 1, wantErr: true},
		{name: "non-network error is not retried", method: "tools/list", failWith: errors.New("tls: bad certificate"), failAttempts: 1, wantAttempts: 1, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var attempts atomic.Int32
			transport := &RuntimeTransport{Base: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				if attempts.Add(1) <= tc.failAttempts {
					return nil, tc.failWith
				}
				return &http.Response{StatusCode: http.StatusOK, Body: http.NoBody, Header: http.Header{}, Request: req}, nil
			})}
			ctx := withRPCMethod(context.Background(), tc.method)
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://example/mcp", strings.NewReader(`{}`))
			resp, err := transport.RoundTrip(req)
			if resp != nil {
				_ = resp.Body.Close()
			}
			if (err != nil) != tc.wantErr {
				t.Fatalf("RoundTrip() error = %v, wantErr %v", err, tc.wantErr)
			}
			if tc.wantErr && !errors.Is(err, tc.failWith) {
				t.Fatalf("RoundTrip() error = %v, want the transport error %v", err, tc.failWith)
			}
			if got := attempts.Load(); got != tc.wantAttempts {
				t.Fatalf("attempts = %d, want %d", got, tc.wantAttempts)
			}
		})
	}
}

func TestB3RuntimeTransportCancelDuringBackoffStopsRetry(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(withRPCMethod(context.Background(), "tools/list"))
	defer cancel()
	var attempts atomic.Int32
	transport := &RuntimeTransport{Base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts.Add(1)
		cancel() // the caller gives up while the transport would back off
		return nil, &net.OpError{Op: "read", Err: errors.New("connection reset by peer")}
	})}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://example/mcp", strings.NewReader(`{}`))
	_, err := transport.RoundTrip(req)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("RoundTrip() error = %v, want context.Canceled", err)
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1 (no retry after cancel)", got)
	}
}

func TestB3RuntimeTransportRetryWithoutGetBodyStops(t *testing.T) {
	t.Parallel()
	var attempts atomic.Int32
	transport := &RuntimeTransport{Base: roundTripFunc(func(*http.Request) (*http.Response, error) {
		attempts.Add(1)
		return nil, &net.OpError{Op: "read", Err: errors.New("connection reset by peer")}
	})}
	ctx := withRPCMethod(context.Background(), "tools/list")
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, "http://example/mcp", nil)
	req.Body = http.NoBody
	req.GetBody = nil // a one-shot body cannot be replayed
	if _, err := transport.RoundTrip(req); err == nil {
		t.Fatal("RoundTrip() error = nil, want the network error")
	}
	if got := attempts.Load(); got != 1 {
		t.Fatalf("attempts = %d, want 1 when the body cannot be replayed", got)
	}
}
