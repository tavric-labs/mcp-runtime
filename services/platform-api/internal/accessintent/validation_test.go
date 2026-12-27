package accessintent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"

	"mcp-runtime/pkg/apikit"
)

// validationWriter returns a Writer whose database accepts no statements at
// all. Any request that passes input validation fails at BeginTx with a
// non-ErrInvalidInput error, so ErrInvalidInput proves rejection happened
// before the database was touched.
func validationWriter(t *testing.T) *Writer {
	t.Helper()
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return &Writer{db: db, queue: &fakeJobInserter{}}
}

const validCSR = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func validGrantRequest() apikit.GrantIntentUpsertRequest {
	return apikit.GrantIntentUpsertRequest{Namespace: "ns", Name: "grant", TeamID: "team", ServerName: "srv", ServerUID: "uid"}
}

func TestUpsertGrantIntentValidation(t *testing.T) {
	tests := []struct {
		name    string
		mutate  func(*apikit.GrantIntentUpsertRequest)
		wantErr error // nil means "passes validation" (fails later at the empty database)
	}{
		{"empty namespace", func(r *apikit.GrantIntentUpsertRequest) { r.Namespace = "" }, ErrInvalidInput},
		{"whitespace namespace", func(r *apikit.GrantIntentUpsertRequest) { r.Namespace = " \t " }, ErrInvalidInput},
		{"whitespace name", func(r *apikit.GrantIntentUpsertRequest) { r.Name = "  " }, ErrInvalidInput},
		{"whitespace team_id", func(r *apikit.GrantIntentUpsertRequest) { r.TeamID = "\n" }, ErrInvalidInput},
		{"whitespace server_name", func(r *apikit.GrantIntentUpsertRequest) { r.ServerName = " " }, ErrInvalidInput},
		{"whitespace server_uid", func(r *apikit.GrantIntentUpsertRequest) { r.ServerUID = " " }, ErrInvalidInput},
		{"invalid spec_json", func(r *apikit.GrantIntentUpsertRequest) { r.SpecJSON = json.RawMessage(`{"a":`) }, ErrInvalidInput},
		{"padded fields pass validation", func(r *apikit.GrantIntentUpsertRequest) { r.Namespace = " ns " }, nil},
		{"empty spec_json defaults and passes", func(r *apikit.GrantIntentUpsertRequest) { r.SpecJSON = nil }, nil},
		{"valid spec_json passes", func(r *apikit.GrantIntentUpsertRequest) { r.SpecJSON = json.RawMessage(`{"a":1}`) }, nil},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := validGrantRequest()
			tc.mutate(&req)
			_, err := validationWriter(t).UpsertGrantIntent(context.Background(), req)
			assertInvalidInput(t, err, tc.wantErr != nil)
		})
	}
}

func assertInvalidInput(t *testing.T, err error, wantInvalid bool) {
	t.Helper()
	if err == nil {
		t.Fatal("expected an error (empty database), got nil")
	}
	if got := errors.Is(err, ErrInvalidInput); got != wantInvalid {
		t.Fatalf("errors.Is(ErrInvalidInput)=%v want %v (err=%v)", got, wantInvalid, err)
	}
}

func TestWriterReturnsErrDisabledWithoutBackingServices(t *testing.T) {
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()
	for _, tc := range []struct {
		name string
		w    *Writer
	}{
		{"nil writer", nil},
		{"nil db", &Writer{queue: &fakeJobInserter{}}},
		{"nil queue", &Writer{db: db}},
	} {
		t.Run("upsert grant "+tc.name, func(t *testing.T) {
			if _, err := tc.w.UpsertGrantIntent(ctx, validGrantRequest()); !errors.Is(err, ErrDisabled) {
				t.Fatalf("err=%v want ErrDisabled", err)
			}
		})
		t.Run("create enrollment "+tc.name, func(t *testing.T) {
			_, _, err := tc.w.CreateEnrollmentIntent(ctx, apikit.EnrollmentIntentCreateRequest{})
			if !errors.Is(err, ErrDisabled) {
				t.Fatalf("err=%v want ErrDisabled", err)
			}
		})
	}
	// Receipt and observation paths only need the database, not the queue.
	for _, tc := range []struct {
		name string
		w    *Writer
	}{{"nil writer", nil}, {"nil db", &Writer{queue: &fakeJobInserter{}}}} {
		t.Run("receipts "+tc.name, func(t *testing.T) {
			if _, err := tc.w.RecordGrantReceipt(ctx, "g", apikit.GrantIntentReceiptRequest{}); !errors.Is(err, ErrDisabled) {
				t.Fatalf("grant receipt err=%v", err)
			}
			if _, err := tc.w.RecordEnrollmentReceipt(ctx, "o", apikit.EnrollmentIntentReceiptRequest{}); !errors.Is(err, ErrDisabled) {
				t.Fatalf("enrollment receipt err=%v", err)
			}
			if _, err := tc.w.RecordGrantObservation(ctx, "g", apikit.GrantIntentObservationRequest{}); !errors.Is(err, ErrDisabled) {
				t.Fatalf("observation err=%v", err)
			}
			if _, err := tc.w.RecordAgentCleanupReceipt(ctx, "a", apikit.AgentCleanupReceiptRequest{}); !errors.Is(err, ErrDisabled) {
				t.Fatalf("cleanup receipt err=%v", err)
			}
		})
	}
}

