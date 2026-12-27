package runtimeapi

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"mcp-runtime/pkg/topology"
	"mime"
	"mime/multipart"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"mcp-runtime-api/internal/platformstack"
	"mcp-runtime/pkg/registrypush"
)

const (
	registryServiceName    = "registry"
	registryPushTempDirEnv = "MCP_REGISTRY_PUSH_TEMP_DIR"
)

const registryPushMaxBytes = 512 << 20

const (
	// registryPushMaxConcurrentEnv caps simultaneous image uploads. Each upload
	// is spooled to the pod's ephemeral storage, so the cap times
	// registryPushMaxBytes must stay under the emptyDir sizeLimit in
	// k8s/08-runtime-api.yaml.
	registryPushMaxConcurrentEnv     = "MCP_REGISTRY_PUSH_MAX_CONCURRENT"
	defaultRegistryPushMaxConcurrent = 4
)

// registryPushLimiter is a counting semaphore for in-flight uploads.
type registryPushLimiter chan struct{}

func newRegistryPushLimiter(n int) registryPushLimiter {
	return make(registryPushLimiter, n)
}

var (
	registryPushLimiterOnce sync.Once
	registryPushLimiterInst registryPushLimiter
)

// defaultRegistryPushLimiter returns the process-wide upload limiter. It is
// shared because RegistryPushService values are created per call site.
func defaultRegistryPushLimiter() registryPushLimiter {
	registryPushLimiterOnce.Do(func() {
		registryPushLimiterInst = newRegistryPushLimiter(registryPushMaxConcurrent())
	})
	return registryPushLimiterInst
}

func registryPushMaxConcurrent() int {
	raw := strings.TrimSpace(os.Getenv(registryPushMaxConcurrentEnv))
	if raw == "" {
		return defaultRegistryPushMaxConcurrent
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		log.Printf("registry push: ignoring invalid %s=%q; using %d", registryPushMaxConcurrentEnv, raw, defaultRegistryPushMaxConcurrent)
		return defaultRegistryPushMaxConcurrent
	}
	return n
}

// admitRegistryPush authorizes a push from its target and scope alone, so a
// denied caller never makes the pod spool an image, and then reserves an upload
// slot. The returned release func is idempotent and must run once the spooled
// archive has been removed.
func admitRegistryPush(p principal, target string, scope topology.Scope, lim registryPushLimiter) (func(), error) {
	forbidden := func(msg string) error {
		return &registryPushRequestError{status: http.StatusForbidden, message: msg}
	}
	// The target later names the skopeo destination inside a helper pod that
	// can hold the registry publisher credential: accept only a strict image
	// reference, whoever the caller is.
	if err := registrypush.ValidateTarget(target); err != nil {
		return nil, &registryPushRequestError{status: http.StatusBadRequest, message: err.Error()}
	}
	namespace, teamSlug, err := registryPushAuthContext(target, scope, p)
	if err != nil {
		return nil, forbidden(err.Error())
	}
	if err := ValidateDeployImage(target, namespace, teamSlug, p.Role); err != nil {
		return nil, forbidden(err.Error())
	}
	if p.Role != roleAdmin && namespace != "" && !principalCanPublishNamespace(p, namespace) {
		return nil, forbidden("forbidden namespace")
	}
	select {
	case lim <- struct{}{}:
	default:
		return nil, &registryPushRequestError{
			status:  http.StatusTooManyRequests,
			message: fmt.Sprintf("too many image uploads in progress (limit %d); retry shortly", cap(lim)),
		}
	}
	var once sync.Once
	return func() { once.Do(func() { <-lim }) }, nil
}

const (
	// registryPushUploadTimeoutEnv overrides how long the push route waits for
	// the multipart image upload. The service-wide 15s read/write timeouts
	// (svcboot) are far too short for a normal image over a laptop uplink.
	registryPushUploadTimeoutEnv     = "MCP_REGISTRY_PUSH_UPLOAD_TIMEOUT"
	defaultRegistryPushUploadTimeout = 20 * time.Minute
	// registryPushOperationTimeout bounds the in-cluster push after upload.
	registryPushOperationTimeout = 10 * time.Minute
)

