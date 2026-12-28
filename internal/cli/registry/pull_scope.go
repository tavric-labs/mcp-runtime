package registry

import (
	"context"
	"fmt"
	"sort"
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/platformapi"
	"mcp-runtime/pkg/registryauth"
	"mcp-runtime/pkg/topology"
)

// pullScopeAnnotation records the repositories a namespace's node pull
// credential may read (sorted, comma-separated). A Secret without it holds a
// credential from an earlier release whose scope is unknown.
const pullScopeAnnotation = "mcpruntime.org/registry-credential-repositories"

// pullScopeCredentialAnnotation names the credential the recorded scope
// describes. Other writers (runtime-api reissuing near expiry) replace the
// credential and its id but keep unrelated annotations; a scope recorded for
// a different credential is treated as unknown.
const pullScopeCredentialAnnotation = "mcpruntime.org/registry-credential-repositories-for" // #nosec G101 -- Kubernetes annotation name, not credential material.

const nativeRealmSuffix = "/api/v1/registry/token"

// PullScopeOptions controls how an unrecorded credential scope is read.
type PullScopeOptions struct {
	// UnrecordedCoversWorkloads treats a credential without a recorded scope
	// as covering the repositories the namespace's workloads run now. Update
	// sets it: it only moves existing workloads to new tags. Setup leaves it
	// unset, because a workload created by a failed earlier run may never
	// have been pullable.
	UnrecordedCoversWorkloads bool
}

// PullScopeGap is a namespace whose node pull credential does not cover
// repositories it is about to pull from the bundled registry.
type PullScopeGap struct {
	Namespace string
	// Missing lists the uncovered repositories, sorted.
	Missing []string

	repositories []string
}

// pullScopeState is what one read of the cluster says about pull scopes.
type pullScopeState struct {
	gaps  []PullScopeGap
	hosts []string
	realm string
}

// PullScopeGaps reports, without changing anything, the namespaces whose pull
// credential does not cover the bundled-registry repositories of the given
// images. required maps a namespace to the images its workloads are about to
// run; images served elsewhere are ignored. It reports nothing when native
// registry authentication is not active.
//
// Only explicitly listed repositories are compared. The broker also grants a
// namespace its own repository prefixes, which matter for team and catalog
// namespaces; callers pass platform namespaces, whose images have no prefix.
func PullScopeGaps(ctx context.Context, cs kubernetes.Interface, required map[string][]string, opts PullScopeOptions) ([]PullScopeGap, error) {
	state, err := readPullScopeState(ctx, cs, required, opts)
	if err != nil {
		return nil, err
	}
	return state.gaps, nil
}

// EnsurePullScope widens namespace pull credentials before a release rolls an
// image from a repository they do not cover (#1098). For every gap it issues
// one credential scoped to the repositories the namespace's workloads run now,
// the required ones and the shared platform repositories, using the
// administrator key and token realm the cluster already holds. It returns the
// gaps it closed and prints nothing, so callers own their output format.
//
// It never changes the registry or turns authentication off, and it issues
// nothing when authentication is not active or the recorded scope already
// covers the images: credential creation is not idempotent.
func EnsurePullScope(ctx context.Context, cs kubernetes.Interface, required map[string][]string, opts PullScopeOptions) ([]PullScopeGap, error) {
	return ensurePullScope(ctx, cs, func() (registryCredentialCreator, error) { return clusterRegistryAdminClient(ctx, cs) }, required, opts)
}

func ensurePullScope(ctx context.Context, cs kubernetes.Interface, newAPI func() (registryCredentialCreator, error), required map[string][]string, opts PullScopeOptions) ([]PullScopeGap, error) {
	state, err := readPullScopeState(ctx, cs, required, opts)
	if err != nil || len(state.gaps) == 0 {
		return nil, err
	}
	api, err := newAPI()
	if err == nil {
		err = api.CheckRegistryAdmin(ctx)
	}
	if err != nil {
		return nil, pullScopeRotationError(state.gaps[0], state.realm, err)
	}
	for i, gap := range state.gaps {
		scope := registryauth.PullScope{Namespace: gap.Namespace, Repositories: gap.repositories}
		credential, err := api.CreateRegistryPullCredential(ctx, scope)
		if err != nil {
			return state.gaps[:i], pullScopeRotationError(gap, state.realm, err)
		}
		if err := installRegistryPullCredential(ctx, cs, gap.Namespace, state.hosts, credential, scope.Repositories, nil); err != nil {
			return state.gaps[:i], pullScopeRotationError(gap, state.realm, fmt.Errorf("install pull credential: %w", err))
		}
	}
	return state.gaps, nil
}

