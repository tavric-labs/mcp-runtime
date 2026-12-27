package adapter

import (
	"testing"
)

func TestParseEnvInt64(t *testing.T) {
	const name = "B1_ADAPTER_TEST_INT"
	for _, tc := range []struct {
		name string
		set  bool
		raw  string
		want int64
	}{
		{"unset uses default", false, "", 7},
		{"blank uses default", true, "   ", 7},
		{"valid value", true, " 42 ", 42},
		{"zero is allowed", true, "0", 0},
		{"negative falls back", true, "-5", 7},
		{"non-numeric falls back", true, "ten", 7},
		{"fraction falls back", true, "1.5", 7},
		{"overflow falls back", true, "9223372036854775808", 7},
		{"max int64 accepted", true, "9223372036854775807", 9223372036854775807},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.set {
				t.Setenv(name, tc.raw)
			}
			if got := parseEnvInt64(name, 7); got != tc.want {
				t.Fatalf("got %d want %d", got, tc.want)
			}
		})
	}
}

func TestParseEnvBoolInvertsToDisableSemantics(t *testing.T) {
	const name = "B1_ADAPTER_TEST_BOOL"
	for _, tc := range []struct {
		raw  string
		want bool
	}{
		{"true", false}, {" YES ", false}, {"on", false}, {"1", false},
		{"false", true}, {"No", true}, {"off", true}, {"0", true},
		{"", true}, {"garbage", true},
	} {
		t.Run(tc.raw, func(t *testing.T) {
			t.Setenv(name, tc.raw)
			if got := parseEnvBool(name, true); got != tc.want {
				t.Fatalf("%q: got %v want %v", tc.raw, got, tc.want)
			}
		})
	}
	t.Run("garbage and empty keep the supplied default", func(t *testing.T) {
		t.Setenv(name, "garbage")
		if got := parseEnvBool(name, false); got != false {
			t.Fatal("default not preserved")
		}
	})
}
