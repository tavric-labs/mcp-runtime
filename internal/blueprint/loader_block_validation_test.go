package blueprint

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadFromFileCredentialGateway(t *testing.T) {
	write := func(t *testing.T, auth string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "servers.yaml")
		doc := "version: v1\nservers:\n  - name: gitlab\n    image: example.com/gitlab\n    port: 8088\n    route: /gitlab/mcp\n    auth:\n" + auth
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	const header = "      mode: header\n      headers: [X-GitLab-Username, X-GitLab-PAT-Token]\n"
	file, err := LoadFromFile(write(t, header+"      credentialGateway:\n        validationPath: /auth/check\n        secretHeaders: [X-GitLab-PAT-Token]\n"))
	if err != nil {
		t.Fatalf("a valid credentialGateway block was rejected: %v", err)
	}
	gateway := file.Servers[0].Auth.CredentialGateway
	if gateway == nil || gateway.ValidationPath != "/auth/check" || len(gateway.SecretHeaders) != 1 {
		t.Fatalf("credentialGateway not loaded: %+v", gateway)
	}
	for name, auth := range map[string]string{
		"query in path":      header + "      credentialGateway:\n        validationPath: /check?x=1\n",
		"unknown secret":     header + "      credentialGateway:\n        validationPath: /check\n        secretHeaders: [X-Other]\n",
		"oauth with gateway": "      issuerURL: https://issuer.example.com\n      audience: https://mcp.example.com/gitlab/mcp\n      credentialGateway:\n        validationPath: /check\n",
	} {
		if _, err := LoadFromFile(write(t, auth)); err == nil {
			t.Errorf("accepted: %s", name)
		}
	}
}

func TestLoadFromFileEgress(t *testing.T) {
	write := func(t *testing.T, egress string) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "servers.yaml")
		doc := "version: v1\nservers:\n  - name: youtube\n    image: example.com/youtube\n    port: 8088\n    route: /youtube/mcp\n    egress:\n" + egress
		if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	file, err := LoadFromFile(write(t, "      hosts: [www.googleapis.com, oauth2.googleapis.com]\n      ports: [443]\n"))
	if err != nil {
		t.Fatalf("a valid egress block was rejected: %v", err)
	}
	egress := file.Servers[0].Egress
	if egress == nil || len(egress.Hosts) != 2 || egress.Hosts[0] != "www.googleapis.com" || len(egress.Ports) != 1 || egress.Ports[0] != 443 {
		t.Fatalf("egress not loaded: %+v", egress)
	}
	for name, body := range map[string]string{
		"no hosts":   "      ports: [443]\n",
		"wildcard":   "      hosts: [\"*.googleapis.com\"]\n",
		"ip literal": "      hosts: [169.254.169.254]\n",
		"url":        "      hosts: [\"https://www.googleapis.com\"]\n",
		"bad port":   "      hosts: [www.googleapis.com]\n      ports: [0]\n",
	} {
		if _, err := LoadFromFile(write(t, body)); err == nil {
			t.Errorf("accepted: %s", name)
		}
	}
}
