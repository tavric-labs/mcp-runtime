package core

import (
	"errors"
	"strings"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"

	"mcp-runtime/internal/errx"
)

func setDebugForTest(t *testing.T, enabled bool) {
	t.Helper()
	prev := IsDebugMode()
	SetDebugMode(enabled)
	t.Cleanup(func() { SetDebugMode(prev) })
}

func observedLogger() (*zap.Logger, *observer.ObservedLogs) {
	core, logs := observer.New(zapcore.DebugLevel)
	return zap.New(core), logs
}

// Structured error logging is only for --debug; without it nothing may be
// written, whatever the error.
func TestLogStructuredErrorOnlyLogsInDebugMode(t *testing.T) {
	err := WrapWithBase(ErrListServersFailed, errors.New("boom"), "list servers")

	t.Run("silent when debug is off", func(t *testing.T) {
		setDebugForTest(t, false)
		logger, logs := observedLogger()
		LogStructuredError(logger, err, "failed")
		if logs.Len() != 0 {
			t.Fatalf("logged %d entries with debug off", logs.Len())
		}
	})

	t.Run("nil error and nil logger are ignored in debug mode", func(t *testing.T) {
		setDebugForTest(t, true)
		logger, logs := observedLogger()
		LogStructuredError(logger, nil, "failed")
		LogStructuredError(nil, err, "failed")
		if logs.Len() != 0 {
			t.Fatalf("logged %d entries for a nil error", logs.Len())
		}
	})

	t.Run("logs code, category and chain for errx errors in debug mode", func(t *testing.T) {
		setDebugForTest(t, true)
		logger, logs := observedLogger()
		LogStructuredError(logger, err, "failed to list")

		entries := logs.All()
		if len(entries) != 1 {
			t.Fatalf("entries = %d, want 1", len(entries))
		}
		entry := entries[0]
		if entry.Level != zapcore.ErrorLevel || entry.Message != "failed to list" {
			t.Fatalf("entry = %v %q, want error-level %q", entry.Level, entry.Message, "failed to list")
		}
		fields := entry.ContextMap()
		if fields["error.code"] != errx.CodeServer {
			t.Errorf("error.code = %v, want %s", fields["error.code"], errx.CodeServer)
		}
		if fields["error.category"] != errx.DescServer {
			t.Errorf("error.category = %v, want %s", fields["error.category"], errx.DescServer)
		}
		chain, _ := fields["error.debug_chain"].(string)
		if !strings.Contains(chain, "boom") {
			t.Errorf("error.debug_chain = %q, want it to include the root cause", chain)
		}
	})

	t.Run("plain errors still log with the chain", func(t *testing.T) {
		setDebugForTest(t, true)
		logger, logs := observedLogger()
		LogStructuredError(logger, errors.New("plain failure"), "failed")
		entries := logs.All()
		if len(entries) != 1 {
			t.Fatalf("entries = %d, want 1", len(entries))
		}
		fields := entries[0].ContextMap()
		if fields["error"] != "plain failure" {
			t.Errorf("error field = %v, want the error text", fields["error"])
		}
		if _, ok := fields["error.code"]; ok {
			t.Errorf("a non-errx error must not carry an error.code field: %v", fields)
		}
	})
}

func TestLogStructuredErrorTruncatesHugeDebugChain(t *testing.T) {
	setDebugForTest(t, true)
	logger, logs := observedLogger()
	huge := errors.New(strings.Repeat("x", maxDebugChainBytes*2))
	LogStructuredError(logger, huge, "failed")

	entries := logs.All()
	if len(entries) != 1 {
		t.Fatalf("entries = %d, want 1", len(entries))
	}
	chain, _ := entries[0].ContextMap()["error.debug_chain"].(string)
	if !strings.HasSuffix(chain, "[error.debug_chain truncated]\n") {
		t.Fatalf("debug chain not marked truncated (len %d)", len(chain))
	}
	if len(chain) > maxDebugChainBytes+100 {
		t.Fatalf("debug chain length = %d, want about %d", len(chain), maxDebugChainBytes)
	}
}

func TestWrapWithBaseCategories(t *testing.T) {
	cause := errors.New("root cause")

	t.Run("nil base falls back to the CLI category", func(t *testing.T) {
		err := WrapWithBase(nil, cause, "ctx")
		var xe *errx.Error
		if !errors.As(err, &xe) {
			t.Fatalf("error %T is not an *errx.Error", err)
		}
		if xe.Code() != errx.CodeCLI || xe.Description() != errx.DescCLI {
			t.Fatalf("code/category = %s/%s, want %s/%s", xe.Code(), xe.Description(), errx.CodeCLI, errx.DescCLI)
		}
		if !errors.Is(err, cause) {
			t.Fatal("wrapped error must unwrap to its cause")
		}
	})

	t.Run("registered base error selects its category and stays matchable", func(t *testing.T) {
		err := WrapWithBase(ErrListServersFailed, cause, "ctx")
		var xe *errx.Error
		if !errors.As(err, &xe) {
			t.Fatalf("error %T is not an *errx.Error", err)
		}
		if xe.Code() != errx.CodeServer || xe.Description() != errx.DescServer {
			t.Fatalf("code/category = %s/%s, want %s/%s", xe.Code(), xe.Description(), errx.CodeServer, errx.DescServer)
		}
		if !errors.Is(err, ErrListServersFailed) || !errors.Is(err, cause) {
			t.Fatal("error must match both its base error and its cause")
		}
	})

	t.Run("unregistered base error falls back to the CLI category", func(t *testing.T) {
		unregistered := errors.New("not registered")
		var xe *errx.Error
		if !errors.As(WrapWithBase(unregistered, cause, "ctx"), &xe) {
			t.Fatal("not an *errx.Error")
		}
		if xe.Code() != errx.CodeCLI {
			t.Fatalf("code = %s, want %s", xe.Code(), errx.CodeCLI)
		}
	})
}

func TestWrapWithBaseAndContextAttachesContext(t *testing.T) {
	cause := errors.New("root cause")
	err := WrapWithBaseAndContext(ErrListServersFailed, cause, "ctx", map[string]any{"namespace": "team-a-servers"})
	var xe *errx.Error
	if !errors.As(err, &xe) {
		t.Fatalf("error %T is not an *errx.Error", err)
	}
	if got := xe.Context()["namespace"]; got != "team-a-servers" {
		t.Fatalf("context namespace = %v, want team-a-servers", got)
	}

	bare := WrapWithBaseAndContext(ErrListServersFailed, cause, "ctx", nil)
	if !errors.As(bare, &xe) || len(xe.Context()) != 0 {
		t.Fatalf("nil context must add nothing, got %v", xe.Context())
	}
}

func TestNewSetupStepFailedErrorIsSetupCategory(t *testing.T) {
	err := NewSetupStepFailedError()
	if !errors.Is(err, ErrSetupStepFailed) {
		t.Fatal("error must match ErrSetupStepFailed")
	}
	var xe *errx.Error
	if !errors.As(err, &xe) || xe.Code() != errx.CodeSetup {
		t.Fatalf("want setup category, got %v", err)
	}
}
