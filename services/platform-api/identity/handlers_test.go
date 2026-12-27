package identity_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/lib/pq"

	"mcp-platform-api/identity"
	"mcp-platform-api/internal/apiauth"
	"mcp-platform-api/internal/platformstore"
)

// keyStore is a small state-holding UserAPIKeyStore. Keys are owned by a user
// and revoking a key that the user does not own reports sql.ErrNoRows, like the
// real store.
type keyStore struct {
	keys      map[string]map[string]platformstore.APIKeySummary // user -> key id -> key
	createErr error
	listErr   error
	revokeErr error
}

func newKeyStore() *keyStore {
	return &keyStore{keys: map[string]map[string]platformstore.APIKeySummary{}}
}

func (s *keyStore) AuthenticateUserAPIKey(context.Context, string) (apiauth.Principal, bool, error) {
	return apiauth.Principal{}, false, nil
}

func (s *keyStore) ListUserAPIKeys(_ context.Context, userID string) ([]platformstore.APIKeySummary, error) {
	if s.listErr != nil {
		return nil, s.listErr
	}
	var out []platformstore.APIKeySummary
	for _, k := range s.keys[userID] {
		out = append(out, k)
	}
	return out, nil
}

func (s *keyStore) CreateUserAPIKey(_ context.Context, userID, name string) (platformstore.APIKeySummary, string, error) {
	if s.createErr != nil {
		return platformstore.APIKeySummary{}, "", s.createErr
	}
	if s.keys[userID] == nil {
		s.keys[userID] = map[string]platformstore.APIKeySummary{}
	}
	k := platformstore.APIKeySummary{ID: "key-1", Name: name, Prefix: "pk_test"}
	s.keys[userID][k.ID] = k
	return k, "pk_test_cleartext", nil
}

func (s *keyStore) RevokeUserAPIKey(_ context.Context, userID, id string) (platformstore.APIKeySummary, error) {
	if s.revokeErr != nil {
		return platformstore.APIKeySummary{}, s.revokeErr
	}
	k, ok := s.keys[userID][id]
	if !ok {
		return platformstore.APIKeySummary{}, sql.ErrNoRows
	}
	k.Revoked = true
	s.keys[userID][id] = k
	return k, nil
}

type deps struct {
	principal *apiauth.Principal // returned by PrincipalFromContext and AuthenticateRequest
	authErr   error
	platform  *platformstore.Store
	keys      identity.UserAPIKeyStore
}

func (d deps) build() identity.Dependencies {
	return identity.Dependencies{
		Platform: d.platform,
		UserKeys: d.keys,
		PrincipalFromContext: func(context.Context) (apiauth.Principal, bool) {
			if d.principal == nil {
				return apiauth.Principal{}, false
			}
			return *d.principal, true
		},
		AuthenticateRequest: func(*http.Request) (apiauth.Principal, bool, error) {
			if d.authErr != nil {
				return apiauth.Principal{}, false, d.authErr
			}
			if d.principal == nil {
				return apiauth.Principal{}, false, nil
			}
			return *d.principal, true, nil
		},
		WriteJSON: func(w http.ResponseWriter, status int, v any) {
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(status)
			_ = json.NewEncoder(w).Encode(v)
		},
		WriteBodyDecodeError: func(w http.ResponseWriter, _ error) {
			http.Error(w, `{"error":"invalid_request_body","message":"decode"}`, http.StatusBadRequest)
		},
		RequestIP:          func(*http.Request) string { return "203.0.113.9" },
		RequestSource:      func(*http.Request) string { return "test" },
		AuditSource:        func(*http.Request, apiauth.Principal) string { return "test" },
		AuditIdentityLabel: func(apiauth.Principal) string { return "test" },
	}
}

func admin() *apiauth.Principal { return &apiauth.Principal{Role: "admin", Subject: "admin-1"} }
func user() *apiauth.Principal  { return &apiauth.Principal{Role: "user", Subject: "user-1"} }

func errorCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v (%q)", err, rec.Body.String())
	}
	code, _ := body["error"].(string)
	return code
}

