package platformstore

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"mcp-runtime/pkg/registryauth"
)

func TestAuthenticateRegistryPullCredentialFailsClosed(t *testing.T) {
	const password = "mcpp_fixture-secret"
	scopeJSON := func(namespace string) string {
		data, err := json.Marshal(registryauth.PullScope{Namespace: namespace})
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	columns := []string{"namespace", "scope"}
	tests := []struct {
		name     string
		username string
		password string
		rows     *sqlmock.Rows // nil: no query is expected
		queryErr error
		wantOK   bool
		wantErr  bool
	}{
		{name: "password without pull prefix is denied without a lookup", username: "mcp-pull-team", password: "mcpr_other"},
		{name: "unknown or revoked or expired credential", username: "mcp-pull-team", password: password, rows: sqlmock.NewRows(columns)},
		{name: "username for another namespace", username: "mcp-pull-other", password: password, rows: sqlmock.NewRows(columns).AddRow("team", scopeJSON("team"))},
		{name: "malformed stored scope", username: "mcp-pull-team", password: password, rows: sqlmock.NewRows(columns).AddRow("team", "{not-json"), wantErr: true},
		{name: "stored scope namespace differs from row namespace", username: "mcp-pull-team", password: password, rows: sqlmock.NewRows(columns).AddRow("team", scopeJSON("other")), wantErr: true},
		{name: "database failure", username: "mcp-pull-team", password: password, queryErr: errors.New("database offline"), wantErr: true},
		{name: "matching credential", username: "mcp-pull-team", password: password, rows: sqlmock.NewRows(columns).AddRow("team", scopeJSON("team")), wantOK: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = db.Close() })
			if tc.rows != nil || tc.queryErr != nil {
				query := mock.ExpectQuery("SELECT namespace,scope FROM registry_pull_credentials")
				if tc.queryErr != nil {
					query.WillReturnError(tc.queryErr)
				} else {
					query.WillReturnRows(tc.rows)
				}
			}
			scope, ok, err := (&Store{db: db}).AuthenticateRegistryPullCredential(t.Context(), tc.username, tc.password)
			if ok != tc.wantOK || (err != nil) != tc.wantErr {
				t.Fatalf("ok=%v err=%v, want ok=%v err=%v", ok, err, tc.wantOK, tc.wantErr)
			}
			if !tc.wantOK && !tc.wantErr && scope.Namespace != "" {
				t.Fatalf("denied credential returned scope %+v", scope)
			}
			if tc.wantOK && scope.Namespace != "team" {
				t.Fatalf("scope=%+v", scope)
			}
			if err := mock.ExpectationsWereMet(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestAuthenticateRegistryPullCredentialRequiresStore(t *testing.T) {
	var s *Store
	if _, ok, err := s.AuthenticateRegistryPullCredential(t.Context(), "mcp-pull-team", "mcpp_x"); ok || err == nil {
		t.Fatalf("nil store: ok=%v err=%v", ok, err)
	}
	if _, ok, err := NewForTest(nil, nil).AuthenticateRegistryPullCredential(t.Context(), "mcp-pull-team", "mcpp_x"); ok || err == nil {
		t.Fatalf("store without database: ok=%v err=%v", ok, err)
	}
}

func TestAuthenticateRegistryCredentialRejectsBlankCredentialsWithoutLookup(t *testing.T) {
	for _, tc := range []struct{ name, username, password string }{
		{"blank username", "  ", "mcpr_secret"},
		{"blank password", "user", "\t"},
		{"both blank", "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, ok, err := storeWithoutExpectations(t).AuthenticateRegistryCredential(t.Context(), tc.username, tc.password)
			if ok || err != nil {
				t.Fatalf("ok=%v err=%v, want denied without error", ok, err)
			}
		})
	}
}

func TestRegistryCredentialUsernameMatchesIsExactAndCaseFoldsEmail(t *testing.T) {
	p := Principal{Subject: "user-id", Email: "Admin@Example.com", AllowedNamespaces: []string{"mcp-team-core"}}
	for _, tc := range []struct {
		name, username string
		want           bool
	}{
		{"email in other case", "ADMIN@example.COM", true},
		{"padded subject", "  user-id  ", true},
		{"namespace prefix only", "mcp-team", false},
		{"subject in other case", "USER-ID", false},
		{"whitespace only", "   ", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := registryCredentialUsernameMatches(p, tc.username); got != tc.want {
				t.Fatalf("match(%q)=%v want %v", tc.username, got, tc.want)
			}
		})
	}
}
