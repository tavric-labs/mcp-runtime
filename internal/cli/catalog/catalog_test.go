package catalog

import (
	"io"
	"os"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/platformapi"
)

func capture(t *testing.T, stream **os.File, fn func()) string {
	t.Helper()
	orig := *stream
	f, err := os.CreateTemp(t.TempDir(), "stream")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	*stream = f
	defer func() { *stream = orig }()
	fn()
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestPrintToolRowsEmptyHint(t *testing.T) {
	for _, tc := range []struct {
		output   string
		filtered bool
		want     string
	}{
		{"table", false, "No tools found. Check published servers with: mcp-runtime server list"},
		{"table", true, "No tools match these filters. Remove the filters to see all."},
		{"json", false, ""},
	} {
		var stdout string
		stderr := capture(t, &os.Stderr, func() {
			stdout = capture(t, &os.Stdout, func() {
				if err := printToolRows([]platformapi.RuntimeToolRow{}, tc.output, tc.filtered); err != nil {
					t.Fatal(err)
				}
			})
		})
		if strings.Contains(stdout, "No tools") || (tc.want == "") != (stderr == "") || !strings.Contains(stderr, tc.want) {
			t.Fatalf("%+v: stdout=%q stderr=%q", tc, stdout, stderr)
		}
	}
}
