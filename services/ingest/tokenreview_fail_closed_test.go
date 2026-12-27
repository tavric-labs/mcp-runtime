package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const (
	podPath = "/api/v1/namespaces/mcp-servers-org/pods/srv-abc-1"
	rsPath  = "/apis/apps/v1/namespaces/mcp-servers-org/replicasets/srv-abc"
	depPath = "/apis/apps/v1/namespaces/mcp-servers-org/deployments/srv"
	srvPath = "/apis/mcpruntime.org/v1alpha1/namespaces/mcp-servers-org/mcpservers/srv"
)

func meta(fc *fakeCluster, path string) map[string]any {
	return fc.objects[path]["metadata"].(map[string]any)
}

// authenticatorWithReview returns an authenticator whose TokenReview POSTs are
// answered by review (when non-nil) and whose other requests reach fc.
func authenticatorWithReview(t *testing.T, fc *fakeCluster, review http.HandlerFunc) *serviceAccountAuthenticator {
	t.Helper()
	front := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && review != nil {
			review(w, r)
			return
		}
		fc.serve(w, r)
	}))
	t.Cleanup(front.Close)
	a := fc.authenticator()
	a.apiURL = front.URL + "/apis/authentication.k8s.io/v1/tokenreviews"
	a.apiBase = front.URL
	a.client = front.Client()
	return a
}

