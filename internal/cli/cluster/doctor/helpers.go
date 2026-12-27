package doctor

import (
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/kubeerr"
	"mcp-runtime/pkg/topology"
)

// doctorResourcePollInterval is how often doctor waits re-read a resource.
const doctorResourcePollInterval = 2 * time.Second

func waitForDoctorResource(kubectl core.KubectlRunner, resource, name, namespace string, timeout time.Duration) error {
	return waitForDoctorResourceEvery(kubectl, resource, name, namespace, timeout, doctorResourcePollInterval)
}

func waitForDoctorResourceEvery(kubectl core.KubectlRunner, resource, name, namespace string, timeout, interval time.Duration) error {
	timeoutTimer := time.NewTimer(timeout)
	defer timeoutTimer.Stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	var lastErr error
	for {
		if _, err := readKubectlOutput(kubectl, []string{"get", resource, name, "-n", namespace, "-o", "jsonpath={.metadata.name}"}); err == nil {
			return nil
		} else {
			lastErr = err
		}
		select {
		case <-timeoutTimer.C:
			if lastErr != nil {
				return lastErr
			}
			return core.NewWithBase(core.ErrDoctorResourceNotFoundBeforeTimeout, fmt.Sprintf("%s/%s not found before timeout", resource, name))
		case <-ticker.C:
		}
	}
}

// waitForDoctorSmokeRoute waits for the route the operator publishes for the
// smoke MCPServer and returns its kind. The operator creates either a plain
// Ingress or, for gateway servers with adapter certificates, a Traefik
// IngressRoute and no Ingress; with the central gateway on it creates neither
// and writes a labelled central IngressRoute in the platform namespace. All
// are read on every poll, Ingress first, so a route that already exists is
// accepted at once instead of after the whole Ingress timeout. The windows are
// unchanged: an Ingress has ingressTimeout to appear and an IngressRoute
// (per-server or central) has ingressTimeout plus routeTimeout. On failure it
// returns the last error of each read; a central route that belongs to another
// server UID is never accepted and is reported as the route error.
func waitForDoctorSmokeRoute(kubectl core.KubectlRunner, name, namespace string, ingressTimeout, routeTimeout, interval time.Duration) (string, error, error) {
	const routeResource = "ingressroute.traefik.io"
	timeoutTimer := time.NewTimer(ingressTimeout)
	defer timeoutTimer.Stop()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	jsonpath := "jsonpath={.metadata.name}"
	var ingressErr, routeErr error
	// readRoute reports the kind of IngressRoute that serves the server.
	readRoute := func() string {
		_, err := readKubectlOutput(kubectl, []string{"get", routeResource, name, "-n", namespace, "-o", jsonpath})
		if err == nil {
			return "IngressRoute"
		}
		routeErr = err
		central, err := findDoctorCentralRoute(kubectl, namespace, name)
		if err != nil {
			routeErr = err
		}
		if central != nil {
			return "central IngressRoute"
		}
		return ""
	}
	for waiting := true; waiting; {
		_, ingressErr = readKubectlOutput(kubectl, []string{"get", "ingress", name, "-n", namespace, "-o", jsonpath})
		if ingressErr == nil {
			return "ingress", nil, nil
		}
		if kind := readRoute(); kind != "" {
			return kind, ingressErr, nil
		}
		select {
		case <-timeoutTimer.C:
			waiting = false
		case <-ticker.C:
		}
	}
	routeTimer := time.NewTimer(routeTimeout)
	defer routeTimer.Stop()
	for {
		if kind := readRoute(); kind != "" {
			return kind, ingressErr, nil
		}
		select {
		case <-routeTimer.C:
			return "", ingressErr, routeErr
		case <-ticker.C:
		}
	}
}

func waitForDoctorDeploymentReady(kubectl core.KubectlRunner, name, namespace string, timeout time.Duration) error {
	cmd, err := kubectl.CommandArgs([]string{"rollout", "status", "deployment/" + name, "-n", namespace, "--timeout=" + timeout.String()})
	if err != nil {
		return err
	}
	out, runErr := cmd.CombinedOutput()
	if runErr == nil {
		return nil
	}
	detail := strings.TrimSpace(string(out))
	if detail == "" {
		return runErr
	}
	return core.WrapWithBase(core.ErrDoctorDeploymentRolloutFailed, runErr, fmt.Sprintf("%v: %s", runErr, detail))
}