// registryPushUploadTimeout returns the upload window for the push route.
func registryPushUploadTimeout() time.Duration {
	raw := strings.TrimSpace(os.Getenv(registryPushUploadTimeoutEnv))
	if raw == "" {
		return defaultRegistryPushUploadTimeout
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		log.Printf("registry push: ignoring invalid %s=%q; using %s", registryPushUploadTimeoutEnv, raw, defaultRegistryPushUploadTimeout)
		return defaultRegistryPushUploadTimeout
	}
	return d
}

// extendRegistryPushDeadlines lifts the server-wide read and write deadlines
// for this request only: the body may take up to upload to arrive, and the
// response may be written after the in-cluster push that follows it. Every
// other route keeps the svcboot defaults.
func extendRegistryPushDeadlines(w http.ResponseWriter, upload time.Duration) {
	now := time.Now()
	rc := http.NewResponseController(w)
	// Log ErrNotSupported too: it means a middleware writer hides the
	// connection and uploads stay capped at the server-wide read timeout.
	if err := rc.SetReadDeadline(now.Add(upload)); err != nil {
		log.Printf("registry push: extend read deadline: %v", err)
	}
	if err := rc.SetWriteDeadline(now.Add(upload + registryPushOperationTimeout)); err != nil {
		log.Printf("registry push: extend write deadline: %v", err)
	}
}

// registryPushRequestError carries the HTTP status for an upload failure so
// clients see why the body was rejected instead of a generic 400.
type registryPushRequestError struct {
	status  int
	message string
}

func (e *registryPushRequestError) Error() string { return e.message }

// classifyRegistryPushUploadError maps body read failures caused by the size
// limit or the upload deadline to actionable errors. It returns nil for other
// errors.
func classifyRegistryPushUploadError(err error, upload time.Duration) error {
	if err == nil {
		return nil
	}
	var maxBytes *http.MaxBytesError
	if errors.As(err, &maxBytes) {
		return &registryPushRequestError{
			status:  http.StatusRequestEntityTooLarge,
			message: fmt.Sprintf("image archive exceeds the %d MiB upload limit; reduce the image size", registryPushMaxBytes>>20),
		}
	}
	if errors.Is(err, os.ErrDeadlineExceeded) || isNetTimeout(err) {
		return &registryPushRequestError{
			status:  http.StatusRequestTimeout,
			message: fmt.Sprintf("image upload did not finish within %s; retry from a faster connection or raise %s on mcp-runtime-api", upload, registryPushUploadTimeoutEnv),
		}
	}
	return nil
}

func isNetTimeout(err error) bool {
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}

type registryPushRequest struct {
	Target  string
	Scope   topology.Scope
	TarPath string
}

