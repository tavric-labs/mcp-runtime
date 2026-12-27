package k8sclient

import (
	"errors"
	"fmt"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func TestHTTPStatusFromK8sErrorTable(t *testing.T) {
	status := func(code int32, msg string) error {
		return &apierrors.StatusError{ErrStatus: metav1.Status{Code: code, Message: msg}}
	}
	tests := []struct {
		name     string
		err      error
		wantCode int
		wantMsg  string
	}{
		{"nil is OK with empty message", nil, 200, ""},
		{"404 status keeps code and message", status(404, "pods \"x\" not found"), 404, "pods \"x\" not found"},
		{"403 status", status(403, "denied"), 403, "denied"},
		{"code below 400 becomes 500", status(302, "moved"), 500, "moved"},
		{"code zero becomes 500", status(0, "unset"), 500, "unset"},
		{"code 600 becomes 500", status(600, "weird"), 500, "weird"},
		{"boundary 400 kept", status(400, "bad"), 400, "bad"},
		{"boundary 599 kept", status(599, "edge"), 599, "edge"},
		{"wrapped status error still maps", fmt.Errorf("ctx: %w", status(422, "invalid")), 422, "invalid"},
		{"plain error is 500", errors.New("plain failure"), 500, "plain failure"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code, msg := HTTPStatusFromK8sError(tc.err)
			if code != tc.wantCode || msg != tc.wantMsg {
				t.Fatalf("got (%d, %q), want (%d, %q)", code, msg, tc.wantCode, tc.wantMsg)
			}
		})
	}
}
