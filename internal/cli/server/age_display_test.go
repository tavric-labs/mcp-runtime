package server

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"mcp-runtime/internal/cli/platformapi"
)

func TestHumanAge(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	cases := map[string]string{
		"2026-12-27T11:59:30Z": "30s",
		"2026-12-27T11:15:00Z": "45m",
		"2026-12-27T07:00:00Z": "5h",
		"2026-12-24T12:00:00Z": "3d",
		"2026-11-11T15:28:50Z": "45d",
		"2027-01-01T00:00:00Z": "0s", // clock skew never prints a negative age
		"1m":                   "1m", // already relative: pass through
		"":                     "",
		"not-a-time":           "not-a-time",
	}
	for in, want := range cases {
		if got := humanAgeAt(in, now); got != want {
			t.Errorf("humanAgeAt(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPrintNamedAPIServerStatusIsAlignedAndHasNoTabs(t *testing.T) {
	item := platformapi.ServerListItem{Name: "cully", Namespace: "mcp-servers-org", Ready: "1/1", Status: "Ready", CreatedAt: "2026-11-11T15:28:50Z"}
	item.RuntimeStatus.ConnectionState = "ready"
	item.RuntimeStatus.LastSessionState = "observed"
	var buf bytes.Buffer
	if err := printNamedAPIServerStatus(&buf, item); err != nil {
		t.Fatal(err)
	}
	out := buf.String()
	if strings.Contains(out, "2026-11-11T") {
		t.Errorf("age column should be relative, got:\n%s", out)
	}
	for _, want := range []string{"Connection: ready", "Last session: observed"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	for _, l := range lines[1:] {
		if strings.Contains(l, "\t") {
			t.Errorf("raw tab in detail line %q", l)
		}
	}
}

func TestFormatMetricWithUnitOmitsUnitWhenUnavailable(t *testing.T) {
	v := 1.25
	if got := formatMetricWithUnit(&v, "seconds"); got != "1.25 seconds" {
		t.Errorf("got %q, want 1.25 seconds", got)
	}
	if got := formatMetricWithUnit(nil, "seconds"); got != "unavailable" {
		t.Errorf("got %q, want bare unavailable with no unit", got)
	}
}
