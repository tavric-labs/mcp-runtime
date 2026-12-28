package main

import (
	"bytes"
	"log"
	"strings"
	"testing"
)

// The kubelet's TCP probes open the mTLS port and close it without sending a
// byte. net/http reports each one as a handshake error, about 18 lines a minute
// per sidecar, which fills `server logs` and hides real failures.
func TestServerErrorLogDropsProbeHandshakeEOF(t *testing.T) {
	var out bytes.Buffer
	logger := newServerErrorLog(&out)

	logger.Printf("http: TLS handshake error from 10.42.0.1:36214: EOF")
	if out.Len() != 0 {
		t.Fatalf("probe handshake EOF was logged: %q", out.String())
	}
}

func TestServerErrorLogKeepsOtherErrors(t *testing.T) {
	for _, line := range []string{
		"http: TLS handshake error from 10.42.0.9:40122: remote error: tls: bad certificate",
		"http: TLS handshake error from 10.42.0.9:40122: tls: client didn't provide a certificate",
		"http: TLS handshake error from 10.42.0.9:40122: unexpected EOF",
		"http: panic serving 10.42.0.9:40122: boom",
		"http: Accept error: EOF",
	} {
		var out bytes.Buffer
		newServerErrorLog(&out).Printf("%s", line)
		if !strings.Contains(out.String(), line) {
			t.Errorf("line was dropped or altered: want %q in %q", line, out.String())
		}
	}
}

func TestServerErrorLogMatchesStandardLoggerFormat(t *testing.T) {
	var want, got bytes.Buffer
	log.New(&want, "", log.LstdFlags).Printf("http: panic serving x: boom")
	newServerErrorLog(&got).Printf("http: panic serving x: boom")
	// Same shape as the process-wide logger these lines used before: a
	// timestamp, then the message.
	if len(strings.Fields(want.String())) != len(strings.Fields(got.String())) {
		t.Fatalf("format changed: standard %q, server log %q", want.String(), got.String())
	}
}