func waitForDoctorPodsScheduled(kubectl core.KubectlRunner, name, namespace string, timeout time.Duration) error {
	timeoutTimer := time.NewTimer(timeout)
	defer timeoutTimer.Stop()
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()

	for {
		out, err := readKubectlOutput(kubectl, []string{"get", "pods", "-n", namespace, "-l", "app=" + name, "-o", "jsonpath={.items[0].spec.nodeName}"})
		if err == nil && strings.TrimSpace(out) != "" {
			return nil
		}
		select {
		case <-timeoutTimer.C:
			return core.NewWithBase(core.ErrDoctorPodsNotScheduledBeforeTimeout, fmt.Sprintf("no scheduled pod found for deployment %s before timeout", name))
		case <-ticker.C:
		}
	}
}

func hasHTTP200Status(body string) bool {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "HTTP/") {
			continue
		}
		fields := strings.Fields(line)
		return len(fields) >= 2 && fields[1] == "200"
	}
	return false
}

func readKubectlOutput(kubectl core.KubectlRunner, args []string) (string, error) {
	cmd, err := kubectl.CommandArgs(args)
	if err != nil {
		return "", err
	}
	return runKubectlOutput(cmd)
}

// runKubectlOutput returns kubectl's diagnostic text with its process error,
// so callers do not reduce useful API/RBAC errors to the generic "exit status 1".
func runKubectlOutput(cmd core.Command) (string, error) {
	out, err := runKubectlBytes(cmd)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func runKubectlBytes(cmd core.Command) ([]byte, error) {
	out, execErr := cmd.Output()
	if execErr != nil {
		diagnostic := out
		var exitErr *exec.ExitError
		if errors.As(execErr, &exitErr) && len(exitErr.Stderr) > 0 {
			diagnostic = exitErr.Stderr
		}
		detail := kubeerr.CommandDetail(string(diagnostic), execErr)
		return nil, kubectlOutputError{detail: detail, cause: execErr}
	}
	return out, nil
}

type kubectlOutputError struct {
	detail string
	cause  error
}

func (e kubectlOutputError) Error() string { return e.detail }
func (e kubectlOutputError) Unwrap() error { return e.cause }

func kubectlResultDetail(err error, fallback string) string {
	if err != nil {
		return err.Error()
	}
	return fallback
}

func decodeBase64(value string) (string, error) {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "", nil
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		return "", core.WrapWithBase(core.ErrDoctorDecodeBase64Failed, err, fmt.Sprintf("decode base64 value: %v", err))
	}
	return string(decoded), nil
}

func splitCommaTrim(value string) []string {
	return splitSepTrim(value, ",")
}

func splitSepTrim(value, sep string) []string {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	parts := strings.Split(value, sep)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func firstNonEmpty(values []string, fallback string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return fallback
}

// doctorClusterDomain returns the Kubernetes cluster DNS domain used by
// in-cluster service probes. Kubernetes defaults this to cluster.local, but
// distributions and operators can be installed with a different domain.
func doctorClusterDomain() string {
	domain := strings.TrimSpace(os.Getenv("MCP_CLUSTER_DOMAIN"))
	if domain == "" {
		return "cluster.local"
	}
	return strings.Trim(strings.TrimSuffix(domain, "."), ".")
}

func doctorServiceDNS(service, namespace string) string {
	return fmt.Sprintf("%s.%s.svc.%s", service, namespace, doctorClusterDomain())
}

func filterNonEmptyLines(value string) []string {
	raw := strings.Split(value, "\n")
	out := make([]string, 0, len(raw))
	for _, line := range raw {
		line = strings.TrimSpace(line)
		if line != "" {
			out = append(out, line)
		}
	}
	return out
}

func parseDoctorServicePorts(value string) []doctorServicePort {
	entries := strings.FieldsFunc(value, func(r rune) bool {
		return r == '\n' || r == ','
	})
	ports := make([]doctorServicePort, 0, len(entries))
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		parts := strings.Split(entry, ":")
		switch len(parts) {
		case 2:
			port, err := strconv.Atoi(strings.TrimSpace(parts[0]))
			if err != nil {
				continue
			}
			ports = append(ports, doctorServicePort{
				Port:     port,
				NodePort: strings.TrimSpace(parts[1]),
			})
		case 3:
			port, err := strconv.Atoi(strings.TrimSpace(parts[1]))
			if err != nil {
				continue
			}
			ports = append(ports, doctorServicePort{
				Name:     strings.TrimSpace(parts[0]),
				Port:     port,
				NodePort: strings.TrimSpace(parts[2]),
			})
		}
	}
	return ports
}

func findTraefikWebPort(value string) (doctorServicePort, bool) {
	ports := parseDoctorServicePorts(value)
	for _, port := range ports {
		if port.Name == "web" && port.Port > 0 {
			return port, true
		}
	}
	for _, port := range ports {
		if port.Port == doctorTraefikWebPort || port.Port == doctorK3sTraefikWebPort {
			return port, true
		}
	}
	return doctorServicePort{}, false
}

