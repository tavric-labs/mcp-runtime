package access_test

import (
	"encoding/json"
	"testing"
	"time"

	"mcp-runtime/pkg/access"
)

func TestTimeUnmarshalJSON(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		wantErr bool
		want    time.Time
	}{
		{"null is zero", `null`, false, time.Time{}},
		{"rfc3339 with offset", `"2026-01-02T03:04:05+02:00"`, false, time.Date(2026, 1, 2, 1, 4, 5, 0, time.UTC)},
		{"number", `12`, true, time.Time{}},
		{"object", `{}`, true, time.Time{}},
		{"malformed", `"yesterday"`, true, time.Time{}},
		{"empty string", `""`, true, time.Time{}},
		{"date only", `"2026-01-02"`, true, time.Time{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := access.NewTime(time.Unix(1, 0)) // must be overwritten on null
			err := json.Unmarshal([]byte(tc.input), &got)
			if (err != nil) != tc.wantErr {
				t.Fatalf("err=%v wantErr=%v", err, tc.wantErr)
			}
			if !tc.wantErr && !got.Time.Equal(tc.want) {
				t.Fatalf("time=%v want %v", got.Time, tc.want)
			}
		})
	}
}

func TestTimeMarshalJSON(t *testing.T) {
	zero, err := json.Marshal(access.Time{})
	if err != nil || string(zero) != "null" {
		t.Fatalf("zero=%s err=%v", zero, err)
	}
	local := time.Date(2026, 1, 2, 3, 4, 5, 999, time.FixedZone("x", 7200))
	got, err := json.Marshal(access.NewTime(local))
	if err != nil || string(got) != `"2026-01-02T01:04:05Z"` {
		t.Fatalf("got=%s err=%v", got, err)
	}
	var back access.Time
	if err := json.Unmarshal(got, &back); err != nil || back.Unix() != local.Unix() {
		t.Fatalf("round trip %v err=%v", back, err)
	}
}

func TestTimeDeepCopy(t *testing.T) {
	var nilTime *access.Time
	if nilTime.DeepCopy() != nil {
		t.Fatal("nil DeepCopy must be nil")
	}
	orig := access.NewTime(time.Unix(100, 0))
	cp := orig.DeepCopy()
	if cp == &orig || !cp.Equal(orig.Time) {
		t.Fatalf("copy not independent or unequal")
	}
	cp.Time = time.Unix(200, 0)
	if orig.Unix() != 100 {
		t.Fatal("mutating copy changed original")
	}
}

func TestToJSON(t *testing.T) {
	got, err := access.ToJSON(map[string]string{"a": "b"})
	if err != nil || string(got) != "{\n  \"a\": \"b\"\n}" {
		t.Fatalf("got %q err=%v", got, err)
	}
	if _, err := access.ToJSON(make(chan int)); err == nil {
		t.Fatal("unmarshalable value must error")
	}
}
