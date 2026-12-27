package user

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"mcp-runtime/pkg/apikit"
)

func TestDeactivationRequiresValidIDAndExplicitConfirmation(t *testing.T) {
	for _, args := range [][]string{{"deactivate", "not-an-id", "--yes"}, {"deactivate", "8d852676-a996-4cc8-9ad8-206f58f92028"}} {
		called := false
		cmd := newCommand(func(context.Context, string) (apikit.UserDeactivationResult, error) {
			called = true
			return apikit.UserDeactivationResult{}, nil
		})
		cmd.SetArgs(args)
		cmd.SetOut(&bytes.Buffer{})
		cmd.SetErr(&bytes.Buffer{})
		if err := cmd.Execute(); err == nil || called {
			t.Fatalf("args=%v err=%v called=%t", args, err, called)
		}
	}
}

func TestDeactivationPrintsCommittedNonSecretResultAndPropagatesFailure(t *testing.T) {
	id := "8d852676-a996-4cc8-9ad8-206f58f92028"
	for _, fail := range []bool{false, true} {
		cmd := newCommand(func(_ context.Context, got string) (apikit.UserDeactivationResult, error) {
			if got != id {
				t.Fatalf("id=%s", got)
			}
			if fail {
				return apikit.UserDeactivationResult{}, errors.New("ownership transfer required")
			}
			return apikit.UserDeactivationResult{UserID: id, Status: "deactivated", RevokedSessions: 2, RevokedAPIKeys: 3}, nil
		})
		var out bytes.Buffer
		cmd.SilenceUsage = true
		cmd.SetOut(&out)
		cmd.SetErr(&bytes.Buffer{})
		cmd.SetArgs([]string{"deactivate", id, "--yes", "--json"})
		err := cmd.Execute()
		if fail {
			if err == nil || out.Len() != 0 {
				t.Fatalf("failure printed success: %s,err=%v", out.String(), err)
			}
		} else if err != nil || !strings.Contains(out.String(), `"revoked_sessions":2`) {
			t.Fatalf("output=%s err=%v", out.String(), err)
		}
	}
}

func TestDeactivationRejectsMissingArgumentWithoutCalling(t *testing.T) {
	called := false
	cmd := newCommand(func(context.Context, string) (apikit.UserDeactivationResult, error) {
		called = true
		return apikit.UserDeactivationResult{}, nil
	})
	cmd.SilenceUsage = true
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"deactivate", "--yes"})
	if err := cmd.Execute(); err == nil || called {
		t.Fatalf("err=%v called=%t; a missing user-id must fail closed", err, called)
	}
}

func TestDeactivationHumanOutputReportsCounts(t *testing.T) {
	id := "8d852676-a996-4cc8-9ad8-206f58f92028"
	cmd := newCommand(func(context.Context, string) (apikit.UserDeactivationResult, error) {
		return apikit.UserDeactivationResult{
			UserID: id, Status: "deactivated", AlreadyDeactivated: true,
			RevokedAPIKeys: 3, RevokedRegistryCredentials: 4, RevokedRefreshTokens: 5, RevokedSessions: 2, RemovedMemberships: 1,
		}, nil
	})
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetErr(&bytes.Buffer{})
	cmd.SetArgs([]string{"deactivate", id, "--yes"})
	if err := cmd.Execute(); err != nil {
		t.Fatalf("deactivate: %v", err)
	}
	want := "Account " + id + ": deactivated (already deactivated: true)\n" +
		"Revoked API keys: 3; registry credentials: 4; refresh tokens: 5; MCP sessions: 2; removed memberships: 1\n"
	if out.String() != want {
		t.Fatalf("output = %q, want %q", out.String(), want)
	}
}