func pullScopeRotationError(gap PullScopeGap, realm string, cause error) error {
	if realm == "" {
		realm = "https://<platform host>" + nativeRealmSuffix
	}
	return fmt.Errorf("the %s registry pull credential does not cover %s and could not be widened: %w. As a platform administrator run `mcp-runtime registry enable-auth --realm %s --pull-namespace %s` (add --allow-bundled-broker when platform-api is served by this registry), then retry",
		gap.Namespace, strings.Join(gap.Missing, ", "), cause, realm, gap.Namespace)
}

func readPullScopeState(ctx context.Context, cs kubernetes.Interface, required map[string][]string, opts PullScopeOptions) (pullScopeState, error) {
	var state pullScopeState
	active, err := NativeAuthActive(ctx, cs)
	if apierrors.IsNotFound(err) || (err == nil && !active) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	service, err := cs.CoreV1().Services(core.NamespaceRegistry).Get(ctx, core.RegistryServiceName, metav1.GetOptions{})
	if err != nil {
		return state, err
	}
	ingress, err := cs.NetworkingV1().Ingresses(core.NamespaceRegistry).Get(ctx, core.RegistryServiceName, metav1.GetOptions{})
	if err != nil {
		return state, err
	}
	state.hosts = nativeRegistryHosts(service.Spec.ClusterIP, ingress.Spec.Rules)

	namespaces := make([]string, 0, len(required))
	for namespace := range required {
		namespaces = append(namespaces, namespace)
	}
	sort.Strings(namespaces)
	for _, namespace := range namespaces {
		if !runtimeManagedNamespace(namespace) {
			continue
		}
		wanted := map[string]bool{}
		for _, image := range required[namespace] {
			if repo, ok := bundledImageRepository(image, state.hosts); ok {
				wanted[repo] = true
			}
		}
		if len(wanted) == 0 {
			continue
		}
		if _, err := cs.CoreV1().Namespaces().Get(ctx, namespace, metav1.GetOptions{}); apierrors.IsNotFound(err) {
			continue
		} else if err != nil {
			return state, err
		}
		// covered is what the installed credential may read; recorded says
		// whether that is known.
		covered := map[string]bool{}
		recorded := false
		secret, err := cs.CoreV1().Secrets(namespace).Get(ctx, nativePullSecret, metav1.GetOptions{})
		installed := err == nil
		if err != nil && !apierrors.IsNotFound(err) {
			return state, err
		}
		if installed {
			var value string
			value, recorded = secret.Annotations[pullScopeAnnotation]
			if id := secret.Annotations[pullScopeCredentialAnnotation]; id == "" || id != secret.Annotations["mcpruntime.org/registry-credential-id"] {
				recorded = false
			}
			if recorded {
				for _, repo := range strings.Split(value, ",") {
					if repo = strings.TrimSpace(repo); repo != "" {
						covered[repo] = true
					}
				}
			}
		}
		if recorded && len(missingRepositories(wanted, covered)) == 0 {
			continue
		}
		running, err := registryNamespaceRepositories(ctx, cs, namespace, state.hosts)
		if err != nil {
			return state, err
		}
		running = append(running, registryauth.SharedPullRepositories()...)
		if installed && !recorded && opts.UnrecordedCoversWorkloads {
			for _, repo := range running {
				covered[repo] = true
			}
		}
		missing := missingRepositories(wanted, covered)
		if len(missing) == 0 {
			continue
		}
		// The new credential keeps everything the old one is known to read.
		for repo := range covered {
			wanted[repo] = true
		}
		for _, repo := range running {
			wanted[repo] = true
		}
		state.gaps = append(state.gaps, PullScopeGap{Namespace: namespace, Missing: missing, repositories: missingRepositories(wanted, nil)})
	}
	if len(state.gaps) > 0 {
		state.realm = clusterRegistryRealm(ctx, cs)
	}
	return state, nil
}

