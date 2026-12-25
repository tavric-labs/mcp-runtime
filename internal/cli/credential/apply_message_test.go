package credential

import (
	"strings"
	"testing"
)

func TestApplyDecodeErrorPointsToHelp(t *testing.T) {
	for kind, want := range map[string]string{"sources": "invalid source metadata", "bindings": "invalid binding metadata"} {
		cmd := applyCommand(kind)
		cmd.SetArgs([]string{"--file", "-"})
		cmd.SetIn(strings.NewReader(`{"value":"x"}`))
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		err := cmd.Execute()
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "apply --help") {
			t.Errorf("%s: got %v", kind, err)
		}
	}
}