func doctorNormalizePath(value string) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" {
		return "/"
	}
	if !strings.HasPrefix(trimmed, "/") {
		return "/" + trimmed
	}
	return trimmed
}

func resolveDoctorSmokeImage(kubectl core.KubectlRunner, preferredNamespace string) (string, string) {
	target := resolveDoctorSmokeTarget(kubectl, preferredNamespace)
	return target.Image, target.Source
}

func resolveDoctorSmokeTarget(kubectl core.KubectlRunner, preferredNamespace string) doctorSmokeTarget {
	if image := strings.TrimSpace(os.Getenv("MCP_DOCTOR_SMOKE_IMAGE")); image != "" {
		return doctorSmokeTarget{Image: image, Port: topology.MCPServerPort, Source: "MCP_DOCTOR_SMOKE_IMAGE", WaitForReady: false}
	}
	configName := topology.SharedConfigName
	if image, err := readKubectlOutput(kubectl, []string{"get", "configmap", configName, "-n", componentNamespace("platform-api"), "-o", "jsonpath={.data.MCP_DOCTOR_SMOKE_IMAGE}"}); err == nil && strings.TrimSpace(image) != "" {
		return doctorSmokeTarget{Image: strings.TrimSpace(image), Port: topology.MCPServerPort, Source: configName + "/MCP_DOCTOR_SMOKE_IMAGE", WaitForReady: true}
	}
	mcpServerNames, haveMCPServerNames := readDoctorMCPServerNames(kubectl, preferredNamespace)
	out, err := readKubectlOutput(kubectl, []string{"get", "deploy", "-n", preferredNamespace, "-o", "jsonpath={range .items[*]}{.metadata.name}|{.status.readyReplicas}|{.spec.template.spec.containers[0].image}|{.spec.template.spec.containers[0].ports[0].containerPort}{\"\\n\"}{end}"})
	if err == nil {
		for _, line := range filterNonEmptyLines(out) {
			parts := strings.SplitN(line, "|", 4)
			if len(parts) < 3 {
				continue
			}
			name := strings.TrimSpace(parts[0])
			ready := strings.TrimSpace(parts[1])
			image := strings.TrimSpace(parts[2])
			if name == "" || strings.HasPrefix(name, "doctor-smoke-") || ready == "" || ready == "0" || image == "" {
				continue
			}
			if haveMCPServerNames && !mcpServerNames[name] {
				continue
			}
			port := int32(topology.MCPServerPort)
			if len(parts) == 4 {
				if parsed, parseErr := strconv.ParseInt(strings.TrimSpace(parts[3]), 10, 32); parseErr == nil && parsed > 0 && parsed <= 65535 {
					port = int32(parsed)
				}
			}
			return doctorSmokeTarget{
				Image:        image,
				Port:         port,
				Source:       fmt.Sprintf("ready deployment %s/%s", preferredNamespace, name),
				WaitForReady: true,
			}
		}
	}
	return doctorSmokeTarget{
		Image:        "registry.k8s.io/pause:3.9",
		Port:         topology.MCPServerPort,
		Source:       "fallback image registry.k8s.io/pause:3.9",
		WaitForReady: false,
	}
}

func readDoctorMCPServerNames(kubectl core.KubectlRunner, namespace string) (map[string]bool, bool) {
	out, err := readKubectlOutput(kubectl, []string{"get", "mcpservers", "-n", namespace, "-o", "jsonpath={range .items[*]}{.metadata.name}{\"\\n\"}{end}"})
	if err != nil {
		return nil, false
	}
	names := map[string]bool{}
	for _, line := range filterNonEmptyLines(out) {
		name := strings.TrimSpace(line)
		if name != "" {
			names[name] = true
		}
	}
	return names, true
}

// PrintDoctorReport emits a human-readable report using the standard printer.
func PrintDoctorReport(r DoctorReport) {
	core.Section("Cluster Diagnostics (installed platform)")
	core.Info(fmt.Sprintf("Distribution: %s", r.Distribution))
	for _, c := range r.Checks {
		printDoctorCheckResult(c)
	}
	printDoctorReportFooter(r)
}

func printDoctorCheckProgress(event DoctorCheckProgressEvent) func(DoctorCheck) {
	core.Info(doctorCheckProgressMessage(event))
	return func(c DoctorCheck) {
		printDoctorCheckResult(c)
	}
}

