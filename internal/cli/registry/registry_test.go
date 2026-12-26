package registry

import (
	"strings"
	"testing"
)

func TestRegistryRejectsRemovedPushAlias(t *testing.T) {
	cmd := NewWithManager(nil)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	cmd.SetArgs([]string{"push"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), `unknown command "push"`) {
		t.Fatalf("Execute() error = %v, want unknown command error", err)
	}
}

func TestRegistryHelpMarksAdminAndExplainsProvision(t *testing.T) {
	cmd := NewWithManager(nil)
	if !strings.HasSuffix(cmd.Short, "(admin)") {
		t.Fatalf("registry Short = %q, want an (admin) marker", cmd.Short)
	}
	provision, _, err := cmd.Find([]string{"provision"})
	if err != nil {
		t.Fatal(err)
	}
	first := strings.SplitN(provision.Long, "\n", 2)[0]
	if !strings.HasSuffix(first, ".") || !strings.Contains(first, "external registry") {
		t.Fatalf("provision Long first line = %q, want a purpose sentence", first)
	}
}