// HandleRuntimeRegistryPush accepts a docker save tar and pushes it to the
// platform registry from inside the cluster.
func (s *RegistryPushService) HandleRuntimeRegistryPush(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("allow", "POST")
		writeAPIError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		return
	}
	p, ok := principalFromContext(r.Context())
	if !ok {
		writeAPIError(w, http.StatusUnauthorized, "unauthorized")
		return
	}
	if s.k8sClients == nil || s.k8sClients.Clientset == nil || s.k8sClients.Config == nil {
		writeAPIError(w, http.StatusServiceUnavailable, "kubernetes not available")
		return
	}
	clients := s.k8sClients

	uploadTimeout := registryPushUploadTimeout()
	extendRegistryPushDeadlines(w, uploadTimeout)
	r.Body = http.MaxBytesReader(w, r.Body, registryPushMaxBytes)
	var release func()
	defer func() {
		if release != nil {
			release()
		}
	}()
	req, err := readRegistryPushRequestAuthorized(r, uploadTimeout, func(target string, scope topology.Scope) error {
		var admitErr error
		release, admitErr = admitRegistryPush(p, target, scope, defaultRegistryPushLimiter())
		return admitErr
	})
	if err != nil {
		writeRegistryPushRequestError(w, err)
		return
	}
	defer os.Remove(req.TarPath)

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()

	helperNS := strings.TrimSpace(os.Getenv("MCP_REGISTRY_PUSH_HELPER_NAMESPACE"))
	if helperNS == "" {
		helperNS = platformstack.PlatformNamespace
	}
	helperNS, err = registrypush.ResolveHelperNamespace(ctx, clients.Clientset, helperNS)
	if err != nil {
		log.Printf("registry helper namespace resolution failed: %v", err)
		writeAPIError(w, http.StatusServiceUnavailable, "registry authentication configuration unavailable")
		return
	}
	if err := registrypush.EnsureHelperNamespace(ctx, clients.Clientset, helperNS); err != nil {
		log.Printf("registry helper namespace check failed: helper_ns=%q: %v", helperNS, err)
		writeAPIError(w, http.StatusServiceUnavailable, "registry helper namespace unavailable")
		return
	}

	transferToken, fetchURL, err := s.registerRegistryPushTransfer(ctx, req.TarPath, 15*time.Minute)
	if err != nil {
		log.Printf("registry push transfer registration failed: %v", err)
		writeAPIError(w, http.StatusInternalServerError, "failed to prepare image transfer")
		return
	}
	pushSucceeded := false
	defer func() {
		if !pushSucceeded {
			s.revokeRegistryPushTransfer(context.Background(), transferToken)
		}
	}()

	cfg := registryPushConfig(helperNS)
	cfg.TarFetchURL = fetchURL
	cfg.TarFetchToken = transferToken
	rewrittenTarget := registrypush.RewritePushTarget(req.Target, cfg.Hosts)
	if tarInfo, statErr := os.Stat(req.TarPath); statErr == nil {
		log.Printf("registry push: target=%q rewritten=%q scope=%q tar_bytes=%d helper_ns=%q", req.Target, rewrittenTarget, req.Scope, tarInfo.Size(), helperNS)
	} else {
		log.Printf("registry push: target=%q rewritten=%q scope=%q helper_ns=%q", req.Target, rewrittenTarget, req.Scope, helperNS)
	}

	// Upload parsing uses the request context; the in-cluster push should keep
	// running even if the client disconnects after the body is fully received.
	pushCtx, pushCancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	defer pushCancel()

	if err := registrypush.PushDockerArchive(pushCtx, clients.Clientset, clients.Config, req.TarPath, req.Target, cfg); err != nil {
		log.Printf("registry push failed: target=%q rewritten=%q: %v", req.Target, rewrittenTarget, err)
		writeAPIError(w, http.StatusInternalServerError, "registry push failed")
		return
	}
	pushSucceeded = true
	log.Printf("registry push succeeded: target=%q rewritten=%q", req.Target, rewrittenTarget)
	writeJSON(w, http.StatusOK, map[string]any{
		"success": true,
		"target":  req.Target,
	})
}

func writeRegistryPushRequestError(w http.ResponseWriter, err error) {
	var reqErr *registryPushRequestError
	if errors.As(err, &reqErr) {
		writeAPIError(w, reqErr.status, reqErr.message)
		return
	}
	writeAPIError(w, http.StatusBadRequest, err.Error())
}

func readRegistryPushRequest(r *http.Request) (registryPushRequest, error) {
	return readRegistryPushRequestWithTimeout(r, registryPushUploadTimeout())
}

func readRegistryPushRequestWithTimeout(r *http.Request, upload time.Duration) (registryPushRequest, error) {
	return readRegistryPushRequestAuthorized(r, upload, nil)
}

