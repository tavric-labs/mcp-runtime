package platformapi

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"mcp-runtime/internal/cli/authfile"
)

func TestHTTPAPIErrorHidesHTMLBody(t *testing.T) {
	got := httpAPIError(http.StatusBadGateway, []byte("<html><body>nginx</body></html>")).Error()
	if got != "API 502: Bad Gateway" {
		t.Fatalf("error = %q", got)
	}
}

func TestAuthRequiredErrorLeadsWithCause(t *testing.T) {
	err := AuthRequiredError(authfile.ErrNotFound)
	if !strings.HasPrefix(err.Error(), "not logged in") {
		t.Fatalf("error should lead with the cause: %v", err)
	}
	broken := errors.New("parse credentials: bad file")
	err = AuthRequiredError(broken)
	if !errors.Is(err, broken) || !strings.HasPrefix(err.Error(), "could not load platform credentials") {
		t.Fatalf("unreadable credentials must not be reported as missing: %v", err)
	}
}
