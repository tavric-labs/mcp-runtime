package access

import (
	"testing"
	"time"
)

func TestGrantStateAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	past, future := now.Add(-time.Hour), now.Add(90*time.Minute)
	cases := []struct {
		name               string
		disabled           bool
		expiresAt          time.Time
		wantState, wantExp string
	}{
		{"active without expiry", false, time.Time{}, "active", "never"},
		{"active with expiry", false, future, "active", "2026-12-27T13:30:00Z"},
		{"expired", false, past, "expired", "2026-12-27T11:00:00Z"},
		{"expires exactly now", false, now, "expired", "2026-12-27T12:00:00Z"},
		{"disabled wins over expired", true, past, "disabled", "2026-12-27T11:00:00Z"},
	}
	for _, c := range cases {
		state, exp := grantStateAt(c.disabled, c.expiresAt, now)
		if state != c.wantState || exp != c.wantExp {
			t.Errorf("%s: got %s/%s, want %s/%s", c.name, state, exp, c.wantState, c.wantExp)
		}
	}
}
