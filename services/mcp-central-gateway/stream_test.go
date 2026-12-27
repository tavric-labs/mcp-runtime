package main

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestSSEEventsArriveBeforeTheTargetFinishes(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			next, done := make(chan struct{}), make(chan struct{})
			target := newTarget(t, func(w http.ResponseWriter, r *http.Request) {
				defer close(done)
				w.Header().Set("content-type", "text/event-stream")
				w.Header().Set("Mcp-Session-Id", "s-1")
				flusher := w.(http.Flusher)
				_, _ = w.Write([]byte("id: 1\ndata: first\n\n"))
				flusher.Flush()
				select {
				case <-next:
				case <-r.Context().Done():
					return
				}
				_, _ = w.Write([]byte("id: 2\ndata: second\n\n"))
				flusher.Flush()
			})
			h := newHarness(t)
			h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))

			var body *strings.Reader
			req, _ := http.NewRequest(method, h.url+"/invoices/mcp", nil)
			if method == http.MethodPost {
				body = strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call"}`)
				req, _ = http.NewRequest(method, h.url+"/invoices/mcp", body)
			}
			req.Header.Set("Accept", "application/json, text/event-stream")
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.Header.Get("Content-Type") != "text/event-stream" || resp.Header.Get("Mcp-Session-Id") != "s-1" {
				t.Fatalf("stream headers = %v", resp.Header)
			}
			reader := bufio.NewReader(resp.Body)
			readEvent := func() string {
				event := make(chan string, 1)
				go func() {
					var lines []string
					for {
						line, err := reader.ReadString('\n')
						if err != nil || line == "\n" {
							event <- strings.Join(lines, "|")
							return
						}
						lines = append(lines, strings.TrimSpace(line))
					}
				}()
				select {
				case got := <-event:
					return got
				case <-time.After(3 * time.Second):
					t.Fatal("no event arrived while the target was still streaming: the response is buffered")
					return ""
				}
			}
			if got := readEvent(); got != "id: 1|data: first" {
				t.Fatalf("first event = %q", got)
			}
			select {
			case <-done:
				t.Fatal("target finished before the first event was read")
			default:
			}
			close(next)
			if got := readEvent(); got != "id: 2|data: second" {
				t.Fatalf("second event = %q", got)
			}
		})
	}
}

func TestClientDisconnectCancelsTheUpstreamRequest(t *testing.T) {
	cancelled := make(chan struct{}, 16)
	target := newTarget(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		_, _ = w.Write([]byte("data: open\n\n"))
		w.(http.Flusher).Flush()
		<-r.Context().Done()
		cancelled <- struct{}{}
	})
	h := newHarness(t, func(cfg *config) { cfg.tenantMaxInFlight = 8 })
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))

	closeStream := h.openStream("/invoices/mcp")
	closeStream()
	select {
	case <-cancelled:
	case <-time.After(3 * time.Second):
		t.Fatal("the upstream request was not cancelled after the client left")
	}
	eventually(t, "the in-flight slot to be released", func() bool {
		return h.metricValue("mcp_central_gateway_in_flight_requests", map[string]string{"tenant": "finance"}) == 0
	})
	// A client that left is not a target failure.
	for i := 0; i < 5; i++ {
		h.openStream("/invoices/mcp")()
	}
	if breakerState(h, "invoices") != 0 {
		t.Fatalf("breaker state = %v after client disconnects, want closed", breakerState(h, "invoices"))
	}
}

func TestStreamOutlivesTheResponseHeaderTimeout(t *testing.T) {
	target := newTarget(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/event-stream")
		w.(http.Flusher).Flush()
		select {
		case <-time.After(250 * time.Millisecond):
		case <-r.Context().Done():
			return
		}
		_, _ = w.Write([]byte("data: late\n\n"))
	})
	h := newHarness(t, func(cfg *config) { cfg.responseHeaderTimeout = 50 * time.Millisecond })
	h.setRoutes(routeTo("invoices", "finance", "/invoices", target.URL))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, h.url+"/invoices/mcp", nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	line, err := bufio.NewReader(resp.Body).ReadString('\n')
	if err != nil || strings.TrimSpace(line) != "data: late" {
		t.Fatalf("stream was cut after the header timeout: %q, %v", line, err)
	}
}