func TestCreateEnrollmentIntentValidation(t *testing.T) {
	valid := func() apikit.EnrollmentIntentCreateRequest {
		return apikit.EnrollmentIntentCreateRequest{SessionUID: "su", ServerUID: "sv", Namespace: "ns", SessionName: "sess", CSRSHA256: validCSR}
	}
	tests := []struct {
		name        string
		mutate      func(*apikit.EnrollmentIntentCreateRequest)
		wantInvalid bool
	}{
		{"whitespace session_uid", func(r *apikit.EnrollmentIntentCreateRequest) { r.SessionUID = " " }, true},
		{"whitespace server_uid", func(r *apikit.EnrollmentIntentCreateRequest) { r.ServerUID = " " }, true},
		{"whitespace namespace", func(r *apikit.EnrollmentIntentCreateRequest) { r.Namespace = " " }, true},
		{"whitespace session_name", func(r *apikit.EnrollmentIntentCreateRequest) { r.SessionName = " " }, true},
		{"empty csr", func(r *apikit.EnrollmentIntentCreateRequest) { r.CSRSHA256 = "" }, true},
		{"short csr", func(r *apikit.EnrollmentIntentCreateRequest) { r.CSRSHA256 = validCSR[:63] }, true},
		{"long csr", func(r *apikit.EnrollmentIntentCreateRequest) { r.CSRSHA256 = validCSR + "0" }, true},
		{"non-hex csr", func(r *apikit.EnrollmentIntentCreateRequest) { r.CSRSHA256 = strings.Repeat("g", 64) }, true},
		{"uppercase csr is lowered and accepted", func(r *apikit.EnrollmentIntentCreateRequest) { r.CSRSHA256 = strings.ToUpper(validCSR) }, false},
		{"padded csr is trimmed and accepted", func(r *apikit.EnrollmentIntentCreateRequest) { r.CSRSHA256 = " " + validCSR + " " }, false},
		{"valid request passes validation", func(*apikit.EnrollmentIntentCreateRequest) {}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(&req)
			_, _, err := validationWriter(t).CreateEnrollmentIntent(context.Background(), req)
			assertInvalidInput(t, err, tc.wantInvalid)
		})
	}
}

func TestRecordGrantReceiptValidation(t *testing.T) {
	valid := func() apikit.GrantIntentReceiptRequest {
		return apikit.GrantIntentReceiptRequest{DesiredRevisionID: "rev", FenceEpoch: 1, WorkerID: "w", Outcome: "Applied"}
	}
	tests := []struct {
		name        string
		grantID     string
		mutate      func(*apikit.GrantIntentReceiptRequest)
		wantInvalid bool
	}{
		{"blank grant id", " ", func(*apikit.GrantIntentReceiptRequest) {}, true},
		{"blank revision", "g", func(r *apikit.GrantIntentReceiptRequest) { r.DesiredRevisionID = " " }, true},
		{"zero fence epoch", "g", func(r *apikit.GrantIntentReceiptRequest) { r.FenceEpoch = 0 }, true},
		{"negative fence epoch", "g", func(r *apikit.GrantIntentReceiptRequest) { r.FenceEpoch = -1 }, true},
		{"blank worker", "g", func(r *apikit.GrantIntentReceiptRequest) { r.WorkerID = " " }, true},
		{"unknown outcome", "g", func(r *apikit.GrantIntentReceiptRequest) { r.Outcome = "Activated" }, true},
		{"lowercase outcome", "g", func(r *apikit.GrantIntentReceiptRequest) { r.Outcome = "applied" }, true},
		{"empty outcome", "g", func(r *apikit.GrantIntentReceiptRequest) { r.Outcome = "" }, true},
		{"valid receipt passes validation", "g", func(*apikit.GrantIntentReceiptRequest) {}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(&req)
			_, err := validationWriter(t).RecordGrantReceipt(context.Background(), tc.grantID, req)
			assertInvalidInput(t, err, tc.wantInvalid)
		})
	}
}

