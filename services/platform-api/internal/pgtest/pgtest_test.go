package pgtest

import (
	"fmt"
	"strings"
	"testing"
)

type fakeT struct {
	skipped, fatal string
}

func (f *fakeT) Helper()        {}
func (f *fakeT) Skip(a ...any)  { f.skipped = "skip" }
func (f *fakeT) Fatal(a ...any) { f.fatal = strings.TrimSpace(fmt.Sprint(a...)) }

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestMissingDSNSkipsByDefault(t *testing.T) {
	f := &fakeT{}
	resolve(f, env(nil))
	if f.skipped == "" || f.fatal != "" {
		t.Fatalf("skipped=%q fatal=%q, want skip only", f.skipped, f.fatal)
	}
}

func TestMissingDSNFailsWhenPostgresRequired(t *testing.T) {
	f := &fakeT{}
	resolve(f, env(map[string]string{RequireEnv: "1"}))
	if f.fatal == "" || f.skipped != "" {
		t.Fatalf("skipped=%q fatal=%q, want fatal when %s=1", f.skipped, f.fatal, RequireEnv)
	}
}

func TestNonLocalDSNIsRejected(t *testing.T) {
	for _, dsn := range []string{
		"postgres://u:p@db.example.com:5432/postgres",
		"mysql://u:p@127.0.0.1/x",
		"postgres://u:p@127.0.0.1/postgres?host=db.example.com",
		"host=127.0.0.1 dbname=x",
	} {
		f := &fakeT{}
		resolve(f, env(map[string]string{DSNEnv: dsn}))
		if f.fatal == "" {
			t.Errorf("dsn %q accepted", dsn)
		}
	}
}

func TestLegacyDSNNamesAreFallbacksAndNewNameWins(t *testing.T) {
	local := "postgres://u:p@127.0.0.1:5432/postgres"
	f := &fakeT{}
	if got := resolve(f, env(map[string]string{"PLATFORM_SESSION_TEST_DSN": local})); got != local || f.fatal != "" || f.skipped != "" {
		t.Fatalf("legacy fallback: got %q %+v", got, f)
	}
	other := "postgres://u:p@localhost:5432/other"
	if got := resolve(&fakeT{}, env(map[string]string{DSNEnv: other, "PLATFORM_SESSION_TEST_DSN": local})); got != other {
		t.Fatalf("new name must win, got %q", got)
	}
}