// readRegistryPushRequestAuthorized parses the push form. authorize, when set,
// runs once target and scope are known and before any image bytes are written
// to disk; its error aborts the read without consuming the archive.
func readRegistryPushRequestAuthorized(r *http.Request, upload time.Duration, authorize func(target string, scope topology.Scope) error) (out registryPushRequest, err error) {
	mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.HasPrefix(mediaType, "multipart/") {
		return registryPushRequest{}, fmt.Errorf("invalid multipart form")
	}
	boundary, ok := params["boundary"]
	if !ok || strings.TrimSpace(boundary) == "" {
		return registryPushRequest{}, fmt.Errorf("invalid multipart form")
	}

	reader := multipart.NewReader(r.Body, boundary)
	var tarFile *os.File
	defer func() {
		if err != nil && tarFile != nil {
			_ = tarFile.Close()
			_ = os.Remove(tarFile.Name())
		}
	}()

	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			if classified := classifyRegistryPushUploadError(err, upload); classified != nil {
				return registryPushRequest{}, classified
			}
			return registryPushRequest{}, fmt.Errorf("invalid multipart form")
		}

		name := strings.TrimSpace(part.FormName())
		switch name {
		case "target":
			if tarFile != nil {
				part.Close()
				return registryPushRequest{}, fmt.Errorf("target and scope must be provided before image_tar")
			}
			value, readErr := io.ReadAll(io.LimitReader(part, 4096))
			if readErr != nil {
				part.Close()
				return registryPushRequest{}, fmt.Errorf("invalid target field")
			}
			out.Target = strings.TrimSpace(string(value))
		case "scope":
			if tarFile != nil {
				part.Close()
				return registryPushRequest{}, fmt.Errorf("target and scope must be provided before image_tar")
			}
			value, readErr := io.ReadAll(io.LimitReader(part, 64))
			if readErr != nil {
				part.Close()
				return registryPushRequest{}, fmt.Errorf("invalid scope field")
			}
			out.Scope, err = topology.NormalizeScope(strings.TrimSpace(string(value)))
			if err != nil {
				part.Close()
				return registryPushRequest{}, err
			}
		case "image_tar":
			if tarFile != nil {
				part.Close()
				return registryPushRequest{}, fmt.Errorf("duplicate image upload")
			}
			if out.Target == "" {
				part.Close()
				return registryPushRequest{}, fmt.Errorf("target must be provided before image_tar")
			}
			if authorize != nil {
				if authErr := authorize(out.Target, out.Scope); authErr != nil {
					// Do not Close the part: multipart.Part.Close drains it, which
					// would read the whole denied archive off the wire.
					return registryPushRequest{}, authErr
				}
			}
			tarFile, err = os.CreateTemp(registryPushTempDir(), "mcp-registry-upload-*.tar")
			if err != nil {
				part.Close()
				return registryPushRequest{}, fmt.Errorf("failed to store uploaded image")
			}
			if _, copyErr := io.Copy(tarFile, part); copyErr != nil {
				part.Close()
				if classified := classifyRegistryPushUploadError(copyErr, upload); classified != nil {
					err = classified
					return registryPushRequest{}, classified
				}
				err = copyErr
				return registryPushRequest{}, fmt.Errorf("failed to store uploaded image")
			}
		}
		part.Close()
	}

	if out.Target == "" {
		return registryPushRequest{}, fmt.Errorf("target is required")
	}
	if tarFile == nil {
		return registryPushRequest{}, fmt.Errorf("image_tar is required")
	}
	if err := tarFile.Close(); err != nil {
		return registryPushRequest{}, fmt.Errorf("failed to store uploaded image")
	}
	out.TarPath = tarFile.Name()
	return out, nil
}

