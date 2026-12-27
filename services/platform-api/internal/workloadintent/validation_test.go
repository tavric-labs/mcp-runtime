package workloadintent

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
// all. A request that passes input validation fails at BeginTx with a
// non-ErrInvalidInput error, so ErrInvalidInput proves the request was
// rejected before the database was touched.
func validationWriter(t *testing.T) *Writer {
	t.Helper()
	db, _, err := sqlmock.New()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return newWriterForTest(db, &fakeEnqueuer{})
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

func TestUpsertServerIntentValidation(t *testing.T) {
	valid := func() apikit.ServerIntentUpsertRequest {
		return apikit.ServerIntentUpsertRequest{Namespace: "ns", Name: "srv"}
	}
	tests := []struct {
		name        string
		mutate      func(*apikit.ServerIntentUpsertRequest)
		wantInvalid bool
	}{
		{"empty namespace", func(r *apikit.ServerIntentUpsertRequest) { r.Namespace = "" }, true},
		{"whitespace namespace", func(r *apikit.ServerIntentUpsertRequest) { r.Namespace = " \t " }, true},
		{"whitespace name", func(r *apikit.ServerIntentUpsertRequest) { r.Name = "  " }, true},
		{"invalid spec_json", func(r *apikit.ServerIntentUpsertRequest) { r.SpecJSON = json.RawMessage(`{"a":`) }, true},
		{"padded names pass validation", func(r *apikit.ServerIntentUpsertRequest) { r.Namespace, r.Name = " ns ", " srv " }, false},
		{"empty spec_json passes validation", func(r *apikit.ServerIntentUpsertRequest) { r.SpecJSON = nil }, false},
		{"valid spec_json passes validation", func(r *apikit.ServerIntentUpsertRequest) { r.SpecJSON = json.RawMessage(`{"a":1}`) }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(&req)
			_, err := validationWriter(t).UpsertServerIntent(context.Background(), req)
			assertInvalidInput(t, err, tc.wantInvalid)
		})
	}
}

func TestBeginImagePublicationValidation(t *testing.T) {
	valid := func() apikit.ImagePublicationBeginRequest {
		return apikit.ImagePublicationBeginRequest{Namespace: "ns", Registry: "registry.local", Repository: "team/app", Tag: "v1"}
	}
	tests := []struct {
		name        string
		mutate      func(*apikit.ImagePublicationBeginRequest)
		wantInvalid bool
	}{
		{"whitespace namespace", func(r *apikit.ImagePublicationBeginRequest) { r.Namespace = " " }, true},
		{"whitespace registry", func(r *apikit.ImagePublicationBeginRequest) { r.Registry = " " }, true},
		{"whitespace repository", func(r *apikit.ImagePublicationBeginRequest) { r.Repository = " " }, true},
		{"whitespace tag", func(r *apikit.ImagePublicationBeginRequest) { r.Tag = " " }, true},
		{"unknown mutable tag policy", func(r *apikit.ImagePublicationBeginRequest) { r.MutableTagPolicy = "allow_all" }, true},
		{"mutable tag policy is case sensitive", func(r *apikit.ImagePublicationBeginRequest) { r.MutableTagPolicy = "Reject_Overlap" }, true},
		{"empty policy defaults and passes", func(r *apikit.ImagePublicationBeginRequest) { r.MutableTagPolicy = "" }, false},
		{"reject_overlap passes", func(r *apikit.ImagePublicationBeginRequest) { r.MutableTagPolicy = "reject_overlap" }, false},
		{"allow_overlap passes", func(r *apikit.ImagePublicationBeginRequest) { r.MutableTagPolicy = "allow_overlap" }, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(&req)
			_, err := validationWriter(t).BeginImagePublication(context.Background(), req)
			assertInvalidInput(t, err, tc.wantInvalid)
		})
	}
}

func TestRecordServerReceiptValidation(t *testing.T) {
	valid := func() apikit.ServerIntentReceiptRequest {
		return apikit.ServerIntentReceiptRequest{DesiredRevisionID: "rev", FenceEpoch: 1, WorkerID: "w", Outcome: "Applied"}
	}
	tests := []struct {
		name        string
		serverID    string
		mutate      func(*apikit.ServerIntentReceiptRequest)
		wantInvalid bool
	}{
		{"blank server id", " ", func(*apikit.ServerIntentReceiptRequest) {}, true},
		{"blank revision", "s", func(r *apikit.ServerIntentReceiptRequest) { r.DesiredRevisionID = " " }, true},
		{"zero fence epoch", "s", func(r *apikit.ServerIntentReceiptRequest) { r.FenceEpoch = 0 }, true},
		{"negative fence epoch", "s", func(r *apikit.ServerIntentReceiptRequest) { r.FenceEpoch = -1 }, true},
		{"blank worker", "s", func(r *apikit.ServerIntentReceiptRequest) { r.WorkerID = " " }, true},
		{"unknown outcome", "s", func(r *apikit.ServerIntentReceiptRequest) { r.Outcome = "Activated" }, true},
		{"lowercase outcome", "s", func(r *apikit.ServerIntentReceiptRequest) { r.Outcome = "applied" }, true},
		{"empty outcome", "s", func(r *apikit.ServerIntentReceiptRequest) { r.Outcome = "" }, true},
		{"blocked dependency passes", "s", func(r *apikit.ServerIntentReceiptRequest) { r.Outcome = "BlockedDependency" }, false},
		{"valid receipt passes validation", "s", func(*apikit.ServerIntentReceiptRequest) {}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(&req)
			_, err := validationWriter(t).RecordServerReceipt(context.Background(), tc.serverID, req)
			assertInvalidInput(t, err, tc.wantInvalid)
		})
	}
}

