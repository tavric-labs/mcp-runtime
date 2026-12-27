package main

import (
	"context"
	"errors"
	"testing"
	"time"

	"mcp-runtime/pkg/passport"
	"mcp-runtime/pkg/passport/passporttest"
)

// memoryUserEnsurer is an in-memory account store: tests assert which accounts
// exist afterwards, not how often or in what order it was called.
type memoryUserEnsurer struct {
	users   map[string]ensuredUser
	failFor string // email whose EnsurePasswordUser fails
}

type ensuredUser struct {
	password string
	role     string
}

func newMemoryUserEnsurer() *memoryUserEnsurer {
	return &memoryUserEnsurer{users: map[string]ensuredUser{}}
}

func (m *memoryUserEnsurer) EnsurePasswordUser(_ context.Context, email, password string, role string) (platformUser, error) {
	if email == m.failFor {
		return platformUser{}, errors.New("boom")
	}
	m.users[email] = ensuredUser{password: password, role: role}
	return platformUser{Email: email, Role: role, Namespace: "user-test"}, nil
}

func TestSeedPlatformDevUsersFromEnvDisabledByDefault(t *testing.T) {
	store := newMemoryUserEnsurer()

	if err := seedPlatformDevUsersFromEnv(context.Background(), store); err != nil {
		t.Fatalf("seedPlatformDevUsersFromEnv() error = %v", err)
	}
	if len(store.users) != 0 {
		t.Fatalf("expected no dev users when disabled, got %#v", store.users)
	}
}

func TestSeedPlatformDevUsersFromEnvSeedsDefaultAccounts(t *testing.T) {
	t.Setenv("PLATFORM_DEV_LOGIN_ENABLED", "true")
	store := newMemoryUserEnsurer()

	if err := seedPlatformDevUsersFromEnv(context.Background(), store); err != nil {
		t.Fatalf("seedPlatformDevUsersFromEnv() error = %v", err)
	}
	want := map[string]ensuredUser{
		defaultDevUserEmail:  {password: defaultDevUserPassword, role: roleUser},
		defaultDevAdminEmail: {password: defaultDevAdminPassword, role: roleAdmin},
	}
	if len(store.users) != len(want) {
		t.Fatalf("seeded accounts = %#v, want %#v", store.users, want)
	}
	for email, wantUser := range want {
		if got := store.users[email]; got != wantUser {
			t.Fatalf("account %s = %#v, want %#v", email, got, wantUser)
		}
	}
}

func TestSeedPlatformDevUsersFromEnvPropagatesEnsureErrors(t *testing.T) {
	t.Setenv("PLATFORM_DEV_LOGIN_ENABLED", "true")
	store := newMemoryUserEnsurer()
	store.failFor = defaultDevUserEmail

	err := seedPlatformDevUsersFromEnv(context.Background(), store)
	if err == nil {
		t.Fatal("expected error")
	}
	if len(store.users) != 0 {
		t.Fatalf("expected seeding to stop at the first failure, but accounts exist: %#v", store.users)
	}
}

func TestOpenPlatformStoreWithRetryRetriesUntilSuccess(t *testing.T) {
	originalInterval := platformStoreConnectRetryInterval
	originalAttemptTimeout := platformStoreConnectAttemptTimeout
	platformStoreConnectRetryInterval = time.Millisecond
	platformStoreConnectAttemptTimeout = time.Second
	t.Cleanup(func() {
		platformStoreConnectRetryInterval = originalInterval
		platformStoreConnectAttemptTimeout = originalAttemptTimeout
	})

	retrySigner, retryVerifier := passporttest.NewKeys(t)
	failedOnce := false
	want := newTestPlatformStore(retrySigner, retryVerifier)
	store, err := openPlatformStoreWithRetry(context.Background(), "postgres://example", retrySigner, retryVerifier, func(context.Context, string, passport.Signer, passport.Verifier) (*platformStore, error) {
		if !failedOnce {
			failedOnce = true
			return nil, errors.New("postgres not ready")
		}
		return want, nil
	})
	if err != nil {
		t.Fatalf("openPlatformStoreWithRetry() error = %v", err)
	}
	if store != want {
		t.Fatal("expected the store from the successful retry")
	}
}
