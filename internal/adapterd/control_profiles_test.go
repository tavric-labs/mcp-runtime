package adapterd

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func controlDo(c *Control, method, path, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	rec := httptest.NewRecorder()
	c.Handler().ServeHTTP(rec, req)
	return rec
}

func TestControlAddProfileHandler(t *testing.T) {
	t.Run("creates a profile and returns its local URL and token once", func(t *testing.T) {
		d := testDaemon(t.TempDir())
		c := &Control{Daemon: d}
		rec := controlDo(c, http.MethodPost, "/v1/profiles", `{"server":"cully","runtime_url":"https://mcp.example/cully/mcp","agent":"agt_a"}`)
		if rec.Code != http.StatusCreated {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		var got struct {
			Profile    Profile `json:"profile"`
			LocalURL   string  `json:"local_url"`
			LocalToken string  `json:"local_token"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if got.LocalURL != "http://"+DefaultListenAddr+"/cully/mcp" || got.LocalToken == "" {
			t.Fatalf("response %+v", got)
		}
		stored, err := d.Store.List()
		if err != nil || len(stored) != 1 || stored[0].ID != got.Profile.ID || stored[0].Agent != "agt_a" {
			t.Fatalf("stored %+v err %v", stored, err)
		}
		if token, err := d.Secrets.Get(tokenAccount(got.Profile.ID)); err != nil || token != got.LocalToken {
			t.Fatalf("stored token %q err %v", token, err)
		}
	})
	t.Run("rejects bad bodies without storing anything", func(t *testing.T) {
		for name, body := range map[string]string{
			"malformed json":      `{`,
			"missing server":      `{"runtime_url":"https://mcp.example/x/mcp"}`,
			"missing runtime url": `{"server":"cully"}`,
			"blank fields":        `{"server":"  ","runtime_url":"  "}`,
		} {
			d := testDaemon(t.TempDir())
			rec := controlDo(&Control{Daemon: d}, http.MethodPost, "/v1/profiles", body)
			if rec.Code != http.StatusBadRequest {
				t.Errorf("%s: status %d: %s", name, rec.Code, rec.Body.String())
			}
			if items, _ := d.Store.List(); len(items) != 0 {
				t.Errorf("%s: stored %+v", name, items)
			}
		}
	})
}

func TestControlDeleteProfileHandler(t *testing.T) {
	setup := func(t *testing.T) (*Control, Profile, Profile) {
		d := testDaemon(t.TempDir())
		ctx := context.Background()
		a, _, err := d.AddProfile(ctx, AddProfileRequest{Server: "cully", RuntimeURL: "https://mcp.example/cully/mcp"})
		if err != nil {
			t.Fatal(err)
		}
		b, _, err := d.AddProfile(ctx, AddProfileRequest{Server: "other", RuntimeURL: "https://mcp.example/other/mcp"})
		if err != nil {
			t.Fatal(err)
		}
		return &Control{Daemon: d}, a, b
	}
	t.Run("removes only the named profile and keeps its token without purge", func(t *testing.T) {
		c, a, b := setup(t)
		rec := controlDo(c, http.MethodDelete, "/v1/profiles/"+a.ID, "")
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		items, _ := c.Daemon.Store.List()
		if len(items) != 1 || items[0].ID != b.ID {
			t.Fatalf("remaining %+v", items)
		}
		if _, err := c.Daemon.Secrets.Get(tokenAccount(a.ID)); err != nil {
			t.Fatalf("token removed without purge: %v", err)
		}
	})
	t.Run("purge=true also removes the local token", func(t *testing.T) {
		c, a, _ := setup(t)
		if rec := controlDo(c, http.MethodDelete, "/v1/profiles/"+a.ID+"?purge=true", ""); rec.Code != http.StatusNoContent {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		if _, err := c.Daemon.Secrets.Get(tokenAccount(a.ID)); err == nil {
			t.Fatal("purge kept the local token")
		}
	})
	t.Run("unknown profile is a bad request and changes nothing", func(t *testing.T) {
		c, _, _ := setup(t)
		rec := controlDo(c, http.MethodDelete, "/v1/profiles/nope", "")
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "not found") {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		if items, _ := c.Daemon.Store.List(); len(items) != 2 {
			t.Fatalf("items %+v", items)
		}
	})
}

func TestControlRestartProfileHandler(t *testing.T) {
	d := testDaemon(t.TempDir())
	enrolls := 0
	d.Hooks.Enroll = func(context.Context, Profile) (Material, error) {
		enrolls++
		return Material{}, io.EOF
	}
	created, _, err := d.AddProfile(context.Background(), AddProfileRequest{Server: "cully", RuntimeURL: "https://mcp.example/cully/mcp"})
	if err != nil {
		t.Fatal(err)
	}
	c := &Control{Daemon: d}

	before := enrolls
	rec := controlDo(c, http.MethodPost, "/v1/profiles/"+created.ID+"/restart", "")
	if rec.Code != http.StatusOK || enrolls != before+1 {
		t.Fatalf("status %d enrolls %d->%d: %s", rec.Code, before, enrolls, rec.Body.String())
	}
	var status Status
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil || len(status.Profiles) != 1 || status.Profiles[0].ID != created.ID {
		t.Fatalf("restart response %s (%v)", rec.Body.String(), err)
	}

	before = enrolls
	rec = controlDo(c, http.MethodPost, "/v1/profiles/nope/restart", "")
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "not found") || enrolls != before {
		t.Fatalf("unknown profile: status %d enrolls %d->%d: %s", rec.Code, before, enrolls, rec.Body.String())
	}
}