func doctorCheckProgressMessage(event DoctorCheckProgressEvent) string {
	prefix := "Checking"
	if event.Total > 0 {
		prefix = fmt.Sprintf("Checking %d/%d", event.Index, event.Total)
	}
	if event.Detail == "" {
		return fmt.Sprintf("%s %s", prefix, event.Name)
	}
	return fmt.Sprintf("%s %s — %s", prefix, event.Name, event.Detail)
}

func printDoctorCheckResult(c DoctorCheck) {
	if c.OK {
		core.Success(doctorCheckMessage(c))
		return
	}
	core.Error(doctorCheckMessage(c))
	if c.Remedy != "" {
		core.Info("  Remedy: " + c.Remedy)
	}
}

func doctorCheckMessage(c DoctorCheck) string {
	if c.Duration <= 0 {
		return fmt.Sprintf("%s — %s", c.Name, c.Detail)
	}
	return fmt.Sprintf("%s — %s (%s)", c.Name, c.Detail, formatDoctorDuration(c.Duration))
}

func formatDoctorDuration(d time.Duration) string {
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// doctorSlowestChecksLimit caps how many checks the timing summary names.
const doctorSlowestChecksLimit = 5

// doctorTimingSummary reports the time spent in checks and names the slowest
// ones, so a slow run can be explained from its output alone. It returns ""
// when no check was timed.
func doctorTimingSummary(r DoctorReport) string {
	var total time.Duration
	timed := make([]DoctorCheck, 0, len(r.Checks))
	for _, c := range r.Checks {
		if c.Duration > 0 {
			total += c.Duration
			timed = append(timed, c)
		}
	}
	if len(timed) == 0 {
		return ""
	}
	sort.SliceStable(timed, func(i, j int) bool { return timed[i].Duration > timed[j].Duration })
	if len(timed) > doctorSlowestChecksLimit {
		timed = timed[:doctorSlowestChecksLimit]
	}
	slowest := make([]string, 0, len(timed))
	for _, c := range timed {
		slowest = append(slowest, fmt.Sprintf("%s (%s)", c.Name, formatDoctorDuration(c.Duration)))
	}
	return fmt.Sprintf("%d checks took %s; slowest: %s", len(r.Checks), formatDoctorDuration(total), strings.Join(slowest, ", "))
}

func printDoctorReportFooter(r DoctorReport) {
	if summary := doctorTimingSummary(r); summary != "" {
		core.Info(summary)
	}
	if !r.AllOK() {
		core.Info("")
		core.Info(doctorFailureSummary(r))
		core.Info("See each failing check above for details.")
		core.Info("Full remediation steps per distribution are in docs/cluster-readiness.md.")
		if reportHasRegistryOrPullFailure(r) {
			core.Info(remediationHint(r.Distribution))
			core.Info("These mirror steps apply to HTTP registry installs. HTTPS installs pull from the registry ingress host and expose no NodePort.")
		}
	}
}

// doctorFailureSummary reports how many of the checks that ran failed, and which.
func doctorFailureSummary(r DoctorReport) string {
	var failed []string
	for _, c := range r.Checks {
		if !c.OK {
			failed = append(failed, c.Name)
		}
	}
	return fmt.Sprintf("%d of %d checks failed: %s", len(failed), len(r.Checks), strings.Join(failed, ", "))
}

func reportHasRegistryOrPullFailure(r DoctorReport) bool {
	for _, check := range r.Checks {
		if check.OK {
			continue
		}
		switch check.Name {
		case "registry Service",
			"registry reachability (in-cluster)",
			"MCPServer registry image refs",
			"MCPServer imagePullSecrets",
			"server namespace imagePullSecrets",
			"server namespace image pull smoke",
			"registry HTTP pull mismatch",
			"registry image pull diagnostics":
			return true
		}
	}
	return false
}

func remediationHint(d Distribution) string {
	switch d {
	case DistroK3s:
		return "k3s: write /etc/rancher/k3s/registries.yaml mapping registry.local -> http://127.0.0.1:<NodePort>, add 127.0.0.1 registry.local to /etc/hosts, then `systemctl restart k3s`."
	case DistroKind:
		return "kind: recreate the cluster with containerdConfigPatches for the mirror and extraPortMappings for the NodePort, or use `kind load docker-image`."
	case DistroMinikube:
		return "minikube: start with `--insecure-registry=registry.local`, enable the ingress addon, and map registry.local in /etc/hosts to $(minikube ip)."
	case DistroDockerDesktop:
		return "Docker Desktop: add \"insecure-registries\": [\"registry.local\"] in Docker Engine settings and add 127.0.0.1 registry.local to /etc/hosts."
	default:
		return "generic k8s: edit /etc/containerd/config.toml on each node to add a mirror for registry.local -> http://<reachable>:<NodePort>, map /etc/hosts, and `systemctl restart containerd`."
	}
}
