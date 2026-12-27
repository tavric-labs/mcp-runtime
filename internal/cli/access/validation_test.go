package access

import "testing"

func TestValidateAccessResourceInput(t *testing.T) {
	name, namespace, err := validateAccessResourceInput("grant-one", "mcp-servers-org")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if name != "grant-one" || namespace != "mcp-servers-org" {
		t.Fatalf("unexpected values: name=%q namespace=%q", name, namespace)
	}
}

func TestValidateAccessResourceInputErrors(t *testing.T) {
	t.Run("rejects invalid name", func(t *testing.T) {
		_, _, err := validateAccessResourceInput("GrantOne", "mcp-servers-org")
		if err == nil {
			t.Fatal("expected invalid resource name error")
		}
	})

	t.Run("rejects empty namespace", func(t *testing.T) {
		_, _, err := validateAccessResourceInput("grant-one", "   ")
		if err == nil {
			t.Fatal("expected empty namespace error")
		}
	})
}

func TestValidateAccessResourceInputRejectsUnsafeNamesAndNamespaces(t *testing.T) {
	cases := map[string][2]string{
		"empty name":            {"", "mcp-servers-org"},
		"whitespace name":       {"  ", "mcp-servers-org"},
		"path traversal":        {"../grant", "mcp-servers-org"},
		"slash":                 {"a/b", "mcp-servers-org"},
		"underscore":            {"grant_one", "mcp-servers-org"},
		"leading hyphen":        {"-grant", "mcp-servers-org"},
		"trailing newline name": {"grant\n", "mcp-servers-org"},
		"newline namespace":     {"grant-one", "ns\nother"},
		"tab namespace":         {"grant-one", "ns\tother"},
		"empty namespace":       {"grant-one", ""},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			if n, ns, err := validateAccessResourceInput(in[0], in[1]); err == nil {
				t.Fatalf("accepted name=%q namespace=%q", n, ns)
			}
		})
	}
}

func TestValidateAccessResourceInputTrimsNamespace(t *testing.T) {
	_, ns, err := validateAccessResourceInput("grant-one", "  mcp-servers-org  ")
	if err != nil || ns != "mcp-servers-org" {
		t.Fatalf("namespace = %q, err = %v", ns, err)
	}
}
