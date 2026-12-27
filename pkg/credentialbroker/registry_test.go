package credentialbroker

import (
	"context"
	"errors"
	"strings"
	"testing"
)

type stubReader struct{}

func (stubReader) Read(context.Context, Source) (Value, error) { return Value{Bytes: []byte("v")}, nil }

var cloudKinds = []string{"gcp", "aws", "azure", "vault"}

func TestOnlyKubernetesSourcesAreAccepted(t *testing.T) {
	source := Source{Provider: "kubernetes", Resource: "upstream-token", Key: "token", Namespace: "team-one", Name: "upstream", TeamID: testTeam}
	if err := source.Validate(); err != nil {
		t.Fatalf("kubernetes source must stay supported: %v", err)
	}
	refs := map[string]string{
		"gcp":   "projects/project-1/secrets/upstream",
		"aws":   "arn:aws:secretsmanager:us-east-1:123456789012:secret:upstream-Abc123",
		"azure": "https://fixture.vault.azure.net/secrets/upstream",
		"vault": "secret/team/upstream",
	}
	for _, kind := range cloudKinds {
		s := Source{Provider: kind, Resource: refs[kind], Namespace: "team-one", Name: "upstream", TeamID: testTeam}
		if kind == "vault" {
			s.Key = "token"
		}
		if err := s.Validate(); !errors.Is(err, ErrProviderNotSupported) {
			t.Errorf("%s source: want ErrProviderNotSupported, got %v", kind, err)
		}
	}
}

func TestRegistryAcceptsOnlyKubernetesReaders(t *testing.T) {
	r := Registry{}
	if err := r.Register("kubernetes", stubReader{}); err != nil {
		t.Fatal(err)
	}
	if r.Reader("kubernetes") == nil {
		t.Fatal("kubernetes reader missing")
	}
	for _, kind := range append(cloudKinds, "missing") {
		if err := r.Register(kind, stubReader{}); err == nil {
			t.Errorf("%s reader was registered", kind)
		}
		t.Run("map literal bypassing Register never yields "+kind, func(t *testing.T) {
			if (Registry{kind: stubReader{}}).Reader(kind) != nil {
				t.Errorf("%s reader resolved", kind)
			}
		})
	}
}

func TestRegistryRegister(t *testing.T) {
	tests := []struct {
		name       string
		kind       string
		reader     Provider
		wantErr    string
		wantIs     error
		wantReader bool
	}{
		{name: "supported kind with reader is registered", kind: "kubernetes", reader: stubReader{}, wantReader: true},
		{name: "nil reader is rejected", kind: "kubernetes", reader: nil, wantErr: "reader is required"},
		{name: "nil reader is rejected before the kind check", kind: "gcp", reader: nil, wantErr: "reader is required"},
		{name: "known unsupported kind is rejected", kind: "vault", reader: stubReader{}, wantIs: ErrProviderNotSupported, wantErr: `register "vault"`},
		{name: "unknown kind is rejected", kind: "mystery", reader: stubReader{}, wantIs: ErrProviderNotSupported, wantErr: `register "mystery"`},
		{name: "empty kind is rejected", kind: "", reader: stubReader{}, wantIs: ErrProviderNotSupported},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			r := Registry{}
			err := r.Register(tc.kind, tc.reader)
			if tc.wantErr == "" && tc.wantIs == nil {
				if err != nil {
					t.Fatalf("Register() = %v, want nil", err)
				}
			} else {
				if err == nil {
					t.Fatalf("Register() = nil, want error")
				}
				if tc.wantIs != nil && !errors.Is(err, tc.wantIs) {
					t.Fatalf("Register() = %v, want errors.Is %v", err, tc.wantIs)
				}
				if tc.wantErr != "" && !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("Register() = %v, want error containing %q", err, tc.wantErr)
				}
			}
			if got := r.Reader(tc.kind) != nil; got != tc.wantReader {
				t.Fatalf("Reader(%q) present = %v, want %v", tc.kind, got, tc.wantReader)
			}
			if !tc.wantReader && len(r) != 0 {
				t.Fatalf("failed Register mutated the registry: %v", r)
			}
		})
	}
}

func TestRegistryReaderIgnoresUnsupportedKinds(t *testing.T) {
	tests := []struct {
		name string
		kind string
		want bool
	}{
		{"supported kind resolves", "kubernetes", true},
		{"pre-populated unsupported kind returns nil", "aws", false},
		{"pre-populated unknown kind returns nil", "mystery", false},
		{"unregistered unsupported kind returns nil", "other", false},
	}
	r := Registry{"kubernetes": stubReader{}, "aws": stubReader{}, "mystery": stubReader{}}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := r.Reader(tc.kind) != nil; got != tc.want {
				t.Fatalf("Reader(%q) present = %v, want %v", tc.kind, got, tc.want)
			}
		})
	}
}
