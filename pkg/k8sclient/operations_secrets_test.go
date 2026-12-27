package k8sclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubernetesfake "k8s.io/client-go/kubernetes/fake"
)

func TestUpsertOpaqueSecretStringData(t *testing.T) {
	ctx := context.Background()
	tests := []struct {
		name     string
		existing *corev1.Secret
		input    map[string]string
		wantType corev1.SecretType
		wantData map[string]string
	}{
		{
			name:     "creates missing secret as Opaque",
			input:    map[string]string{"token": "fake-1"},
			wantType: corev1.SecretTypeOpaque,
			wantData: map[string]string{"token": "fake-1"},
		},
		{
			name: "updates value and keeps unrelated keys",
			existing: &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
				Type:       corev1.SecretTypeOpaque,
				Data:       map[string][]byte{"token": []byte("old"), "keep": []byte("kept")},
			},
			input:    map[string]string{"token": "fake-2"},
			wantType: corev1.SecretTypeOpaque,
			wantData: map[string]string{"token": "fake-2", "keep": "kept"},
		},
		{
			name: "existing secret with nil data gets populated",
			existing: &corev1.Secret{
				ObjectMeta: metav1.ObjectMeta{Name: "creds", Namespace: "ns"},
			},
			input:    map[string]string{"a": "b"},
			wantType: corev1.SecretTypeOpaque,
			wantData: map[string]string{"a": "b"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cs := kubernetesfake.NewSimpleClientset()
			if tc.existing != nil {
				cs = kubernetesfake.NewSimpleClientset(tc.existing)
			}
			clients := &Clients{Clientset: cs}
			if err := UpsertOpaqueSecretStringData(ctx, clients, "ns", "creds", tc.input); err != nil {
				t.Fatalf("upsert: %v", err)
			}
			got, err := cs.CoreV1().Secrets("ns").Get(ctx, "creds", metav1.GetOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if got.Type != tc.wantType {
				t.Fatalf("type = %q, want %q", got.Type, tc.wantType)
			}
			if len(got.Data) != len(tc.wantData) {
				t.Fatalf("data keys = %d, want %d", len(got.Data), len(tc.wantData))
			}
			for k, v := range tc.wantData {
				if string(got.Data[k]) != v {
					t.Fatalf("data[%q] = %q, want %q", k, got.Data[k], v)
				}
			}
		})
	}
}

func TestUpsertDockerConfigSecretPayload(t *testing.T) {
	ctx := context.Background()
	cs := kubernetesfake.NewSimpleClientset(&corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "pull", Namespace: "ns"},
		Type:       corev1.SecretTypeOpaque,
		Data:       map[string][]byte{"stale": []byte("x")},
	})
	clients := &Clients{Clientset: cs}
	if err := UpsertDockerConfigSecret(ctx, clients, "ns", "pull", "registry.example.test", "robot", "fake-password"); err != nil {
		t.Fatal(err)
	}
	got, err := cs.CoreV1().Secrets("ns").Get(ctx, "pull", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got.Type != corev1.SecretTypeDockerConfigJson {
		t.Fatalf("type = %q, want %q", got.Type, corev1.SecretTypeDockerConfigJson)
	}
	var cfg struct {
		Auths map[string]struct {
			Username string `json:"username"`
			Password string `json:"password"`
			Auth     string `json:"auth"`
		} `json:"auths"`
	}
	if err := json.Unmarshal(got.Data[corev1.DockerConfigJsonKey], &cfg); err != nil {
		t.Fatalf("decode dockerconfigjson: %v", err)
	}
	entry, ok := cfg.Auths["registry.example.test"]
	if !ok || len(cfg.Auths) != 1 {
		t.Fatalf("auths = %+v, want exactly registry.example.test", cfg.Auths)
	}
	if entry.Username != "robot" || entry.Password != "fake-password" {
		t.Fatalf("entry = %+v", entry)
	}
	wantAuth := base64.StdEncoding.EncodeToString([]byte("robot:fake-password"))
	if entry.Auth != wantAuth {
		t.Fatalf("auth = %q, want %q", entry.Auth, wantAuth)
	}
}

func TestSecretAndConfigMapReaders(t *testing.T) {
	ctx := context.Background()
	cs := kubernetesfake.NewSimpleClientset(
		&corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "s", Namespace: "ns"}, Data: map[string][]byte{"k": []byte("v"), "empty": {}}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "cm", Namespace: "ns"}, Data: map[string]string{"a": "1"}},
		&corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "nodata", Namespace: "ns"}},
	)
	clients := &Clients{Clientset: cs}
	secretTests := []struct {
		name, secret, key, want string
	}{
		{"present key", "s", "k", "v"},
		{"missing key", "s", "nope", ""},
		{"empty value", "s", "empty", ""},
		{"missing secret", "absent", "k", ""},
	}
	for _, tc := range secretTests {
		t.Run("secret "+tc.name, func(t *testing.T) {
			got, err := SecretStringDataValue(ctx, clients, "ns", tc.secret, tc.key)
			if err != nil || got != tc.want {
				t.Fatalf("got (%q, %v), want (%q, nil)", got, err, tc.want)
			}
		})
	}
	cmTests := []struct {
		name, cm string
		want     map[string]string
	}{
		{"present", "cm", map[string]string{"a": "1"}},
		{"nil data is empty map", "nodata", map[string]string{}},
		{"missing configmap is empty map", "absent", map[string]string{}},
	}
	for _, tc := range cmTests {
		t.Run("configmap "+tc.name, func(t *testing.T) {
			got, err := ConfigMapData(ctx, clients, "ns", tc.cm)
			if err != nil || got == nil || len(got) != len(tc.want) {
				t.Fatalf("got (%v, %v), want %v", got, err, tc.want)
			}
			for k, v := range tc.want {
				if got[k] != v {
					t.Fatalf("got[%q] = %q, want %q", k, got[k], v)
				}
			}
		})
	}
	t.Run("configmap result is a copy", func(t *testing.T) {
		got, _ := ConfigMapData(ctx, clients, "ns", "cm")
		got["a"] = "mutated"
		again, _ := ConfigMapData(ctx, clients, "ns", "cm")
		if again["a"] != "1" {
			t.Fatalf("mutation leaked: %v", again)
		}
	})
}

