package platformstore

import (
	"bytes"
	"encoding/base64"
	"regexp"
	"testing"
	"time"
)

func TestNewAgentIDUsesLowercaseULID(t *testing.T) {
	entropy := []byte{0, 1, 2, 3, 4, 5, 6, 7, 8, 9}
	id, err := NewAgentID(time.UnixMilli(1_700_000_000_000).UTC(), entropy)
	if err != nil {
		t.Fatal(err)
	}
	if ok, _ := regexp.MatchString(`^agt_[0-9a-hjkmnp-tv-z]{26}$`, id); !ok {
		t.Fatalf("ID %q does not have the canonical format", id)
	}
	if id[:4] != "agt_" {
		t.Fatalf("ID prefix = %q", id[:4])
	}
	if bytes.Equal([]byte(id), []byte("agt_")) {
		t.Fatal("ID suffix missing")
	}
}

func TestNormalizeAgentName(t *testing.T) {
	name, normalized, err := NormalizeAgentName("  Release   Planner ")
	if err != nil {
		t.Fatal(err)
	}
	if name != "Release Planner" || normalized != "release planner" {
		t.Fatalf("got name=%q normalized=%q", name, normalized)
	}
	_, folded, err := NormalizeAgentName("Straße")
	if err != nil || folded != "strasse" {
		t.Fatalf("case-fold = %q, err=%v", folded, err)
	}
	for _, invalid := range []string{"", "   ", string(bytes.Repeat([]byte{'a'}, 65))} {
		if _, _, err := NormalizeAgentName(invalid); err != ErrInvalidAgentName {
			t.Errorf("NormalizeAgentName(%q) error = %v", invalid, err)
		}
	}
}

func TestAgentCursorRoundTripAndValidation(t *testing.T) {
	wantTime := time.Date(2026, 9, 26, 12, 34, 56, 789123000, time.UTC)
	wantID := "agt_01arz3ndektsv4rrffq69g5fav"
	cursor := encodeAgentCursor(wantTime, wantID)
	gotTime, gotID, err := decodeAgentCursor(cursor)
	if err != nil {
		t.Fatal(err)
	}
	if !gotTime.Equal(wantTime) || gotID != wantID {
		t.Fatalf("decoded (%s, %q), want (%s, %q)", gotTime, gotID, wantTime, wantID)
	}
	if _, _, err := decodeAgentCursor("bad"); err == nil {
		t.Fatal("malformed cursor unexpectedly accepted")
	}
}

func TestAgentCursorRejectsMalformedValues(t *testing.T) {
	encode := func(raw string) string { return base64.RawURLEncoding.EncodeToString([]byte(raw)) }
	for _, tc := range []struct{ name, cursor string }{
		{"not base64", "%%%"},
		{"no separator", encode("2026-09-26T12:34:56Z")},
		{"empty agent ID", encode("2026-09-26T12:34:56Z|")},
		{"unparseable time", encode("yesterday|agt_x")},
		{"empty", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, _, err := decodeAgentCursor(tc.cursor); err == nil {
				t.Fatalf("cursor %q accepted", tc.cursor)
			}
		})
	}
}

func TestAgentPageSizeIsClampedToSupportedRange(t *testing.T) {
	for _, tc := range []struct {
		name        string
		limit, want int
	}{
		{"negative uses default", -5, 50},
		{"zero uses default", 0, 50},
		{"smallest page", 1, 1},
		{"in range", 120, 120},
		{"largest page", 200, 200},
		{"over maximum", 201, 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := clampAgentPageSize(tc.limit); got != tc.want {
				t.Fatalf("clampAgentPageSize(%d)=%d want %d", tc.limit, got, tc.want)
			}
		})
	}
}