func TestHandleAuthMe(t *testing.T) {
	t.Run("no principal is unauthorized", func(t *testing.T) {
		rec := httptest.NewRecorder()
		identity.HandleAuthMe(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil), deps{}.build())
		if rec.Code != 401 || errorCode(t, rec) != "unauthorized" {
			t.Fatalf("status=%d body=%s, want 401 unauthorized", rec.Code, rec.Body)
		}
	})
	t.Run("principal is returned", func(t *testing.T) {
		rec := httptest.NewRecorder()
		p := &apiauth.Principal{Role: "user", Subject: "user-1", Email: "u@example.com"}
		identity.HandleAuthMe(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil), deps{principal: p}.build())
		var body struct {
			Authenticated bool `json:"authenticated"`
			Principal     struct {
				Role, Subject, Email string
			} `json:"principal"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if rec.Code != 200 || !body.Authenticated || body.Principal.Role != "user" || body.Principal.Subject != "user-1" || body.Principal.Email != "u@example.com" {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("principal fields are snake_case", func(t *testing.T) {
		rec := httptest.NewRecorder()
		p := &apiauth.Principal{Role: "user", Subject: "user-1", AllowedNamespaces: []string{"mcp-team-a"}}
		identity.HandleAuthMe(rec, httptest.NewRequest(http.MethodGet, "/api/v1/auth/me", nil), deps{principal: p}.build())
		var body struct {
			Principal struct {
				AllowedNamespaces []string `json:"allowed_namespaces"`
			} `json:"principal"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Principal.AllowedNamespaces) != 1 || body.Principal.AllowedNamespaces[0] != "mcp-team-a" || strings.Contains(rec.Body.String(), "allowedNamespaces") {
			t.Fatalf("body=%s, want allowed_namespaces", rec.Body)
		}
	})
}

func postUsers(d identity.Dependencies, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	identity.HandleUsers(rec, httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(body)), d)
	return rec
}

