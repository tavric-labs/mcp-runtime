package teamintent

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"mcp-runtime/pkg/apikit"
)

func TestValidOperationKey(t *testing.T) {
	tests := []struct {
		name  string
		key   string
		limit int
		want  bool
	}{
		{"empty", "", 128, false},
		{"printable ascii", "abc-123_XYZ.~!", 128, true},
		{"single char", "a", 128, true},
		{"at limit", strings.Repeat("k", 128), 128, true},
		{"over limit", strings.Repeat("k", 129), 128, false},
		{"actor at limit", strings.Repeat("a", 256), 256, true},
		{"actor over limit", strings.Repeat("a", 257), 256, false},
		{"space rejected", "a b", 128, false},
		{"leading space rejected", " ab", 128, false},
		{"tab rejected", "a\tb", 128, false},
		{"newline rejected", "a\nb", 128, false},
		{"lowest accepted char", "!", 128, true},
		{"highest accepted char", "~", 128, true},
		{"DEL rejected", "a\x7fb", 128, false},
		{"non-ascii rejected", "café", 128, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := validOperationKey(tc.key, tc.limit); got != tc.want {
				t.Fatalf("validOperationKey(%q, %d) = %v, want %v", tc.key, tc.limit, got, tc.want)
			}
		})
	}
}

