package main

import (
	"bytes"
	"io"
	"log"
)

var (
	handshakeErrorPrefix = []byte("http: TLS handshake error from ")
	handshakeEOFSuffix   = []byte(": EOF\n")
)

// probeHandshakeFilter drops the line net/http writes when a peer opens the
// TLS port and closes it without sending anything. That is what the kubelet's
// TCP readiness and liveness probes do, every few seconds. A handshake that
// fails for any other reason, including one cut off part-way ("unexpected
// EOF"), is still written.
type probeHandshakeFilter struct{ out io.Writer }

func (f probeHandshakeFilter) Write(line []byte) (int, error) {
	if i := bytes.Index(line, handshakeErrorPrefix); i >= 0 && bytes.HasSuffix(line, handshakeEOFSuffix) {
		peer := line[i+len(handshakeErrorPrefix) : len(line)-len(handshakeEOFSuffix)]
		// The peer is host:port; a longer remainder is another error that
		// happens to end in EOF.
		if !bytes.Contains(peer, []byte(": ")) {
			return len(line), nil
		}
	}
	return f.out.Write(line)
}

// newServerErrorLog is the http.Server error log: the format of the standard
// logger, without the probe handshake lines.
func newServerErrorLog(out io.Writer) *log.Logger {
	return log.New(probeHandshakeFilter{out: out}, "", log.LstdFlags)
}
