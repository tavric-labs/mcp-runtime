package k8sclient

import (
	"context"
	"errors"
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

func TestClientAuthCASecrets(t *testing.T) {
	option := func(spec map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
	}
	auth := func(mode string, names any) map[string]any {
		ca := map[string]any{"clientAuthType": mode}
		if names != nil {
			ca["secretNames"] = names
		}
		return map[string]any{"clientAuth": ca}
	}
	tests := []struct {
		name    string
		option  *unstructured.Unstructured
		want    []string
		wantErr string
	}{
		{"nil option", nil, nil, "TLSOption is unavailable"},
		{"no clientAuth", option(map[string]any{}), nil, "does not request and verify"},
		{"NoClientCert", option(auth("NoClientCert", []any{"ca"})), nil, "does not request and verify"},
		{"RequestClientCert does not verify", option(auth("RequestClientCert", []any{"ca"})), nil, "does not request and verify"},
		{"RequireAnyClientCert does not verify", option(auth("RequireAnyClientCert", []any{"ca"})), nil, "does not request and verify"},
		{"verify without secrets", option(auth("RequireAndVerifyClientCert", nil)), nil, "no client CA bundle"},
		{"verify with empty secrets", option(auth("VerifyClientCertIfGiven", []any{})), nil, "no client CA bundle"},
		{"malformed secretNames", option(auth("RequireAndVerifyClientCert", "not-a-list")), nil, "no client CA bundle"},
		{"RequireAndVerifyClientCert", option(auth("RequireAndVerifyClientCert", []any{"ca-a", "ca-b"})), []string{"ca-a", "ca-b"}, ""},
		{"VerifyClientCertIfGiven", option(auth("VerifyClientCertIfGiven", []any{"ca-a"})), []string{"ca-a"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ClientAuthCASecrets(tc.option)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || got != nil {
					t.Fatalf("got (%v, %v), want error containing %q", got, err, tc.wantErr)
				}
				return
			}
			if err != nil || strings.Join(got, ",") != strings.Join(tc.want, ",") {
				t.Fatalf("got (%v, %v), want %v", got, err, tc.want)
			}
		})
	}
}

func TestSelectedTLSOptionErrorsAndTrimming(t *testing.T) {
	route := func(spec map[string]any) *unstructured.Unstructured {
		return &unstructured.Unstructured{Object: map[string]any{"metadata": map[string]any{"namespace": "team"}, "spec": spec}}
	}
	tests := []struct {
		name      string
		route     *unstructured.Unstructured
		defaultNS string
		wantNS    string
		wantName  string
		wantErr   string
	}{
		{"nil route", nil, "traefik", "", "", "IngressRoute is unavailable"},
		{"tls is not a map", route(map[string]any{"tls": "yes"}), "traefik", "", "", "no TLS configuration"},
		{"whitespace-only default namespace is unconfigured", route(map[string]any{"tls": map[string]any{}}), "   ", "", "", "unconfigured default TLSOption"},
		{"names are trimmed", route(map[string]any{"tls": map[string]any{"options": map[string]any{"name": " mtls ", "namespace": " sec "}}}), "", "sec", "mtls", ""},
		{"default namespace trimmed", route(map[string]any{"tls": map[string]any{}}), " traefik ", "traefik", "default", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ns, name, err := SelectedTLSOption(tc.route, tc.defaultNS)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || ns != tc.wantNS || name != tc.wantName {
				t.Fatalf("got (%s, %s, %v), want (%s, %s)", ns, name, err, tc.wantNS, tc.wantName)
			}
		})
	}
}

func TestDeploymentConfigErrorsAndDefaults(t *testing.T) {
	cmGetter := func(data map[string]string, err error) ConfigMapGetter {
		return func(context.Context, string, string) (*corev1.ConfigMap, error) {
			if err != nil {
				return nil, err
			}
			return &corev1.ConfigMap{Data: data}, nil
		}
	}
	ref := func(name, key string, optional bool) corev1.EnvVar {
		return corev1.EnvVar{Name: "FLAG", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
			LocalObjectReference: corev1.LocalObjectReference{Name: name}, Key: key, Optional: &optional}}}
	}
	notFound := apierrors.NewNotFound(schema.GroupResource{Resource: "configmaps"}, "cm")
	tests := []struct {
		name    string
		env     []corev1.EnvVar
		get     ConfigMapGetter
		want    string
		wantErr string
	}{
		{"required key missing from ConfigMap", []corev1.EnvVar{ref("cm", "FLAG", false)}, cmGetter(map[string]string{"other": "x"}, nil), "", "has no key"},
		{"optional key missing yields empty", []corev1.EnvVar{ref("cm", "FLAG", true)}, cmGetter(map[string]string{}, nil), "", ""},
		{"optional ConfigMap missing yields empty", []corev1.EnvVar{ref("cm", "FLAG", true)}, cmGetter(nil, notFound), "", ""},
		{"required ConfigMap missing fails", []corev1.EnvVar{ref("cm", "FLAG", false)}, cmGetter(nil, notFound), "", "is unavailable"},
		{"optional ConfigMap with non-NotFound error fails", []corev1.EnvVar{ref("cm", "FLAG", true)}, cmGetter(nil, errors.New("boom")), "", "is unavailable"},
		{"nil ConfigMap fails", []corev1.EnvVar{ref("cm", "FLAG", false)}, func(context.Context, string, string) (*corev1.ConfigMap, error) { return nil, nil }, "", "is unavailable"},
		{"nil reader fails", []corev1.EnvVar{ref("cm", "FLAG", false)}, nil, "", "ConfigMap reader is unavailable"},
		{"literal with expansion rejected", []corev1.EnvVar{{Name: "FLAG", Value: "$(OTHER)"}}, nil, "", "environment expansion is unsupported"},
		{"literal value is trimmed", []corev1.EnvVar{{Name: "FLAG", Value: "  on \n"}}, nil, "on", ""},
		{"later duplicate env wins", []corev1.EnvVar{{Name: "FLAG", Value: "first"}, {Name: "FLAG", Value: "second"}}, nil, "second", ""},
		{"unset key resolves to empty", nil, nil, "", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			d := &appsv1.Deployment{}
			d.Namespace = "ns"
			d.Spec.Template.Spec.Containers = []corev1.Container{{Name: "manager", Env: tc.env}}
			got, err := DeploymentConfig(context.Background(), d, "manager", []string{"FLAG"}, tc.get)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) || !strings.Contains(err.Error(), "cannot resolve FLAG") {
					t.Fatalf("err = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil || got["FLAG"] != tc.want {
				t.Fatalf("got (%v, %v), want %q", got, err, tc.want)
			}
		})
	}
	t.Run("nil deployment and unknown container", func(t *testing.T) {
		if _, err := DeploymentConfig(context.Background(), nil, "manager", nil, nil); err == nil || !strings.Contains(err.Error(), "deployment is unavailable") {
			t.Fatalf("err = %v", err)
		}
		d := &appsv1.Deployment{}
		d.Spec.Template.Spec.Containers = []corev1.Container{{Name: "sidecar"}}
		if _, err := DeploymentConfig(context.Background(), d, "manager", nil, nil); err == nil || !strings.Contains(err.Error(), `container "manager" is unavailable`) {
			t.Fatalf("err = %v", err)
		}
	})
}
