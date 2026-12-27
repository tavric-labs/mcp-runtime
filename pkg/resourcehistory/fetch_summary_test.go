package resourcehistory

import (
	"context"
	"encoding/pem"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/rest"
)

// fetchSummary dials a fixed kubelet port (10250), so the test serves TLS on
// 127.0.0.1:10250 and skips when that port is not available on the runner.
func TestResourceFetchSummaryKubeletResponses(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:10250")
	if err != nil {
		t.Skipf("127.0.0.1:10250 unavailable: %v", err)
	}
	var mu sync.Mutex
	var serve http.HandlerFunc
	upstream := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		h := serve
		mu.Unlock()
		h(w, r)
	}))
	upstream.Listener.Close()
	upstream.Listener = listener
	upstream.StartTLS()
	defer upstream.Close()
	target := Target{
		Address:    "127.0.0.1",
		ServerName: "127.0.0.1",
		CertificatePEM: string(pem.EncodeToMemory(&pem.Block{
			Type: "CERTIFICATE", Bytes: upstream.Certificate().Raw,
		})),
	}
	handler := &Handler{Config: &rest.Config{BearerToken: "kubelet-token"}}
	set := func(h http.HandlerFunc) {
		mu.Lock()
		serve = h
		mu.Unlock()
	}

	t.Run("valid summary is decoded and bearer token and path are sent", func(t *testing.T) {
		var gotAuth, gotPath string
		set(func(w http.ResponseWriter, r *http.Request) {
			gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
			fmt.Fprint(w, `{"node":{"nodeName":"n1"},"pods":[]}`)
		})
		data, err := handler.fetchSummary(context.Background(), target)
		if err != nil {
			t.Fatal(err)
		}
		if data.Node.NodeName != "n1" || gotAuth != "Bearer kubelet-token" || gotPath != "/stats/summary" {
			t.Fatalf("node=%q auth=%q path=%q", data.Node.NodeName, gotAuth, gotPath)
		}
	})
	t.Run("non-200 status is an error", func(t *testing.T) {
		set(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"node":{"nodeName":"n1"}}`)
		})
		_, err := handler.fetchSummary(context.Background(), target)
		if err == nil || err.Error() != "kubelet returned status 403" {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("malformed JSON is invalid", func(t *testing.T) {
		set(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `{"node":`) })
		_, err := handler.fetchSummary(context.Background(), target)
		if err == nil || err.Error() != "invalid kubelet summary" {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("body over 4MiB is invalid even when it is valid JSON", func(t *testing.T) {
		set(func(w http.ResponseWriter, r *http.Request) {
			// Valid JSON padded with whitespace to exactly 4MiB+1 bytes, so only
			// the size limit can reject it.
			body := `{"node":{"nodeName":"n1"}}`
			fmt.Fprint(w, body+strings.Repeat(" ", 4<<20+1-len(body)))
		})
		_, err := handler.fetchSummary(context.Background(), target)
		if err == nil || err.Error() != "invalid kubelet summary" {
			t.Fatalf("err=%v", err)
		}
	})
	t.Run("pod count above 5000 is rejected and 5000 is accepted", func(t *testing.T) {
		pods := func(n int) string {
			return `{"node":{"nodeName":"n1"},"pods":[` + strings.TrimSuffix(strings.Repeat(`{"podRef":{"name":"p","namespace":"ns","uid":"u"}},`, n), ",") + `]}`
		}
		set(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, pods(5001)) })
		data, err := handler.fetchSummary(context.Background(), target)
		if err == nil || err.Error() != "too many kubelet pods" || len(data.Pods) != 0 {
			t.Fatalf("err=%v pods=%d", err, len(data.Pods))
		}
		set(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, pods(5000)) })
		data, err = handler.fetchSummary(context.Background(), target)
		if err != nil || len(data.Pods) != 5000 {
			t.Fatalf("err=%v pods=%d", err, len(data.Pods))
		}
	})
}