func TestValidOutcomeAndHealth(t *testing.T) {
	outcomes := []struct {
		name string
		in   string
		want bool
	}{
		{"applied", "Applied", true},
		{"cleaned", "Cleaned", true},
		{"superseded", "Superseded", true},
		{"failed", "Failed", true},
		{"terminal", "Terminal", true},
		{"empty", "", false},
		{"unknown", "Done", false},
		{"lowercase", "applied", false},
		{"uppercase", "APPLIED", false},
		{"health value is not an outcome", "Ready", false},
		{"padded", " Applied", false},
	}
	for _, tc := range outcomes {
		t.Run("outcome/"+tc.name, func(t *testing.T) {
			if got := validOutcome(tc.in); got != tc.want {
				t.Fatalf("validOutcome(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
	healths := []struct {
		name string
		in   string
		want bool
	}{
		{"pending", "Pending", true},
		{"progressing", "Progressing", true},
		{"ready", "Ready", true},
		{"degraded", "Degraded", true},
		{"deleted", "Deleted", true},
		{"unknown", "Unknown", true},
		{"empty", "", false},
		{"unrecognized", "Healthy", false},
		{"lowercase", "ready", false},
		{"outcome value is not a health", "Applied", false},
		{"padded", "Ready ", false},
	}
	for _, tc := range healths {
		t.Run("health/"+tc.name, func(t *testing.T) {
			if got := validHealth(tc.in); got != tc.want {
				t.Fatalf("validHealth(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestTruncateSanitized(t *testing.T) {
	tests := []struct {
		name   string
		in     string
		maxLen int
		want   string
	}{
		{"empty", "", 10, ""},
		{"unchanged", "boom", 10, "boom"},
		{"newline to space", "a\nb", 10, "a b"},
		{"carriage return to space", "a\rb", 10, "a b"},
		{"crlf to two spaces", "a\r\nb", 10, "a  b"},
		{"trims surrounding whitespace and newlines", "\n  boom \r\n", 10, "boom"},
		{"exact length kept", "abcde", 5, "abcde"},
		{"over length truncated", "abcdef", 5, "abcde"},
		{"truncation after sanitizing", "ab\ncdef", 5, "ab cd"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := truncateSanitized(tc.in, tc.maxLen); got != tc.want {
				t.Fatalf("truncateSanitized(%q, %d) = %q, want %q", tc.in, tc.maxLen, got, tc.want)
			}
		})
	}
}

func TestReplayKeyHash(t *testing.T) {
	// sha256("abc") is a published test vector.
	const abc = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if got := replayKeyHash("abc"); got != abc {
		t.Fatalf("replayKeyHash(abc) = %s, want %s", got, abc)
	}
	if got := replayKeyHash("abd"); got == abc {
		t.Fatalf("distinct keys produced the same hash %s", got)
	}
	if got := replayKeyHash("abc"); got != abc {
		t.Fatalf("replayKeyHash is not deterministic: %s", got)
	}
}

// newMockWriter returns a Writer whose database accepts no statements at all,
// so any request that reaches the database fails the expectations check.
func newMockWriter(t *testing.T) (*Writer, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &Writer{db: db}, mock
}

func TestLookupAcceptanceRejectsInvalidInputBeforeDatabase(t *testing.T) {
	tests := []struct {
		name, actor, kind, key string
	}{
		{"empty actor", "", apikit.OperationTeamCreate, "key-1"},
		{"actor with space", "user 1", apikit.OperationTeamCreate, "key-1"},
		{"actor over 256", strings.Repeat("a", 257), apikit.OperationTeamCreate, "key-1"},
		{"empty key", "user-1", apikit.OperationTeamCreate, ""},
		{"key over 128", "user-1", apikit.OperationTeamCreate, strings.Repeat("k", 129)},
		{"key with DEL", "user-1", apikit.OperationTeamCreate, "k\x7f"},
		{"key non-ascii", "user-1", apikit.OperationTeamCreate, "ké"},
		{"unsupported kind", "user-1", "team.delete", "key-1"},
		{"empty kind", "user-1", "", "key-1"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, mock := newMockWriter(t)
			// A nil tx proves no database work is attempted for rejected input.
			_, found, err := w.LookupAcceptance(context.Background(), nil, tc.actor, tc.kind, tc.key, "hash")
			if !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			if found {
				t.Fatal("rejected lookup reported an acceptance")
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestWriterMethodsFailClosedWhenDisabled(t *testing.T) {
	var w *Writer
	ctx := context.Background()
	check := func(t *testing.T, err error) {
		t.Helper()
		if !errors.Is(err, ErrDisabled) {
			t.Fatalf("err = %v, want ErrDisabled", err)
		}
	}
	t.Run("ListIntents", func(t *testing.T) { _, err := w.ListIntents(ctx); check(t, err) })
	t.Run("GetIntent", func(t *testing.T) { _, _, err := w.GetIntent(ctx, "team-1"); check(t, err) })
	t.Run("ClaimFence", func(t *testing.T) { _, err := w.ClaimFence(ctx, "team-1", "w"); check(t, err) })
	t.Run("RecordReceipt", func(t *testing.T) {
		_, err := w.RecordReceipt(ctx, "team-1", apikit.TeamIntentReceiptRequest{})
		check(t, err)
	})
	t.Run("ClaimObserverLease", func(t *testing.T) { _, err := w.ClaimObserverLease(ctx, "", "o"); check(t, err) })
	t.Run("RecordObservation", func(t *testing.T) {
		_, err := w.RecordObservation(ctx, "team-1", apikit.TeamIntentObservationRequest{})
		check(t, err)
	})
	t.Run("GetOperation", func(t *testing.T) { _, _, err := w.GetOperation(ctx, "op", "actor"); check(t, err) })
	t.Run("Writer with nil database", func(t *testing.T) {
		_, err := (&Writer{}).ClaimFence(ctx, "team-1", "w")
		check(t, err)
	})
}

func TestClaimFenceAndObserverLeaseRejectMissingIdentity(t *testing.T) {
	tests := []struct {
		name string
		call func(w *Writer) error
	}{
		{"fence missing team", func(w *Writer) error { _, err := w.ClaimFence(context.Background(), "", "worker"); return err }},
		{"fence blank team", func(w *Writer) error { _, err := w.ClaimFence(context.Background(), "  ", "worker"); return err }},
		{"fence missing worker", func(w *Writer) error { _, err := w.ClaimFence(context.Background(), "team-1", ""); return err }},
		{"fence blank worker", func(w *Writer) error { _, err := w.ClaimFence(context.Background(), "team-1", " \t"); return err }},
		{"observer lease missing observer", func(w *Writer) error {
			_, err := w.ClaimObserverLease(context.Background(), "default", " ")
			return err
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, mock := newMockWriter(t)
			if err := tc.call(w); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRecordReceiptRejectsInvalidRequestBeforeDatabase(t *testing.T) {
	valid := apikit.TeamIntentReceiptRequest{
		DesiredRevisionID: "rev-1",
		FenceEpoch:        1,
		WorkerID:          "worker-1",
		Outcome:           apikit.TeamIntentOutcomeApplied,
	}
	tests := []struct {
		name   string
		teamID string
		mutate func(r *apikit.TeamIntentReceiptRequest)
	}{
		{"missing team", "", func(r *apikit.TeamIntentReceiptRequest) {}},
		{"blank team", "  ", func(r *apikit.TeamIntentReceiptRequest) {}},
		{"missing revision", "team-1", func(r *apikit.TeamIntentReceiptRequest) { r.DesiredRevisionID = " " }},
		{"zero fence epoch", "team-1", func(r *apikit.TeamIntentReceiptRequest) { r.FenceEpoch = 0 }},
		{"negative fence epoch", "team-1", func(r *apikit.TeamIntentReceiptRequest) { r.FenceEpoch = -1 }},
		{"missing worker", "team-1", func(r *apikit.TeamIntentReceiptRequest) { r.WorkerID = "" }},
		{"missing outcome", "team-1", func(r *apikit.TeamIntentReceiptRequest) { r.Outcome = "" }},
		{"unknown outcome", "team-1", func(r *apikit.TeamIntentReceiptRequest) { r.Outcome = "Done" }},
		{"case-variant outcome", "team-1", func(r *apikit.TeamIntentReceiptRequest) { r.Outcome = "applied" }},
		{"health value as outcome", "team-1", func(r *apikit.TeamIntentReceiptRequest) { r.Outcome = apikit.TeamIntentHealthReady }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, mock := newMockWriter(t)
			req := valid
			tc.mutate(&req)
			if _, err := w.RecordReceipt(context.Background(), tc.teamID, req); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestRecordObservationRejectsInvalidRequestBeforeDatabase(t *testing.T) {
	valid := apikit.TeamIntentObservationRequest{
		ObserverID:    "observer-1",
		ObserverEpoch: 1,
		Health:        apikit.TeamIntentHealthReady,
	}
	tests := []struct {
		name   string
		teamID string
		mutate func(r *apikit.TeamIntentObservationRequest)
	}{
		{"missing team", "", func(r *apikit.TeamIntentObservationRequest) {}},
		{"blank team", " ", func(r *apikit.TeamIntentObservationRequest) {}},
		{"missing observer", "team-1", func(r *apikit.TeamIntentObservationRequest) { r.ObserverID = "" }},
		{"zero observer epoch", "team-1", func(r *apikit.TeamIntentObservationRequest) { r.ObserverEpoch = 0 }},
		{"negative observer epoch", "team-1", func(r *apikit.TeamIntentObservationRequest) { r.ObserverEpoch = -3 }},
		{"missing health", "team-1", func(r *apikit.TeamIntentObservationRequest) { r.Health = "" }},
		{"unknown health", "team-1", func(r *apikit.TeamIntentObservationRequest) { r.Health = "Healthy" }},
		{"case-variant health", "team-1", func(r *apikit.TeamIntentObservationRequest) { r.Health = "ready" }},
		{"outcome value as health", "team-1", func(r *apikit.TeamIntentObservationRequest) { r.Health = apikit.TeamIntentOutcomeApplied }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			w, mock := newMockWriter(t)
			req := valid
			tc.mutate(&req)
			if _, err := w.RecordObservation(context.Background(), tc.teamID, req); !errors.Is(err, ErrInvalidInput) {
				t.Fatalf("err = %v, want ErrInvalidInput", err)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}