func TestRecordEnrollmentReceiptValidation(t *testing.T) {
	valid := func() apikit.EnrollmentIntentReceiptRequest {
		return apikit.EnrollmentIntentReceiptRequest{DesiredRevisionID: "rev", FenceEpoch: 1, WorkerID: "w", Outcome: "Applied"}
	}
	tests := []struct {
		name        string
		opID        string
		mutate      func(*apikit.EnrollmentIntentReceiptRequest)
		wantInvalid bool
	}{
		{"blank operation id", " ", func(*apikit.EnrollmentIntentReceiptRequest) {}, true},
		{"blank revision", "op", func(r *apikit.EnrollmentIntentReceiptRequest) { r.DesiredRevisionID = "" }, true},
		{"zero fence epoch", "op", func(r *apikit.EnrollmentIntentReceiptRequest) { r.FenceEpoch = 0 }, true},
		{"blank worker", "op", func(r *apikit.EnrollmentIntentReceiptRequest) { r.WorkerID = "" }, true},
		{"cleaned is not an enrollment outcome", "op", func(r *apikit.EnrollmentIntentReceiptRequest) { r.Outcome = "Cleaned" }, true},
		{"activation through receipt is rejected", "op", func(r *apikit.EnrollmentIntentReceiptRequest) { r.State = "Activated" }, true},
		{"unknown state", "op", func(r *apikit.EnrollmentIntentReceiptRequest) { r.State = "Bogus" }, true},
		{"padded activated state is still rejected", "op", func(r *apikit.EnrollmentIntentReceiptRequest) { r.State = " Activated " }, true},
		{"empty state passes validation", "op", func(r *apikit.EnrollmentIntentReceiptRequest) { r.State = "" }, false},
		{"issued state passes validation", "op", func(r *apikit.EnrollmentIntentReceiptRequest) { r.State = "Issued" }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(&req)
			_, err := validationWriter(t).RecordEnrollmentReceipt(context.Background(), tc.opID, req)
			assertInvalidInput(t, err, tc.wantInvalid)
		})
	}
}

func TestRecordAgentCleanupReceiptValidation(t *testing.T) {
	valid := func() apikit.AgentCleanupReceiptRequest {
		return apikit.AgentCleanupReceiptRequest{DesiredRevisionID: "rev", FenceEpoch: 1, WorkerID: "w", Outcome: "Cleaned"}
	}
	tests := []struct {
		name        string
		agentID     string
		mutate      func(*apikit.AgentCleanupReceiptRequest)
		wantInvalid bool
	}{
		{"blank agent id", " ", func(*apikit.AgentCleanupReceiptRequest) {}, true},
		{"blank revision", "a", func(r *apikit.AgentCleanupReceiptRequest) { r.DesiredRevisionID = " " }, true},
		{"zero fence epoch", "a", func(r *apikit.AgentCleanupReceiptRequest) { r.FenceEpoch = 0 }, true},
		{"blank worker", "a", func(r *apikit.AgentCleanupReceiptRequest) { r.WorkerID = " " }, true},
		{"applied is not a cleanup outcome", "a", func(r *apikit.AgentCleanupReceiptRequest) { r.Outcome = "Applied" }, true},
		{"valid receipt passes validation", "a", func(*apikit.AgentCleanupReceiptRequest) {}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(&req)
			_, err := validationWriter(t).RecordAgentCleanupReceipt(context.Background(), tc.agentID, req)
			assertInvalidInput(t, err, tc.wantInvalid)
		})
	}
}