func deploymentWithEnv(env ...corev1.EnvVar) *appsv1.Deployment {
	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{Name: "api", Namespace: "ns"},
		Spec: appsv1.DeploymentSpec{Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			Containers: []corev1.Container{{Name: "main", Env: env}, {Name: "sidecar"}},
		}}},
	}
}

func TestSetDeploymentEnv(t *testing.T) {
	ctx := context.Background()
	t.Run("replaces existing appends new and wires secret refs", func(t *testing.T) {
		cs := kubernetesfake.NewSimpleClientset(deploymentWithEnv(
			corev1.EnvVar{Name: "A", Value: "old"},
			corev1.EnvVar{Name: "B", Value: "untouched"},
			corev1.EnvVar{Name: "SECRET_KEY", Value: "literal-before"},
		))
		clients := &Clients{Clientset: cs}
		err := SetDeploymentEnv(ctx, clients, "ns", "api", map[string]string{"A": "new", "C": "added"}, "my-secret", []string{" SECRET_KEY ", "", "OTHER"})
		if err != nil {
			t.Fatal(err)
		}
		d, _ := cs.AppsV1().Deployments("ns").Get(ctx, "api", metav1.GetOptions{})
		byName := map[string]corev1.EnvVar{}
		for _, e := range d.Spec.Template.Spec.Containers[0].Env {
			byName[e.Name] = e
		}
		if len(byName) != 5 || len(d.Spec.Template.Spec.Containers[0].Env) != 5 {
			t.Fatalf("env = %+v, want 5 distinct vars", d.Spec.Template.Spec.Containers[0].Env)
		}
		if byName["A"].Value != "new" || byName["B"].Value != "untouched" || byName["C"].Value != "added" {
			t.Fatalf("literals wrong: %+v", byName)
		}
		for _, k := range []string{"SECRET_KEY", "OTHER"} {
			ref := byName[k].ValueFrom
			if byName[k].Value != "" || ref == nil || ref.SecretKeyRef == nil || ref.SecretKeyRef.Name != "my-secret" || ref.SecretKeyRef.Key != k {
				t.Fatalf("%s not a secretKeyRef to my-secret/%s: %+v", k, k, byName[k])
			}
		}
		if len(d.Spec.Template.Spec.Containers[1].Env) != 0 {
			t.Fatalf("sidecar env must be untouched: %+v", d.Spec.Template.Spec.Containers[1].Env)
		}
	})
	t.Run("deployment without containers is an error", func(t *testing.T) {
		d := deploymentWithEnv()
		d.Spec.Template.Spec.Containers = nil
		clients := &Clients{Clientset: kubernetesfake.NewSimpleClientset(d)}
		err := SetDeploymentEnv(ctx, clients, "ns", "api", map[string]string{"A": "b"}, "", nil)
		if err == nil || !strings.Contains(err.Error(), "has no containers") {
			t.Fatalf("err = %v", err)
		}
	})
	t.Run("missing deployment is an error", func(t *testing.T) {
		clients := &Clients{Clientset: kubernetesfake.NewSimpleClientset()}
		if err := SetDeploymentEnv(ctx, clients, "ns", "api", nil, "", nil); err == nil {
			t.Fatal("expected not found error")
		}
	})
}

func TestRestartDeploymentSetsRestartedAtFromSuppliedTime(t *testing.T) {
	ctx := context.Background()
	d := deploymentWithEnv()
	d.Spec.Template.Annotations = map[string]string{"keep": "me"}
	cs := kubernetesfake.NewSimpleClientset(d)
	clients := &Clients{Clientset: cs}
	now := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := RestartDeployment(ctx, clients, "ns", "api", now); err != nil {
		t.Fatal(err)
	}
	got, _ := cs.AppsV1().Deployments("ns").Get(ctx, "api", metav1.GetOptions{})
	ann := got.Spec.Template.Annotations
	if ann["kubectl.kubernetes.io/restartedAt"] != "2026-03-04T05:06:07Z" || ann["keep"] != "me" {
		t.Fatalf("annotations = %v", ann)
	}
	if err := RestartDeployment(ctx, clients, "ns", "missing", now); err == nil {
		t.Fatal("expected error for missing deployment")
	}
}