func TestAuthenticateFailsClosedAndNeverCachesDenials(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		mutate func(fc *fakeCluster)
		review http.HandlerFunc
		reader func() (string, error)
	}{
		{name: "tokenreview HTTP 500", review: func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "boom", http.StatusInternalServerError) }},
		{name: "tokenreview malformed JSON", review: func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("{not json")) }},
		{name: "tokenreview status.error set", review: func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"status":{"authenticated":true,"audiences":["mcp-ingest"],"error":"expired","user":{"username":"system:serviceaccount:mcp-servers-org:mcp-workload","extra":{"authentication.kubernetes.io/pod-name":["srv-abc-1"],"authentication.kubernetes.io/pod-uid":["pod-uid"]}}}}`))
		}},
		{name: "own service account token unreadable", reader: func() (string, error) { return "", fmt.Errorf("no token file") }},
		{name: "Pod runs a different ServiceAccount", mutate: func(fc *fakeCluster) {
			fc.objects[podPath]["spec"] = map[string]any{"serviceAccountName": "default"}
		}},
		{name: "MCPServer name differs from owner reference", mutate: func(fc *fakeCluster) {
			// The Deployment name matches the served object's name, so only the
			// owner-reference name comparison can reject this.
			meta(fc, depPath)["ownerReferences"] = owner("MCPServer", "mcpruntime.org/v1alpha1", "other", "srv-uid")
			fc.objects[srvPath[:len(srvPath)-len("srv")]+"other"] = obj("srv", "srv-uid", nil)
		}},
		{name: "Pod owner reference is not a controller", mutate: func(fc *fakeCluster) {
			meta(fc, podPath)["ownerReferences"].([]any)[0].(map[string]any)["controller"] = false
		}},
		{name: "ReplicaSet owner reference has wrong apiVersion", mutate: func(fc *fakeCluster) {
			meta(fc, rsPath)["ownerReferences"].([]any)[0].(map[string]any)["apiVersion"] = "apps/v1beta1"
		}},
		{name: "Deployment owner reference has wrong MCPServer apiVersion", mutate: func(fc *fakeCluster) {
			meta(fc, depPath)["ownerReferences"].([]any)[0].(map[string]any)["apiVersion"] = "mcpruntime.org/v2"
		}},
		{name: "ReplicaSet gone", mutate: func(fc *fakeCluster) { delete(fc.objects, rsPath) }},
		{name: "Deployment gone", mutate: func(fc *fakeCluster) { delete(fc.objects, depPath) }},
		{name: "MCPServer gone", mutate: func(fc *fakeCluster) { delete(fc.objects, srvPath) }},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			fc := newFakeCluster(t)
			if tc.mutate != nil {
				tc.mutate(fc)
			}
			reviews := 0
			var review http.HandlerFunc
			if tc.review != nil {
				review = func(w http.ResponseWriter, r *http.Request) { reviews++; tc.review(w, r) }
			}
			a := authenticatorWithReview(t, fc, review)
			if tc.reader != nil {
				a.readToken = tc.reader
			}
			for i := 1; i <= 2; i++ {
				if id, ok := a.Authenticate(context.Background(), "tok"); ok {
					t.Fatalf("attempt %d: token authenticated as %+v, want denied", i, id)
				}
			}
			// A denial must not be cached: the second attempt re-reviews.
			if tc.review != nil && reviews != 2 {
				t.Fatalf("tokenreview calls = %d, want 2 (denials are not cached)", reviews)
			}
			if tc.review == nil && tc.reader == nil && fc.reviewCalls.Load() != 2 {
				t.Fatalf("tokenreview calls = %d, want 2 (denials are not cached)", fc.reviewCalls.Load())
			}
		})
	}
}

func TestAuthenticateRejectsNilAuthenticatorAndEmptyToken(t *testing.T) {
	t.Parallel()
	var nilAuth *serviceAccountAuthenticator
	if _, ok := nilAuth.Authenticate(context.Background(), "tok"); ok {
		t.Fatal("nil authenticator must deny")
	}
	fc := newFakeCluster(t)
	if _, ok := fc.authenticator().Authenticate(context.Background(), ""); ok {
		t.Fatal("empty token must deny")
	}
	if n := fc.reviewCalls.Load(); n != 0 {
		t.Fatalf("empty token reached tokenreview %d times, want 0", n)
	}
}

func TestAuthenticateAcceptsCanaryDeployment(t *testing.T) {
	t.Parallel()
	fc := newFakeCluster(t)
	canary := "/apis/apps/v1/namespaces/mcp-servers-org/deployments/srv-canary"
	fc.objects[canary] = obj("srv-canary", "dep-uid", owner("MCPServer", "mcpruntime.org/v1alpha1", "srv", "srv-uid"))
	meta(fc, rsPath)["ownerReferences"] = owner("Deployment", "apps/v1", "srv-canary", "dep-uid")
	id, ok := fc.authenticator().Authenticate(context.Background(), "tok")
	want := workloadIdentity{Namespace: "mcp-servers-org", Server: "srv", UID: "srv-uid"}
	if !ok || id != want {
		t.Fatalf("Authenticate = %+v, %v; want %+v, true", id, ok, want)
	}
}

type tickingClock struct{ now time.Time }

func (c *tickingClock) Now() time.Time { return c.now }

func TestAuthenticateCacheLifetime(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	start := time.Unix(1_700_000_000, 0)

	t.Run("reused within TTL then re-reviewed after expiry", func(t *testing.T) {
		t.Parallel()
		fc, clock := newFakeCluster(t), &tickingClock{now: start}
		a := fc.authenticator()
		a.now = clock.Now
		first, ok := a.Authenticate(ctx, "tok")
		if !ok {
			t.Fatal("first call must authenticate")
		}
		clock.now = start.Add(tokenReviewCacheTTL - time.Second)
		if id, ok := a.Authenticate(ctx, "tok"); !ok || id != first {
			t.Fatalf("within TTL: %+v, %v; want %+v, true", id, ok, first)
		}
		if n := fc.reviewCalls.Load(); n != 1 {
			t.Fatalf("tokenreview calls within TTL = %d, want 1", n)
		}
		clock.now = start.Add(tokenReviewCacheTTL + time.Second)
		if id, ok := a.Authenticate(ctx, "tok"); !ok || id != first {
			t.Fatalf("after TTL: %+v, %v; want %+v, true", id, ok, first)
		}
		if n := fc.reviewCalls.Load(); n != 2 {
			t.Fatalf("tokenreview calls after TTL = %d, want 2", n)
		}
	})

	t.Run("revoked token is denied once the cache entry expires", func(t *testing.T) {
		t.Parallel()
		fc, clock := newFakeCluster(t), &tickingClock{now: start}
		a := fc.authenticator()
		a.now = clock.Now
		if _, ok := a.Authenticate(ctx, "tok"); !ok {
			t.Fatal("first call must authenticate")
		}
		fc.authenticated = false
		clock.now = start.Add(tokenReviewCacheTTL - time.Second)
		if _, ok := a.Authenticate(ctx, "tok"); !ok {
			t.Fatal("token stays accepted inside the documented TTL window")
		}
		clock.now = start.Add(tokenReviewCacheTTL + time.Second)
		if _, ok := a.Authenticate(ctx, "tok"); ok {
			t.Fatal("revoked token must be denied after TTL")
		}
	})

	t.Run("distinct tokens are separate cache keys", func(t *testing.T) {
		t.Parallel()
		fc := newFakeCluster(t)
		a := fc.authenticator()
		for _, tok := range []string{"a", "b", "a", "b"} {
			if _, ok := a.Authenticate(ctx, tok); !ok {
				t.Fatalf("token %q must authenticate", tok)
			}
		}
		if n := fc.reviewCalls.Load(); n != 2 {
			t.Fatalf("tokenreview calls = %d, want 2 (one per distinct token)", n)
		}
	})

	t.Run("cache is bounded and keeps authenticating past the limit", func(t *testing.T) {
		t.Parallel()
		fc, clock := newFakeCluster(t), &tickingClock{now: start}
		a := fc.authenticator()
		a.now = clock.Now
		if _, ok := a.Authenticate(ctx, "first"); !ok {
			t.Fatal("first token must authenticate")
		}
		// Fill the cache to its limit with live entries. Doing this through
		// real reviews costs ~4k TLS round trips (13s under -race), so the
		// filler entries are seeded directly.
		for i := 0; len(a.cache) < tokenReviewMaxCache; i++ {
			a.cache[fmt.Sprintf("filler-%d", i)] = cachedIdentity{expires: start.Add(tokenReviewCacheTTL)}
		}
		if _, ok := a.Authenticate(ctx, "second"); !ok {
			t.Fatal("token past the limit must still authenticate")
		}
		if n := fc.reviewCalls.Load(); n != 2 {
			t.Fatalf("tokenreview calls = %d, want 2", n)
		}
		if _, ok := a.Authenticate(ctx, "second"); !ok {
			t.Fatal("newest token must authenticate")
		}
		if n := fc.reviewCalls.Load(); n != 2 {
			t.Fatalf("newest token was not cached: calls = %d, want 2", n)
		}
		// The full cache was dropped to stay bounded, so the oldest token needs
		// a fresh review (and still authenticates).
		if _, ok := a.Authenticate(ctx, "first"); !ok {
			t.Fatal("evicted token must authenticate via a fresh review")
		}
		if n := fc.reviewCalls.Load(); n != 3 {
			t.Fatalf("evicted token calls = %d, want 3", n)
		}
	})
}