func TestRecordGrantObservationValidation(t *testing.T) {
	valid := func() apikit.GrantIntentObservationRequest {
		return apikit.GrantIntentObservationRequest{ObserverID: "obs", ObserverEpoch: 1, Health: "Ready", PropagationStatus: "Verified", ServingReplicas: 2, AcknowledgedReplicas: 2}
	}
	tests := []struct {
		name        string
		grantID     string
		mutate      func(*apikit.GrantIntentObservationRequest)
		wantInvalid bool
	}{
		{"blank grant id", " ", func(*apikit.GrantIntentObservationRequest) {}, true},
		{"blank observer", "g", func(r *apikit.GrantIntentObservationRequest) { r.ObserverID = " " }, true},
		{"zero observer epoch", "g", func(r *apikit.GrantIntentObservationRequest) { r.ObserverEpoch = 0 }, true},
		{"unknown health", "g", func(r *apikit.GrantIntentObservationRequest) { r.Health = "Healthy" }, true},
		{"empty health", "g", func(r *apikit.GrantIntentObservationRequest) { r.Health = "" }, true},
		{"unknown propagation", "g", func(r *apikit.GrantIntentObservationRequest) { r.PropagationStatus = "Done" }, true},
		{"negative serving replicas", "g", func(r *apikit.GrantIntentObservationRequest) { r.ServingReplicas = -1 }, true},
		{"negative acknowledged replicas", "g", func(r *apikit.GrantIntentObservationRequest) { r.AcknowledgedReplicas = -1 }, true},
		{"acknowledged exceeds serving", "g", func(r *apikit.GrantIntentObservationRequest) { r.ServingReplicas, r.AcknowledgedReplicas = 2, 3 }, true},
		{"empty propagation defaults to unknown and passes", "g", func(r *apikit.GrantIntentObservationRequest) { r.PropagationStatus = "" }, false},
		{"acknowledged without serving count passes", "g", func(r *apikit.GrantIntentObservationRequest) { r.ServingReplicas, r.AcknowledgedReplicas = 0, 3 }, false},
		{"acknowledged equals serving passes", "g", func(r *apikit.GrantIntentObservationRequest) { r.ServingReplicas, r.AcknowledgedReplicas = 3, 3 }, false},
		{"valid observation passes validation", "g", func(*apikit.GrantIntentObservationRequest) {}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(&req)
			_, err := validationWriter(t).RecordGrantObservation(context.Background(), tc.grantID, req)
			assertInvalidInput(t, err, tc.wantInvalid)
		})
	}
}

func TestEnumValidatorsAcceptExactlyTheDocumentedValues(t *testing.T) {
	tests := []struct {
		name     string
		validate func(string) bool
		accepted []string
		rejected []string
	}{
		{"grant outcome", validGrantOutcome,
			[]string{"Applied", "Cleaned", "Superseded", "Failed", "Terminal"},
			[]string{"", "Activated", "applied", " Applied", "Unknown"}},
		{"access health", validAccessHealth,
			[]string{"Pending", "Progressing", "Ready", "Degraded", "Revoked", "Deleted", "Unknown"},
			[]string{"", "ready", "Healthy", "Failed"}},
		{"propagation status", validPropagationStatus,
			[]string{"Verified", "Pending", "Unverified", "Unknown"},
			[]string{"", "verified", "Applied", "Failed"}},
		{"enrollment receipt outcome", validEnrollmentReceiptOutcome,
			[]string{"Applied", "Superseded", "Failed", "Terminal"},
			[]string{"", "Cleaned", "Activated", "applied"}},
		{"enrollment receipt state", validEnrollmentReceiptState,
			[]string{"Pending", "Submitted", "Issued", "Revoked", "Failed", "Superseded"},
			[]string{"", "Activated", "issued", "Applied"}},
		{"agent cleanup outcome", validAgentCleanupOutcome,
			[]string{"Cleaned", "Superseded", "Failed", "Terminal"},
			[]string{"", "Applied", "Activated", "cleaned"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for _, v := range tc.accepted {
				if !tc.validate(v) {
					t.Errorf("%q rejected, want accepted", v)
				}
			}
			for _, v := range tc.rejected {
				if tc.validate(v) {
					t.Errorf("%q accepted, want rejected", v)
				}
			}
		})
	}
}

func TestTruncateSanitized(t *testing.T) {
	tests := []struct {
		name   string
		raw    string
		maxLen int
		want   string
	}{
		{"newlines and carriage returns become spaces", "a\r\nb\nc", 100, "a  b c"},
		{"surrounding whitespace trimmed", "  hi \n", 100, "hi"},
		{"exactly max length unchanged", "abcd", 4, "abcd"},
		{"over max length cut", "abcdef", 4, "abcd"},
		{"empty", "", 4, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := truncateSanitized(tc.raw, tc.maxLen); got != tc.want {
				t.Fatalf("got %q want %q", got, tc.want)
			}
		})
	}
}

func TestValidateCSRSHA256(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		wantErr bool
	}{
		{"valid lowercase hex", validCSR, false},
		{"uppercase hex rejected", strings.ToUpper(validCSR), true},
		{"63 chars", validCSR[:63], true},
		{"65 chars", validCSR + "a", true},
		{"non-hex char at end", validCSR[:63] + "g", true},
		{"empty", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := validateCSRSHA256(tc.raw)
			if (err != nil) != tc.wantErr || (err != nil && !errors.Is(err, ErrInvalidInput)) {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
		})
	}
}
