package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers/gorillamux"

	"mcp-platform-api/internal/platformstore"
	"mcp-runtime/pkg/openapi"
	"mcp-runtime/pkg/passport/passporttest"
)

// contractCase drives the real routes and validates the request and the
// response against openapi.yaml with openapi3filter. Cases use only routes that
// do not need Postgres; DB-backed routes belong to the platform harness.
type contractCase struct {
	name   string
	method string
	path   string
	body   string
	status int
}

func TestProviderResponsesMatchOpenAPIContract(t *testing.T) {
	doc, err := openapi.Load(openAPISpec)
	if err != nil {
		t.Fatal(err)
	}
	router, err := gorillamux.NewRouter(doc)
	if err != nil {
		t.Fatal(err)
	}

	srv := &apiServer{
		apiKeys:      map[string]struct{}{},
		adminAPIKeys: map[string]struct{}{},
		// A zero-value store passes the nil check and lets the signup role gates
		// run; they answer before any database access.
		platform: &platformstore.Store{},
	}
	testAuthenticator(srv)
	_, verifier := passporttest.NewKeys(t)
	srv.authentic.Verifier = verifier
	mux := http.NewServeMux()
	srv.registerRoutes(mux)

	cases := []contractCase{
		{"health", http.MethodGet, "/health", "", http.StatusOK},
		{"auth me unauthenticated", http.MethodGet, "/api/v1/auth/me", "", http.StatusUnauthorized},
		{"signup invalid role", http.MethodPost, "/api/v1/auth/signup", `{"email":"a@example.com","password":"pw-long-enough","role":"superuser"}`, http.StatusBadRequest},
		{"signup admin without admin principal", http.MethodPost, "/api/v1/auth/signup", `{"email":"a@example.com","password":"pw-long-enough","role":"admin"}`, http.StatusForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var reqBody io.Reader
			if tc.body != "" {
				reqBody = strings.NewReader(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.path, reqBody)
			if tc.body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			route, params, err := router.FindRoute(req)
			if err != nil {
				t.Fatalf("route not in spec: %v", err)
			}
			reqInput := &openapi3filter.RequestValidationInput{
				Request:    req,
				PathParams: params,
				Route:      route,
				Options:    &openapi3filter.Options{AuthenticationFunc: openapi3filter.NoopAuthenticationFunc},
			}
			if err := openapi3filter.ValidateRequest(context.Background(), reqInput); err != nil {
				t.Fatalf("request violates spec: %v", err)
			}

			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != tc.status {
				t.Fatalf("status=%d body=%s, want %d", rec.Code, rec.Body, tc.status)
			}
			respInput := &openapi3filter.ResponseValidationInput{
				RequestValidationInput: reqInput,
				Status:                 rec.Code,
				Header:                 rec.Header(),
				Body:                   io.NopCloser(bytes.NewReader(rec.Body.Bytes())),
			}
			if err := openapi3filter.ValidateResponse(context.Background(), respInput); err != nil {
				t.Fatalf("response violates spec: %v (body=%s)", err, rec.Body)
			}
		})
	}
}
