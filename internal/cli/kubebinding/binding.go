// Package kubebinding stores an explicit target for CLI --use-kube operations.
// It stores references only; Kubernetes credentials remain in the source file.
package kubebinding

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"k8s.io/client-go/tools/clientcmd"
	"mcp-runtime/internal/cli/runtimeconfig"
)

const fileName = "kube-binding.json"

// Binding pins both the kubeconfig file and its named context.
type Binding struct {
	Kubeconfig string `json:"kubeconfig"`
	Context    string `json:"context"`
}

// Validate checks the referenced file without contacting Kubernetes or running
// credential plugins. A broken binding must never select an ambient cluster.
func (b Binding) Validate() error { return b.validate(false) }

// validate checks the binding. saving selects wording about the flags the user
// just passed, instead of telling them to run bind again.
func (b Binding) validate(saving bool) error {
	if !filepath.IsAbs(b.Kubeconfig) || strings.TrimSpace(b.Context) == "" || strings.ContainsAny(b.Kubeconfig+b.Context, "\r\n\x00") {
		return errors.New("binding requires an absolute kubeconfig path and a context")
	}
	cfg, err := clientcmd.LoadFromFile(b.Kubeconfig)
	if err != nil {
		if saving {
			return fmt.Errorf("cannot read kubeconfig %q; check the --kubeconfig path", b.Kubeconfig)
		}
		return fmt.Errorf("cannot read bound kubeconfig %q; check the file or run `mcp-runtime cluster bind` again", b.Kubeconfig)
	}
	ctx := cfg.Contexts[b.Context]
	if ctx == nil || cfg.Clusters[ctx.Cluster] == nil || cfg.Clusters[ctx.Cluster].Server == "" {
		if saving {
			return fmt.Errorf("context %q in %q has no configured cluster; check --context (list names with: kubectl --kubeconfig %s config get-contexts)", b.Context, b.Kubeconfig, b.Kubeconfig)
		}
		return fmt.Errorf("bound context %q has no configured cluster; run `mcp-runtime cluster bind` again", b.Context)
	}
	return nil
}

// Save validates and atomically replaces the saved target. The source kubeconfig
// and kubectl's current-context are never modified.
func Save(path, context string) (*Binding, error) {
	if strings.TrimSpace(path) == "" || strings.TrimSpace(context) == "" {
		return nil, errors.New("--kubeconfig and --context are required\nExample: mcp-runtime cluster bind --kubeconfig <path> --context <context>")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	b := &Binding{Kubeconfig: abs, Context: context}
	if err := b.validate(true); err != nil {
		return nil, err
	}
	dest, err := runtimeconfig.Path(fileName)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
		return nil, err
	}
	f, err := os.CreateTemp(filepath.Dir(dest), ".kube-binding-*")
	if err != nil {
		return nil, err
	}
	defer os.Remove(f.Name())
	data, err := json.MarshalIndent(b, "", "  ")
	if err == nil {
		_, err = f.Write(append(data, '\n'))
	}
	closeErr := f.Close()
	if err != nil {
		return nil, err
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if err := os.Rename(f.Name(), dest); err != nil {
		return nil, err
	}
	return b, nil
}

// Load returns nil when no target has been bound. It reads only the reference,
// so a stale binding can still be displayed and removed.
func Load() (*Binding, error) {
	path, err := runtimeconfig.Path(fileName)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path) // #nosec G304 -- fixed kube-binding.json filename in the user's CLI configuration directory.
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read Kubernetes binding: %w", err)
	}
	var b Binding
	if err := json.Unmarshal(data, &b); err != nil {
		return nil, errors.New("invalid Kubernetes binding; run `mcp-runtime cluster bind` or `mcp-runtime cluster unbind`")
	}
	return &b, nil
}

// Remove restores normal kubectl target selection for --use-kube commands.
func Remove() error {
	path, err := runtimeconfig.Path(fileName)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