func TestHandleUsers(t *testing.T) {
	const valid = `{"email":"new@example.com","password":"correct-horse-battery"}`

	t.Run("missing platform store is 503", func(t *testing.T) {
		rec := postUsers(deps{principal: admin()}.build(), valid)
		if rec.Code != 503 || errorCode(t, rec) != "service_unavailable" {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("non-POST is 405 with allow header", func(t *testing.T) {
		rec := httptest.NewRecorder()
		identity.HandleUsers(rec, httptest.NewRequest(http.MethodGet, "/api/v1/users", nil), deps{principal: admin(), platform: platformstore.NewStoreWithDB(nil)}.build())
		if rec.Code != 405 || rec.Header().Get("allow") != "POST" {
			t.Fatalf("status=%d allow=%q", rec.Code, rec.Header().Get("allow"))
		}
	})
	t.Run("malformed body is 400", func(t *testing.T) {
		rec := postUsers(deps{principal: admin(), platform: platformstore.NewStoreWithDB(nil)}.build(), `{not json`)
		if rec.Code != 400 {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("unknown role is 400 invalid role", func(t *testing.T) {
		rec := postUsers(deps{principal: admin(), platform: platformstore.NewStoreWithDB(nil)}.build(), `{"email":"a@example.com","password":"correct-horse-battery","role":"superuser"}`)
		if rec.Code != 400 || errorCode(t, rec) != "invalid_request_body" || !strings.Contains(rec.Body.String(), "invalid role") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("authentication error is 500 auth_failed", func(t *testing.T) {
		rec := postUsers(deps{authErr: errors.New("backend down"), platform: platformstore.NewStoreWithDB(nil)}.build(), valid)
		if rec.Code != 500 || errorCode(t, rec) != "auth_failed" {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("anonymous caller is forbidden", func(t *testing.T) {
		rec := postUsers(deps{platform: platformstore.NewStoreWithDB(nil)}.build(), valid)
		if rec.Code != 403 || errorCode(t, rec) != "forbidden" {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("non-admin is forbidden", func(t *testing.T) {
		rec := postUsers(deps{principal: user(), platform: platformstore.NewStoreWithDB(nil)}.build(), valid)
		if rec.Code != 403 || !strings.Contains(rec.Body.String(), "admin role required") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("invalid account input is 400 with the validation message", func(t *testing.T) {
		rec := postUsers(deps{principal: admin(), platform: platformstore.NewStoreWithDB(nil)}.build(), `{"email":"not-an-email","password":"correct-horse-battery"}`)
		if rec.Code != 400 || errorCode(t, rec) != "invalid_request_body" || !strings.Contains(rec.Body.String(), "valid email required") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("short password is 400", func(t *testing.T) {
		rec := postUsers(deps{principal: admin(), platform: platformstore.NewStoreWithDB(nil)}.build(), `{"email":"a@example.com","password":"short"}`)
		if rec.Code != 400 || !strings.Contains(rec.Body.String(), "at least 8 characters") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})

	// The remaining cases drive the database boundary with sqlmock (no Postgres).
	insertUsers := `INSERT INTO users`
	t.Run("duplicate email is 409 conflict", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectBegin()
		mock.ExpectExec(insertUsers).WillReturnError(&pq.Error{Code: "23505", Constraint: "users_email_key"})
		mock.ExpectRollback()
		rec := postUsers(deps{principal: admin(), platform: platformstore.NewStoreWithDB(db)}.build(), valid)
		if rec.Code != 409 || errorCode(t, rec) != "conflict" || !strings.Contains(rec.Body.String(), "already exists") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("unexpected database failure is 500 without leaking the cause", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		mock.ExpectBegin()
		mock.ExpectExec(insertUsers).WillReturnError(errors.New("secret-connection-detail"))
		mock.ExpectRollback()
		rec := postUsers(deps{principal: admin(), platform: platformstore.NewStoreWithDB(db)}.build(), valid)
		if rec.Code != 500 || errorCode(t, rec) != "internal_error" || strings.Contains(rec.Body.String(), "secret-connection-detail") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
}

func TestHandleUserAPIKeys(t *testing.T) {
	t.Run("no principal is 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		identity.HandleUserAPIKeys(rec, httptest.NewRequest(http.MethodGet, "/api/v1/user/api-keys", nil), deps{keys: newKeyStore()}.build())
		if rec.Code != 401 {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("principal without user id is 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		identity.HandleUserAPIKeys(rec, httptest.NewRequest(http.MethodGet, "/api/v1/user/api-keys", nil), deps{principal: &apiauth.Principal{Role: "user", Subject: "  "}, keys: newKeyStore()}.build())
		if rec.Code != 401 {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("missing key store is 503", func(t *testing.T) {
		rec := httptest.NewRecorder()
		identity.HandleUserAPIKeys(rec, httptest.NewRequest(http.MethodGet, "/api/v1/user/api-keys", nil), deps{principal: user()}.build())
		if rec.Code != 503 || !strings.Contains(rec.Body.String(), "user api key store not configured") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("unsupported method is 405 with allow header", func(t *testing.T) {
		rec := httptest.NewRecorder()
		identity.HandleUserAPIKeys(rec, httptest.NewRequest(http.MethodPut, "/api/v1/user/api-keys", nil), deps{principal: user(), keys: newKeyStore()}.build())
		if rec.Code != 405 || rec.Header().Get("allow") != "GET, POST" {
			t.Fatalf("status=%d allow=%q", rec.Code, rec.Header().Get("allow"))
		}
	})
	t.Run("list of no keys is an empty array", func(t *testing.T) {
		rec := httptest.NewRecorder()
		identity.HandleUserAPIKeys(rec, httptest.NewRequest(http.MethodGet, "/api/v1/user/api-keys", nil), deps{principal: user(), keys: newKeyStore()}.build())
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"keys":[]`) {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("list store failure is 500 query_failed", func(t *testing.T) {
		ks := newKeyStore()
		ks.listErr = errors.New("db down")
		rec := httptest.NewRecorder()
		identity.HandleUserAPIKeys(rec, httptest.NewRequest(http.MethodGet, "/api/v1/user/api-keys", nil), deps{principal: user(), keys: ks}.build())
		if rec.Code != 500 || errorCode(t, rec) != "query_failed" || strings.Contains(rec.Body.String(), "db down") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("create with malformed body is 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		identity.HandleUserAPIKeys(rec, httptest.NewRequest(http.MethodPost, "/api/v1/user/api-keys", strings.NewReader("{")), deps{principal: user(), keys: newKeyStore()}.build())
		if rec.Code != 400 {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("create store validation error is 400 with its message", func(t *testing.T) {
		ks := newKeyStore()
		ks.createErr = errors.New("name is required")
		rec := httptest.NewRecorder()
		identity.HandleUserAPIKeys(rec, httptest.NewRequest(http.MethodPost, "/api/v1/user/api-keys", strings.NewReader(`{"name":""}`)), deps{principal: user(), keys: ks}.build())
		if rec.Code != 400 || errorCode(t, rec) != "invalid_request_body" || !strings.Contains(rec.Body.String(), "name is required") {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
	})
	t.Run("create returns the cleartext key once and stores it for the caller", func(t *testing.T) {
		ks := newKeyStore()
		d := deps{principal: user(), keys: ks}.build()
		rec := httptest.NewRecorder()
		identity.HandleUserAPIKeys(rec, httptest.NewRequest(http.MethodPost, "/api/v1/user/api-keys", strings.NewReader(`{"name":"laptop"}`)), d)
		var body struct {
			APIKey string `json:"api_key"`
		}
		if rec.Code != 201 || json.Unmarshal(rec.Body.Bytes(), &body) != nil || body.APIKey != "pk_test_cleartext" || !strings.Contains(rec.Body.String(), `"one_time_key":"pk_test_cleartext"`) {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body)
		}
		rec = httptest.NewRecorder()
		identity.HandleUserAPIKeys(rec, httptest.NewRequest(http.MethodGet, "/api/v1/user/api-keys", nil), d)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"name":"laptop"`) || strings.Contains(rec.Body.String(), "pk_test_cleartext") {
			t.Fatalf("list status=%d body=%s (must list the key without its cleartext)", rec.Code, rec.Body)
		}
	})
}

func TestHandleUserAPIKeyItem(t *testing.T) {
	del := func(d identity.Dependencies, method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		identity.HandleUserAPIKeyItem(rec, httptest.NewRequest(method, path, nil), d)
		return rec
	}
	owned := func() *keyStore {
		ks := newKeyStore()
		ks.keys["user-1"] = map[string]platformstore.APIKeySummary{"key-1": {ID: "key-1", Name: "laptop"}}
		return ks
	}
	tests := []struct {
		name       string
		d          deps
		method     string
		path       string
		wantStatus int
		wantAllow  string
		wantBody   string
	}{
		{"no principal", deps{keys: owned()}, "DELETE", "/api/v1/user/api-keys/key-1", 401, "", ""},
		{"missing store", deps{principal: user()}, "DELETE", "/api/v1/user/api-keys/key-1", 503, "", "user api key store not configured"},
		{"GET not allowed", deps{principal: user(), keys: owned()}, "GET", "/api/v1/user/api-keys/key-1", 405, "DELETE", ""},
		{"empty key id", deps{principal: user(), keys: owned()}, "DELETE", "/api/v1/user/api-keys/", 400, "", "invalid key path"},
		{"nested path", deps{principal: user(), keys: owned()}, "DELETE", "/api/v1/user/api-keys/key-1/extra", 400, "", "invalid key path"},
		{"key owned by another user is 404", deps{principal: &apiauth.Principal{Role: "user", Subject: "user-2"}, keys: owned()}, "DELETE", "/api/v1/user/api-keys/key-1", 404, "", "key not found"},
		{"unknown key is 404", deps{principal: user(), keys: owned()}, "DELETE", "/api/v1/user/api-keys/nope", 404, "", "key not found"},
		{"store failure is 500", deps{principal: user(), keys: func() *keyStore { k := owned(); k.revokeErr = errors.New("db down"); return k }()}, "DELETE", "/api/v1/user/api-keys/key-1", 500, "", "failed to revoke key"},
		{"owner revokes key", deps{principal: user(), keys: owned()}, "DELETE", "/api/v1/user/api-keys/key-1/", 200, "", `"revoked":true`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := del(tc.d.build(), tc.method, tc.path)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status=%d body=%s, want %d", rec.Code, rec.Body, tc.wantStatus)
			}
			if got := rec.Header().Get("allow"); got != tc.wantAllow {
				t.Errorf("allow=%q, want %q", got, tc.wantAllow)
			}
			if !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Errorf("body=%s, want substring %q", rec.Body, tc.wantBody)
			}
		})
	}
	t.Run("other user's key stays unrevoked", func(t *testing.T) {
		ks := owned()
		del(deps{principal: &apiauth.Principal{Role: "user", Subject: "user-2"}, keys: ks}.build(), "DELETE", "/api/v1/user/api-keys/key-1")
		if ks.keys["user-1"]["key-1"].Revoked {
			t.Fatal("key owned by user-1 was revoked by user-2")
		}
	})
}

func TestHandleUserImagePublishActivity(t *testing.T) {
	post := func(d identity.Dependencies, method, body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		identity.HandleUserImagePublishActivity(rec, httptest.NewRequest(method, "/api/v1/user/image-publish", strings.NewReader(body)), d)
		return rec
	}
	store := platformstore.NewStoreWithDB(nil)
	tests := []struct {
		name       string
		d          deps
		method     string
		body       string
		wantStatus int
		wantAllow  string
		wantBody   string
	}{
		{"missing platform store", deps{principal: user()}, "POST", `{"image_ref":"r/a:1"}`, 503, "", "platform identity database not configured"},
		{"GET not allowed", deps{principal: user(), platform: store}, "GET", "", 405, "POST", ""},
		{"no principal", deps{platform: store}, "POST", `{"image_ref":"r/a:1"}`, 401, "", ""},
		{"malformed body", deps{principal: user(), platform: store}, "POST", `{`, 400, "", ""},
		{"blank image_ref", deps{principal: user(), platform: store}, "POST", `{"image_ref":"   "}`, 400, "", "image_ref is required"},
		{"image_ref too long", deps{principal: user(), platform: store}, "POST", `{"image_ref":"` + strings.Repeat("a", 513) + `"}`, 400, "", "too long"},
		{"source_image too long", deps{principal: user(), platform: store}, "POST", `{"image_ref":"r/a:1","source_image":"` + strings.Repeat("a", 513) + `"}`, 400, "", "too long"},
		{"mode too long", deps{principal: user(), platform: store}, "POST", `{"image_ref":"r/a:1","mode":"` + strings.Repeat("a", 65) + `"}`, 400, "", "too long"},
		{"image_ref at the 512 limit is accepted", deps{principal: user(), platform: store}, "POST", `{"image_ref":"` + strings.Repeat("a", 512) + `"}`, 202, "", `"ok":true`},
		{"accepted with trimmed image_ref", deps{principal: user(), platform: store}, "POST", `{"image_ref":"  r/a:1  ","mode":"push"}`, 202, "", `"image_ref":"r/a:1"`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := post(tc.d.build(), tc.method, tc.body)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status=%d body=%s, want %d", rec.Code, rec.Body, tc.wantStatus)
			}
			if got := rec.Header().Get("allow"); got != tc.wantAllow {
				t.Errorf("allow=%q, want %q", got, tc.wantAllow)
			}
			if !strings.Contains(rec.Body.String(), tc.wantBody) {
				t.Errorf("body=%s, want substring %q", rec.Body, tc.wantBody)
			}
		})
	}
}

func TestNormalizePasswordUserRole(t *testing.T) {
	tests := []struct {
		name    string
		in      string
		want    string
		wantErr bool
	}{
		{"empty defaults to user", "", "user", false},
		{"whitespace defaults to user", "   ", "user", false},
		{"user", "user", "user", false},
		{"admin", "admin", "admin", false},
		{"mixed case admin", " AdMiN ", "admin", false},
		{"upper user", "USER", "user", false},
		{"unknown", "superuser", "", true},
		{"owner is not a platform role", "owner", "", true},
		{"embedded space", "ad min", "", true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := identity.NormalizePasswordUserRole(tc.in)
			if (err != nil) != tc.wantErr || got != tc.want {
				t.Fatalf("NormalizePasswordUserRole(%q) = %q, %v; want %q, err=%v", tc.in, got, err, tc.want, tc.wantErr)
			}
		})
	}
}

func TestRegistryCredentialUsername(t *testing.T) {
	tests := []struct {
		name string
		p    apiauth.Principal
		want string
	}{
		{"namespace wins", apiauth.Principal{Namespace: " team-a ", Subject: "sub", Email: "e@example.com"}, "team-a"},
		{"subject when no namespace", apiauth.Principal{Namespace: "  ", Subject: " sub ", Email: "e@example.com"}, "sub"},
		{"email as last resort", apiauth.Principal{Email: " e@example.com "}, "e@example.com"},
		{"nothing", apiauth.Principal{}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := identity.RegistryCredentialUsername(tc.p); got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}
}
