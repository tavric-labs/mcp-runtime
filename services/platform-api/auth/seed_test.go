package auth

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"mcp-platform-api/internal/platformstore"
	"mcp-runtime/pkg/passport"
)

type ensuredUser struct{ email, password, role string }

// recordingEnsurer is a boundary fake for the Postgres-backed user store.
type recordingEnsurer struct {
	users []ensuredUser
	err   error
}

func (r *recordingEnsurer) EnsurePasswordUser(_ context.Context, email, password, role string) (platformstore.User, error) {
	if r.err != nil {
		return platformstore.User{}, r.err
	}
	r.users = append(r.users, ensuredUser{email, password, role})
	return platformstore.User{Email: email}, nil
}

func TestRunPlatformAdminBootstrapRequiresASigningKey(t *testing.T) {
	t.Setenv("POSTGRES_DSN", "postgres://example")
	t.Setenv(passport.EnvSigningKey, "")
	opened := false
	err := RunPlatformAdminBootstrap(context.Background(), func(context.Context, string, passport.Signer, passport.Verifier) (PasswordUserEnsurer, error) {
		opened = true
		return nil, nil
	})
	if err == nil {
		t.Fatal("bootstrap succeeded without a JWT signing key")
	}
	if opened {
		t.Fatal("store opened before the signing key was validated")
	}
}

func TestRunPlatformAdminBootstrapHandsTheStoreItsKeys(t *testing.T) {
	privatePEM, _, err := passport.GenerateES256KeyPair()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("POSTGRES_DSN", "postgres://example")
	t.Setenv(passport.EnvSigningKey, string(privatePEM))
	t.Setenv("PLATFORM_ADMIN_EMAIL", "")
	t.Setenv("PLATFORM_ADMIN_PASSWORD", "")

	var gotSigner passport.Signer
	var gotVerifier passport.Verifier
	err = RunPlatformAdminBootstrap(context.Background(), func(_ context.Context, dsn string, signer passport.Signer, verifier passport.Verifier) (PasswordUserEnsurer, error) {
		if dsn != "postgres://example" {
			t.Fatalf("dsn = %q", dsn)
		}
		gotSigner, gotVerifier = signer, verifier
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if gotSigner == nil || gotVerifier == nil {
		t.Fatalf("store opened with signer=%v verifier=%v, want both", gotSigner, gotVerifier)
	}
}

func TestSeedPlatformAdminFromEnv(t *testing.T) {
	tests := []struct {
		name      string
		email     string
		password  string
		wantErr   string
		wantUsers []ensuredUser
	}{
		{name: "both empty is a no-op"},
		{name: "both blank is a no-op", email: "  ", password: "\t"},
		{name: "email only is rejected", email: "admin@example.test", wantErr: "must both be set"},
		{name: "password only is rejected", password: "fake-password", wantErr: "must both be set"},
		{name: "blank password is rejected", email: "admin@example.test", password: "  ", wantErr: "must both be set"},
		{
			name: "both set ensures an admin with trimmed values", email: " admin@example.test ", password: " fake-password ",
			wantUsers: []ensuredUser{{"admin@example.test", "fake-password", "admin"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("PLATFORM_ADMIN_EMAIL", tc.email)
			t.Setenv("PLATFORM_ADMIN_PASSWORD", tc.password)
			store := &recordingEnsurer{}
			err := SeedPlatformAdminFromEnv(context.Background(), store)
			if tc.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)) {
				t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
			}
			if !reflect.DeepEqual(store.users, tc.wantUsers) {
				t.Fatalf("ensured users = %+v, want %+v", store.users, tc.wantUsers)
			}
		})
	}
}

func TestSeedPlatformAdminFromEnvPropagatesStoreError(t *testing.T) {
	t.Setenv("PLATFORM_ADMIN_EMAIL", "admin@example.test")
	t.Setenv("PLATFORM_ADMIN_PASSWORD", "fake-password")
	boom := errors.New("store down")
	if err := SeedPlatformAdminFromEnv(context.Background(), &recordingEnsurer{err: boom}); !errors.Is(err, boom) {
		t.Fatalf("error = %v, want store error", err)
	}
}

func TestSeedPlatformDevUsersFromEnv(t *testing.T) {
	flag := func(value, ok bool) func(string) (bool, bool) {
		return func(key string) (bool, bool) {
			if key != "PLATFORM_DEV_LOGIN_ENABLED" {
				t.Errorf("unexpected flag lookup %q", key)
			}
			return value, ok
		}
	}
	envOf := func(values map[string]string) func(string, string) string {
		return func(key, def string) string {
			if v, ok := values[key]; ok {
				return v
			}
			return def
		}
	}
	tests := []struct {
		name      string
		boolEnv   func(string) (bool, bool)
		env       map[string]string
		wantErr   string
		wantUsers []ensuredUser
	}{
		{name: "flag unset seeds nothing", boolEnv: flag(false, false)},
		{name: "flag unset ignores a true value", boolEnv: flag(true, false)},
		{name: "flag false seeds nothing", boolEnv: flag(false, true)},
		{
			name: "enabled seeds the default user and admin", boolEnv: flag(true, true),
			wantUsers: []ensuredUser{
				{"test@mcpruntime.org", "test@123", "user"},
				{"admin@mcpruntime.org", "admin@123", "admin"},
			},
		},
		{
			name: "overrides are trimmed, emails lowercased, roles fixed", boolEnv: flag(true, true),
			env: map[string]string{
				"PLATFORM_DEV_USER_EMAIL":     "  Dev.User@Example.TEST ",
				"PLATFORM_DEV_USER_PASSWORD":  " fake-user-pass ",
				"PLATFORM_DEV_ADMIN_EMAIL":    "DEV.ADMIN@example.test",
				"PLATFORM_DEV_ADMIN_PASSWORD": "fake-admin-pass",
			},
			wantUsers: []ensuredUser{
				{"dev.user@example.test", "fake-user-pass", "user"},
				{"dev.admin@example.test", "fake-admin-pass", "admin"},
			},
		},
		{
			name: "blank user email fails before anything is ensured", boolEnv: flag(true, true),
			env:     map[string]string{"PLATFORM_DEV_USER_EMAIL": "   "},
			wantErr: "test dev login requires both email and password",
		},
		{
			name: "blank admin password fails after the user was ensured", boolEnv: flag(true, true),
			env:       map[string]string{"PLATFORM_DEV_ADMIN_PASSWORD": "  "},
			wantErr:   "admin dev login requires both email and password",
			wantUsers: []ensuredUser{{"test@mcpruntime.org", "test@123", "user"}},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			store := &recordingEnsurer{}
			err := SeedPlatformDevUsersFromEnv(context.Background(), store, tc.boolEnv, envOf(tc.env))
			if tc.wantErr == "" && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if tc.wantErr != "" && (err == nil || err.Error() != tc.wantErr) {
				t.Fatalf("error = %v, want %q", err, tc.wantErr)
			}
			if !reflect.DeepEqual(store.users, tc.wantUsers) {
				t.Fatalf("ensured users = %+v, want %+v", store.users, tc.wantUsers)
			}
		})
	}
}

func TestSeedPlatformDevUsersFromEnvWrapsStoreError(t *testing.T) {
	boom := errors.New("store down")
	err := SeedPlatformDevUsersFromEnv(context.Background(), &recordingEnsurer{err: boom},
		func(string) (bool, bool) { return true, true },
		func(_, def string) string { return def })
	if !errors.Is(err, boom) || !strings.Contains(err.Error(), "ensure test dev login") {
		t.Fatalf("error = %v, want wrapped store error naming the test dev login", err)
	}
}
