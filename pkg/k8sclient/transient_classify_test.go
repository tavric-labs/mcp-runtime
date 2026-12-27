package k8sclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"syscall"
	"testing"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

type timeoutNetErr struct{ timeout bool }

func (e timeoutNetErr) Error() string   { return "net failure" }
func (e timeoutNetErr) Timeout() bool   { return e.timeout }
func (e timeoutNetErr) Temporary() bool { return false }

var _ net.Error = timeoutNetErr{}

func statusCodeErr(code int32, reason metav1.StatusReason) error {
	return &apierrors.StatusError{ErrStatus: metav1.Status{Status: metav1.StatusFailure, Code: code, Reason: reason, Message: "boom"}}
}

func TestIsTransientClassifiesErrors(t *testing.T) {
	gr := schema.GroupResource{Resource: "pods"}
	tests := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"service unavailable 503", apierrors.NewServiceUnavailable("down"), true},
		{"gateway timeout 504", apierrors.NewTimeoutError("slow", 1), true},
		{"server timeout", apierrors.NewServerTimeout(gr, "get", 1), true},
		{"too many requests 429", apierrors.NewTooManyRequests("slow down", 1), true},
		{"internal error 500", apierrors.NewInternalError(errors.New("oops")), true},
		{"not found 404", apierrors.NewNotFound(gr, "x"), false},
		{"forbidden 403", apierrors.NewForbidden(gr, "x", errors.New("no")), false},
		{"conflict 409", apierrors.NewConflict(gr, "x", errors.New("c")), false},
		{"invalid 422", apierrors.NewInvalid(schema.GroupKind{Kind: "Pod"}, "x", nil), false},
		{"plain error", errors.New("plain"), false},
		{"wrapped ECONNREFUSED", fmt.Errorf("dial: %w", syscall.ECONNREFUSED), true},
		{"wrapped ECONNRESET", fmt.Errorf("read: %w", syscall.ECONNRESET), true},
		{"wrapped ETIMEDOUT", fmt.Errorf("conn: %w", syscall.ETIMEDOUT), true},
		{"wrapped EOF", fmt.Errorf("body: %w", io.EOF), true},
		{"wrapped unexpected EOF", fmt.Errorf("body: %w", io.ErrUnexpectedEOF), true},
		{"other errno", fmt.Errorf("x: %w", syscall.EPERM), false},
		{"net error timeout", timeoutNetErr{timeout: true}, true},
		{"net error non-timeout", timeoutNetErr{timeout: false}, false},
		{"wrapped net timeout", fmt.Errorf("w: %w", timeoutNetErr{timeout: true}), true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsTransient(tc.err); got != tc.want {
				t.Fatalf("IsTransient(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestRetryTransientOutcomes(t *testing.T) {
	t.Run("permanent error returns unwrapped on first attempt", func(t *testing.T) {
		perm := errors.New("permanent")
		err := RetryTransient(context.Background(), 50*time.Millisecond, time.Millisecond, func() error { return perm })
		if err != perm {
			t.Fatalf("err = %v, want the exact permanent error", err)
		}
	})
	t.Run("transient until deadline wraps last error", func(t *testing.T) {
		err := RetryTransient(context.Background(), 50*time.Millisecond, time.Millisecond, func() error {
			return apierrors.NewServiceUnavailable("still down")
		})
		if err == nil || !strings.Contains(err.Error(), "operation did not recover before timeout") || !strings.Contains(err.Error(), "still down") {
			t.Fatalf("err = %v, want 'did not recover' message carrying the last API error", err)
		}
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("err = %v, want it to wrap context.DeadlineExceeded", err)
		}
	})
	t.Run("success returns nil", func(t *testing.T) {
		if err := RetryTransient(context.Background(), 50*time.Millisecond, time.Millisecond, func() error { return nil }); err != nil {
			t.Fatalf("err = %v", err)
		}
	})
}
