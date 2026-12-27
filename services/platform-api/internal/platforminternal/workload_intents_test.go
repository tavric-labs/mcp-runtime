package platforminternal

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"mcp-platform-api/internal/workloadintent"
	"mcp-runtime/pkg/apikit"
)

func doInternalReq(t *testing.T, mux http.Handler, method, path, token string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatalf("encode body: %v", err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, req)
	return rr
}

func TestWorkloadIntentsAuthDisabledAndConflictMapping(t *testing.T) {
	store := &stubWorkloadIntentStore{
		server: apikit.ServerIntent{ServerID: "srv-1", Namespace: "mcp-team-alpha", Name: "billing", DesiredRevisionID: "rev-1"},
	}
	mux := http.NewServeMux()
	Handler{Store: store, Token: "secret-internal"}.Register(mux)

	// Missing auth -> 401
	rr := doInternalReq(t, mux, http.MethodGet, "/internal/workload-intents/servers", "", nil)
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated status = %d, want 401", rr.Code)
	}

	// Disabled journal -> 503
	store.disabled = true
	rr = doInternalReq(t, mux, http.MethodGet, "/internal/workload-intents/servers", "secret-internal", nil)
	if rr.Code != http.StatusServiceUnavailable {
		t.Fatalf("disabled status = %d, want 503", rr.Code)
	}
	store.disabled = false

	// Stale receipt -> 409
	store.receiptErr = workloadintent.ErrStaleReceipt
	rr = doInternalReq(t, mux, http.MethodPut, "/internal/workload-intents/servers/srv-1/receipt", "secret-internal", apikit.ServerIntentReceiptRequest{
		DesiredRevisionID: "rev-1", FenceEpoch: 1, Outcome: apikit.WorkloadIntentOutcomeApplied, WorkerID: "w-1",
	})
	if rr.Code != http.StatusConflict {
		t.Fatalf("stale receipt status = %d, want 409", rr.Code)
	}
	store.receiptErr = nil

	// Stale observation -> 409
	store.observationErr = workloadintent.ErrStaleObservation
	rr = doInternalReq(t, mux, http.MethodPut, "/internal/workload-intents/servers/srv-1/observation", "secret-internal", apikit.ServerIntentObservationRequest{
		ObserverID: "obs-1", ObserverEpoch: 1, Health: apikit.WorkloadIntentHealthReady,
	})
	if rr.Code != http.StatusConflict {
		t.Fatalf("stale observation status = %d, want 409", rr.Code)
	}
	store.observationErr = nil

	// Mutable-tag overlap conflict -> 409
	store.beginPubErr = workloadintent.ErrTagOverlapConflict
	rr = doInternalReq(t, mux, http.MethodPost, "/internal/workload-intents/publications", "secret-internal", apikit.ImagePublicationBeginRequest{
		PublicationID: "pub-1", Namespace: "mcp-team-alpha", Registry: "registry.local", Repository: "alpha/app", Tag: "latest",
	})
	if rr.Code != http.StatusConflict {
		t.Fatalf("tag overlap status = %d, want 409", rr.Code)
	}
	store.beginPubErr = nil

	// Happy path observer lease + restart creation
	rr = doInternalReq(t, mux, http.MethodPost, "/internal/workload-intents/observer-lease", "secret-internal", apikit.WorkloadObserverLeaseRequest{
		ObserverID: "obs-1",
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("observer lease status = %d, want 200", rr.Code)
	}
	rr = doInternalReq(t, mux, http.MethodPost, "/internal/workload-intents/restarts", "secret-internal", apikit.RestartOperationCreateRequest{
		OperationID: "op-1", RequestedBy: "admin", TargetComponents: []string{"gateway"},
	})
	if rr.Code != http.StatusCreated {
		t.Fatalf("create restart status = %d, want 201", rr.Code)
	}
}
