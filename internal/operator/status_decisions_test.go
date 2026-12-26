package operator

import (
	"strings"
	"testing"
	"time"
)

func TestObservedServerError(t *testing.T) {
	longNotReady := "Deployment is not ready; " + strings.Repeat("x", 2*maxDeploymentDiagnosticText)
	longError := strings.Repeat("e", 2*maxDeploymentDiagnosticText)

	tests := []struct {
		name        string
		phase       string
		message     string
		readiness   resourceReadiness
		wantNil     bool
		wantReason  string
		wantMessage string
	}{
		{name: "error phase", phase: "Error", message: "boom", wantReason: "ReconcileError", wantMessage: "boom"},
		{name: "error phase is case and whitespace insensitive", phase: "  eRRor ", message: "boom", wantReason: "ReconcileError", wantMessage: "boom"},
		{name: "error phase wins over deployment-not-ready prefix", phase: "Error", message: "Deployment is not ready; pod crashing", wantReason: "ReconcileError", wantMessage: "Deployment is not ready; pod crashing"},
		{name: "message is trimmed", phase: "Error", message: "  boom \n", wantReason: "ReconcileError", wantMessage: "boom"},
		{name: "pending deployment not ready", phase: "Pending", message: "Deployment is not ready; pod crashing", wantReason: "DeploymentNotReady", wantMessage: "Deployment is not ready; pod crashing"},
		{name: "deployment ready suppresses not-ready message", phase: "Pending", message: "Deployment is not ready; pod crashing", readiness: resourceReadiness{Deployment: true}, wantNil: true},
		{name: "not-ready prefix must lead the message", phase: "Pending", message: "waiting: Deployment is not ready; pod crashing", wantNil: true},
		{name: "other pending message", phase: "Pending", message: "Waiting for ingress", wantNil: true},
		{name: "ready phase with message", phase: "Ready", message: "all good", readiness: resourceReadiness{Deployment: true}, wantNil: true},
		{name: "empty message on error phase", phase: "Error", message: "", wantNil: true},
		{name: "whitespace message on error phase", phase: "Error", message: " \t\n", wantNil: true},
		{name: "error message over the limit is truncated", phase: "Error", message: longError, wantReason: "ReconcileError", wantMessage: longError[:maxDeploymentDiagnosticText]},
		{name: "not-ready message over the limit is truncated", phase: "Pending", message: longNotReady, wantReason: "DeploymentNotReady", wantMessage: longNotReady[:maxDeploymentDiagnosticText]},
		{name: "message exactly at the limit is kept", phase: "Error", message: longError[:maxDeploymentDiagnosticText], wantReason: "ReconcileError", wantMessage: longError[:maxDeploymentDiagnosticText]},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := observedServerError(tc.phase, tc.message, tc.readiness)
			if tc.wantNil {
				if got != nil {
					t.Fatalf("observedServerError(%q, ...) = %+v; want nil", tc.phase, got)
				}
				return
			}
			if got == nil {
				t.Fatalf("observedServerError(%q, ...) = nil; want reason %q", tc.phase, tc.wantReason)
			}
			if got.Reason != tc.wantReason {
				t.Errorf("Reason = %q; want %q", got.Reason, tc.wantReason)
			}
			if got.Message != tc.wantMessage {
				t.Errorf("Message has length %d; want %d (message must equal the expected, truncated text)", len(got.Message), len(tc.wantMessage))
			}
			if got.ObservedAt.IsZero() {
				t.Error("ObservedAt is zero")
			}
			if got.ObservedAt.Location() != time.UTC {
				t.Errorf("ObservedAt location = %v; want UTC", got.ObservedAt.Location())
			}
		})
	}
}