func TestRecordServerObservationValidation(t *testing.T) {
	valid := func() apikit.ServerIntentObservationRequest {
		return apikit.ServerIntentObservationRequest{ObserverID: "obs", ObserverEpoch: 1, Health: "Ready"}
	}
	tests := []struct {
		name        string
		serverID    string
		mutate      func(*apikit.ServerIntentObservationRequest)
		wantInvalid bool
	}{
		{"blank server id", " ", func(*apikit.ServerIntentObservationRequest) {}, true},
		{"blank observer", "s", func(r *apikit.ServerIntentObservationRequest) { r.ObserverID = " " }, true},
		{"zero observer epoch", "s", func(r *apikit.ServerIntentObservationRequest) { r.ObserverEpoch = 0 }, true},
		{"unknown health", "s", func(r *apikit.ServerIntentObservationRequest) { r.Health = "Healthy" }, true},
		{"empty health", "s", func(r *apikit.ServerIntentObservationRequest) { r.Health = "" }, true},
		{"revoked is not a workload health", "s", func(r *apikit.ServerIntentObservationRequest) { r.Health = "Revoked" }, true},
		{"valid observation passes validation", "s", func(*apikit.ServerIntentObservationRequest) {}, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			req := valid()
			tc.mutate(&req)
			_, err := validationWriter(t).RecordServerObservation(context.Background(), tc.serverID, req)
			assertInvalidInput(t, err, tc.wantInvalid)
		})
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
		{"nil db", newWriterForTest(nil, &fakeEnqueuer{})},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := tc.w.UpsertServerIntent(ctx, apikit.ServerIntentUpsertRequest{}); !errors.Is(err, ErrDisabled) {
				t.Fatalf("upsert server err=%v want ErrDisabled", err)
			}
			if _, err := tc.w.BeginImagePublication(ctx, apikit.ImagePublicationBeginRequest{}); !errors.Is(err, ErrDisabled) {
				t.Fatalf("begin publication err=%v want ErrDisabled", err)
			}
			if _, err := tc.w.RecordServerReceipt(ctx, "s", apikit.ServerIntentReceiptRequest{}); !errors.Is(err, ErrDisabled) {
				t.Fatalf("server receipt err=%v want ErrDisabled", err)
			}
			if _, err := tc.w.RecordServerObservation(ctx, "s", apikit.ServerIntentObservationRequest{}); !errors.Is(err, ErrDisabled) {
				t.Fatalf("server observation err=%v want ErrDisabled", err)
			}
		})
	}
	t.Run("nil enqueuer disables server upsert", func(t *testing.T) {
		w := newWriterForTest(db, nil)
		if _, err := w.UpsertServerIntent(ctx, apikit.ServerIntentUpsertRequest{}); !errors.Is(err, ErrDisabled) {
			t.Fatalf("err=%v want ErrDisabled", err)
		}
	})
}

func TestEnumValidatorsAcceptExactlyTheDocumentedValues(t *testing.T) {
	tests := []struct {
		name     string
		validate func(string) bool
		accepted []string
		rejected []string
	}{
		{"outcome", validOutcome,
			[]string{"Applied", "Cleaned", "Superseded", "Failed", "Terminal", "BlockedDependency"},
			[]string{"", "Activated", "applied", " Applied", "Unknown"}},
		{"health", validHealth,
			[]string{"Pending", "Progressing", "Ready", "Degraded", "Deleted", "Unknown"},
			[]string{"", "ready", "Revoked", "Healthy", "Failed"}},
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

func TestNormalizeSpecJSON(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{"empty becomes empty object", "", `{}`, false},
		{"whitespace becomes empty object", " \n\t ", `{}`, false},
		{"keys are sorted and whitespace removed", ` { "b": 1, "a": {"d": true, "c": [1, 2]} } `, `{"a":{"c":[1,2],"d":true},"b":1}`, false},
		{"array order is preserved", `[3,1,2]`, `[3,1,2]`, false},
		{"invalid json", `{"a":`, "", true},
		{"trailing garbage", `{} {}`, "", true},
		{"bare word", `nope`, "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeSpecJSON(json.RawMessage(tc.raw))
			if tc.wantErr {
				if !errors.Is(err, ErrInvalidInput) {
					t.Fatalf("err=%v want ErrInvalidInput", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}

func TestDigestBytes(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", "sha256:e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"},
		{"abc", "abc", "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := digestBytes([]byte(tc.in)); got != tc.want {
				t.Fatalf("got %s want %s", got, tc.want)
			}
		})
	}
}

func TestDedupeOrderedStrings(t *testing.T) {
	tests := []struct {
		name string
		in   []string
		want []string
	}{
		{"nil", nil, []string{}},
		{"first occurrence order kept", []string{"b", "a", "c"}, []string{"b", "a", "c"}},
		{"later duplicates dropped", []string{"a", "b", "a", "c", "b"}, []string{"a", "b", "c"}},
		{"values trimmed before comparing", []string{" a ", "a", "\tb"}, []string{"a", "b"}},
		{"blank entries dropped", []string{"", " ", "a"}, []string{"a"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := dedupeOrderedStrings(tc.in)
			if got == nil || strings.Join(got, "|") != strings.Join(tc.want, "|") || len(got) != len(tc.want) {
				t.Fatalf("got %#v want %#v", got, tc.want)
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