// missingRepositories returns the wanted repositories not in covered, sorted.
func missingRepositories(wanted, covered map[string]bool) []string {
	var missing []string
	for repo := range wanted {
		if !covered[repo] {
			missing = append(missing, repo)
		}
	}
	sort.Strings(missing)
	return missing
}

// runtimeManagedNamespace reports whether native registry authentication
// provisions a node pull credential in the namespace.
func runtimeManagedNamespace(name string) bool {
	return strings.HasPrefix(name, "mcp-team-") || strings.HasPrefix(name, "mcp-servers-") || name == topology.PlatformNamespace || name == topology.OperatorNamespace || name == topology.ObservabilityNamespace || name == topology.LogCollectorNamespace
}

// nativeRegistryHosts lists the image hosts that address the bundled registry.
func nativeRegistryHosts(clusterIP string, rules []networkingv1.IngressRule) []string {
	hosts := []string{fmt.Sprintf("registry.registry.svc.%s:5000", nativeClusterDomain()), "registry.registry.svc:5000", "registry.registry:5000"}
	if clusterIP != "" {
		hosts = append(hosts, clusterIP+":5000")
	}
	for _, rule := range rules {
		if rule.Host != "" {
			hosts = append(hosts, rule.Host)
		}
	}
	return hosts
}

// bundledImageRepository returns the repository of an image served by one of
// the bundled registry hosts.
func bundledImageRepository(image string, hosts []string) (string, bool) {
	image = strings.SplitN(strings.TrimSpace(image), "@", 2)[0]
	host, repo, ok := strings.Cut(image, "/")
	if !ok {
		return "", false
	}
	for _, allowed := range hosts {
		if host == allowed {
			if i := strings.LastIndex(repo, ":"); i >= 0 {
				repo = repo[:i]
			}
			return repo, repo != ""
		}
	}
	return "", false
}

// clusterRegistryRealm reads the token realm activation configured on the
// broker, or "" when it cannot be read.
func clusterRegistryRealm(ctx context.Context, cs kubernetes.Interface) string {
	deployment, err := cs.AppsV1().Deployments(topology.PlatformNamespace).Get(ctx, "mcp-platform-api", metav1.GetOptions{})
	if err != nil {
		return ""
	}
	for _, container := range deployment.Spec.Template.Spec.Containers {
		for _, env := range container.Env {
			if env.Name == "REGISTRY_TOKEN_REALM" && strings.TrimSpace(env.Value) != "" {
				return strings.TrimSpace(env.Value)
			}
		}
	}
	return ""
}

// clusterRegistryAdminClient builds a platform API client from the token
// realm on the broker Deployment and the administrator key in its owner
// Secret, the same cluster-held key setup activates authentication with.
func clusterRegistryAdminClient(ctx context.Context, cs kubernetes.Interface) (registryCredentialCreator, error) {
	realm := clusterRegistryRealm(ctx, cs)
	if err := validateNativeRealm(realm, false); err != nil {
		return nil, fmt.Errorf("read the registry token realm from the platform-api Deployment: %w", err)
	}
	namespace, name, ok := topology.CredentialPlacement("ADMIN_API_KEYS")
	if !ok {
		return nil, fmt.Errorf("credential %q has no owner", "ADMIN_API_KEYS")
	}
	secret, err := cs.CoreV1().Secrets(namespace).Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return nil, fmt.Errorf("read platform administrator keys: %w", err)
	}
	key := ""
	for _, part := range strings.Split(string(secret.Data["ADMIN_API_KEYS"]), ",") {
		if key = strings.TrimSpace(part); key != "" {
			break
		}
	}
	if key == "" {
		return nil, fmt.Errorf("platform administrator keys are empty in %s/%s", namespace, name)
	}
	return platformapi.NewPlatformClientWithAPIKey(strings.TrimSuffix(realm, nativeRealmSuffix), key)
}
