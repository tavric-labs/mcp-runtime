package auth

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"mcp-platform-api/internal/platformstore"
)

type fakeLoginBackend struct {
	mu        sync.Mutex
	password  string
	authErr   error
	authCalls int
	audits    []platformstore.AuditEvent
}

func (f *fakeLoginBackend) AuthenticatePassword(_ context.Context, email, password string) (platformstore.User, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.authCalls++
	if f.authErr != nil {
		return platformstore.User{}, false, f.authErr
	}
	if password != f.password {
		return platformstore.User{}, false, nil
	}
	return platformstore.User{ID: "u1", Email: email}, true, nil
}

func (f *fakeLoginBackend) CreateAccessToken(platformstore.User, time.Duration) (string, error) {
	return "tok", nil
}

func (f *fakeLoginBackend) WriteAudit(_ context.Context, ev platformstore.AuditEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.audits = append(f.audits, ev)
}

func (f *fakeLoginBackend) auditMessages() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for _, a := range f.audits {
		out = append(out, a.Message)
	}
	return out
}

func loginOnce(t *testing.T, b *fakeLoginBackend, tr *LoginAttemptTracker, email, password string) int {
	t.Helper()
	body := `{"email":"` + email + `","password":"` + password + `"}`
	r := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", strings.NewReader(body))
	w := httptest.NewRecorder()
	HandlePasswordLogin(w, r, b, tr,
		func(*http.Request) string { return "203.0.113.9" },
		func(*http.Request) string { return "api" },
		func(w http.ResponseWriter, status int, v any) {
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(v)
		},
		func(w http.ResponseWriter, _ error) { w.WriteHeader(http.StatusBadRequest) },
		time.Minute, PlatformPasswordLoginRequestMaxBytes)
	return w.Code
}

func TestPasswordLoginLockoutReturns429AfterRepeatedFailuresWithoutServerErrors(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })
	b := &fakeLoginBackend{password: "right"}

	var got []int
	for i := 0; i < 6; i++ {
		got = append(got, loginOnce(t, b, tracker, "Admin@Example.com", "wrong"))
	}
	want := []int{401, 401, 401, 429, 429, 429}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("statuses = %v, want %v", got, want)
		}
	}
	for _, s := range got {
		if s >= 500 {
			t.Fatalf("5xx during lockout: %v", got)
		}
	}
	if b.authCalls != 3 {
		t.Fatalf("backend consulted %d times, want 3 (locked attempts must not reach the password check)", b.authCalls)
	}
	// A locked client is rejected even with the correct password.
	if s := loginOnce(t, b, tracker, "admin@example.com", "right"); s != http.StatusTooManyRequests {
		t.Fatalf("correct password while locked = %d, want 429", s)
	}
	msgs := b.auditMessages()
	rateLimited := 0
	for _, m := range msgs {
		if m == "rate_limited" {
			rateLimited++
		}
	}
	if rateLimited != 4 {
		t.Fatalf("rate_limited audit events = %d (%v), want 4", rateLimited, msgs)
	}
	// Lockout expires with the clock and the client may try again.
	now = now.Add(APILoginLockoutBase + time.Second)
	if s := loginOnce(t, b, tracker, "admin@example.com", "right"); s != http.StatusOK {
		t.Fatalf("login after lockout expiry = %d, want 200", s)
	}
}

func TestPasswordLoginSuccessResetsFailureCounter(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })
	b := &fakeLoginBackend{password: "right"}

	for i := 0; i < 2; i++ {
		if s := loginOnce(t, b, tracker, "a@example.com", "wrong"); s != 401 {
			t.Fatalf("attempt %d = %d, want 401", i, s)
		}
	}
	if s := loginOnce(t, b, tracker, "a@example.com", "right"); s != 200 {
		t.Fatalf("success = %d, want 200", s)
	}
	// Counter was reset: two more failures are still plain 401s, not 429.
	for i := 0; i < 2; i++ {
		if s := loginOnce(t, b, tracker, "a@example.com", "wrong"); s != 401 {
			t.Fatalf("post-reset attempt %d = %d, want 401", i, s)
		}
	}
}

func TestPasswordLoginBackendErrorIsNotCountedAsCredentialFailure(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	tracker := NewLoginAttemptTracker(func() time.Time { return now })
	b := &fakeLoginBackend{password: "right", authErr: errors.New("db down")}
	for i := 0; i < 5; i++ {
		if s := loginOnce(t, b, tracker, "a@example.com", "x"); s != 500 {
			t.Fatalf("backend error status = %d, want 500", s)
		}
	}
}