func registryPushAuthContext(target string, scope topology.Scope, p principal) (namespace, teamSlug string, err error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return "", "", fmt.Errorf("target is required")
	}
	repoPath, err := imageRepositoryPath(target)
	if err != nil {
		return "", "", err
	}

	if err := publishScopeEnabledError(scope); err != nil {
		return "", "", err
	}
	switch scope {
	case topology.ScopeOrg:
		if p.Role != roleAdmin && !sharedCatalogWritableForUsers() {
			return "", "", fmt.Errorf("org catalog writes are restricted to admins")
		}
		return defaultCatalogNamespaceForScope(topology.ScopeOrg), "", nil
	case "":
		prefix, _, found := strings.Cut(repoPath, "/")
		if !found || strings.TrimSpace(prefix) == "" {
			if p.Role == roleAdmin {
				return "", "", nil
			}
			return "", "", fmt.Errorf("tenant registry pushes require a team-scoped repository path")
		}
		if p.Role == roleAdmin {
			return "", prefix, nil
		}
		for _, team := range p.Teams {
			if prefix == strings.TrimSpace(team.Slug) || prefix == strings.TrimSpace(team.Namespace) {
				return strings.TrimSpace(team.Namespace), strings.TrimSpace(team.Slug), nil
			}
		}
		return "", "", fmt.Errorf("repository must be scoped to one of your teams (%s)", strings.Join(quoteStrings(principalRegistryScopes(p)), " or "))
	case topology.ScopeTenant:
		prefix, _, found := strings.Cut(repoPath, "/")
		if !found || strings.TrimSpace(prefix) == "" {
			return "", "", fmt.Errorf("tenant registry pushes require a team-scoped repository path")
		}
		if p.Role == roleAdmin {
			return "", prefix, nil
		}
		for _, team := range p.Teams {
			if prefix == strings.TrimSpace(team.Slug) || prefix == strings.TrimSpace(team.Namespace) {
				return strings.TrimSpace(team.Namespace), strings.TrimSpace(team.Slug), nil
			}
		}
		return "", "", fmt.Errorf("repository must be scoped to one of your teams (%s)", strings.Join(quoteStrings(principalRegistryScopes(p)), " or "))
	default:
		return "", "", fmt.Errorf("scope %q is invalid", scope)
	}
}

func imageRepositoryPath(image string) (string, error) {
	image = strings.TrimSpace(image)
	if image == "" {
		return "", fmt.Errorf("target is required")
	}
	if idx := strings.LastIndex(image, "@"); idx > 0 {
		image = image[:idx]
	}
	if idx := strings.LastIndex(image, ":"); idx > 0 {
		suffix := image[idx+1:]
		if !strings.Contains(suffix, "/") {
			image = image[:idx]
		}
	}
	parts := strings.Split(image, "/")
	if len(parts) < 2 {
		return "", fmt.Errorf("target must include a registry/repository path")
	}
	if !imageReferenceHasRegistry(image) {
		return "", fmt.Errorf("target must include a registry host")
	}
	return strings.Join(parts[1:], "/"), nil
}

func principalRegistryScopes(p principal) []string {
	scopes := make([]string, 0, len(p.Teams)*2)
	for _, team := range p.Teams {
		if slug := strings.TrimSpace(team.Slug); slug != "" {
			scopes = append(scopes, slug)
		}
		if ns := strings.TrimSpace(team.Namespace); ns != "" {
			scopes = append(scopes, ns)
		}
	}
	return dedupeNonEmptyStrings(scopes)
}

func registryPushConfig(helperNamespace string) registrypush.Config {
	port := registrypush.ParsePortOrDefault(os.Getenv("MCP_REGISTRY_PORT"), registryPort)
	return registrypush.Config{
		HelperNamespace: helperNamespace,
		SkopeoImage:     strings.TrimSpace(os.Getenv("MCP_SKOPEO_IMAGE")),
		HelperTimeout:   5 * time.Minute,
		Hosts: registrypush.Hosts{
			InternalHostnames: registryPushInternalHostnames(),
			ServiceName:       registryServiceName,
			ServiceNamespace:  registryNamespace,
			ServicePort:       port,
		},
	}
}

func registryPushInternalHostnames() []string {
	hosts := []string{
		strings.TrimSpace(os.Getenv("MCP_REGISTRY_ENDPOINT")),
		strings.TrimSpace(os.Getenv("MCP_REGISTRY_INGRESS_HOST")),
		strings.TrimSpace(os.Getenv("MCP_REGISTRY_HOST")),
	}
	if host := registryPullSecretHost(); host != "" {
		hosts = append(hosts, host)
	}
	if host := topology.ResolveRegistryHost(); host != "" && host != topology.DefaultRegistryHost {
		hosts = append(hosts, host)
	}
	seen := map[string]struct{}{}
	out := make([]string, 0, len(hosts))
	for _, host := range hosts {
		host = strings.TrimSpace(host)
		if host == "" {
			continue
		}
		if _, ok := seen[host]; ok {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, host)
	}
	return out
}

func registryPushTempDir() string {
	return strings.TrimSpace(os.Getenv(registryPushTempDirEnv))
}
