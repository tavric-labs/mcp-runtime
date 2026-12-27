package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"mcp-runtime/internal/cli/core"
	"mcp-runtime/internal/cli/platformapi"
)

const (
	apiLogsDefaultLimit = 100
	apiLogsMaxLimit     = 500
	apiLogsMaxWindow    = 24 * time.Hour
)

type serverLogsRequest struct {
	Name          string
	Namespace     string
	Follow        bool
	Previous      bool
	Tail          int
	TailChanged   bool
	Since         string
	SinceChanged  bool
	Start         string
	StartChanged  bool
	End           string
	EndChanged    bool
	Limit         int
	LimitChanged  bool
	Output        string
	OutputChanged bool
}

func (m *ServerManager) handleServerLogs(req serverLogsRequest) error {
	if m.useKube {
		return m.viewServerLogsKube(req)
	}
	return m.viewServerLogsAPI(req)
}

func (m *ServerManager) viewServerLogsKube(req serverLogsRequest) error {
	if req.StartChanged || req.EndChanged || req.LimitChanged || req.OutputChanged {
		return core.NewWithBase(nil, "direct Kubernetes logs do not accept --start, --end, --limit, or --output; omit those flags or drop --use-kube to use the platform API")
	}
	return m.ViewServerLogs(req.Name, req.Namespace, req.Follow, req.Previous, req.Tail, req.Since)
}

func (m *ServerManager) viewServerLogsAPI(req serverLogsRequest) error {
	if req.Follow {
		return core.NewWithBase(nil, "platform API logs are a bounded snapshot; --follow is not supported. Omit --follow, or use --use-kube for kubectl follow")
	}
	if req.Previous {
		return core.NewWithBase(nil, "platform API logs cannot select a previous container instance; --previous is not supported. Omit --previous, or use --use-kube for kubectl --previous")
	}
	name, namespace, err := validateServerInput(req.Name, req.Namespace)
	if err != nil {
		return err
	}
	query, output, err := buildAPILogsQuery(req, namespace, name)
	if err != nil {
		return err
	}
	plat, err := platformapi.NewPlatformClient()
	if err != nil {
		return platformapi.AuthRequiredError(err)
	}
	resp, err := plat.QueryRuntimeLogs(context.Background(), query)
	if err != nil {
		return namespaceHintErr(err, namespace)
	}
	return printRuntimeLogs(resp, output)
}

func buildAPILogsQuery(req serverLogsRequest, namespace, name string) (platformapi.RuntimeLogsQuery, string, error) {
	for _, option := range []struct {
		name, value string
		changed     bool
	}{
		{"since", req.Since, req.SinceChanged}, {"start", req.Start, req.StartChanged},
		{"end", req.End, req.EndChanged}, {"output", req.Output, req.OutputChanged},
	} {
		if option.changed && strings.TrimSpace(option.value) == "" {
			return platformapi.RuntimeLogsQuery{}, "", core.NewWithBase(nil, "--"+option.name+" requires a non-empty value")
		}
	}
	output := strings.ToLower(strings.TrimSpace(req.Output))
	if output == "" {
		output = "text"
	}
	if output != "text" && output != "json" {
		return platformapi.RuntimeLogsQuery{}, "", core.NewWithBase(nil, "output must be text or json")
	}
	since := strings.TrimSpace(req.Since)
	start := strings.TrimSpace(req.Start)
	end := strings.TrimSpace(req.End)
	if since != "" && start != "" {
		return platformapi.RuntimeLogsQuery{}, "", core.NewWithBase(nil, "use either --since or --start, not both")
	}
	if since != "" {
		dur, err := time.ParseDuration(since)
		if err != nil || dur <= 0 {
			return platformapi.RuntimeLogsQuery{}, "", core.NewWithBase(nil, fmt.Sprintf("invalid --since %q; use a positive Go duration such as 30m or 1h", since))
		}
		if dur > apiLogsMaxWindow {
			return platformapi.RuntimeLogsQuery{}, "", core.NewWithBase(nil, "--since must be at most 24h")
		}
	}
	if start != "" {
		if _, err := time.Parse(time.RFC3339Nano, start); err != nil {
			if _, err = time.Parse(time.RFC3339, start); err != nil {
				return platformapi.RuntimeLogsQuery{}, "", core.NewWithBase(nil, "invalid --start; use RFC3339 with a timezone")
			}
		}
	}
	if end != "" {
		if _, err := time.Parse(time.RFC3339Nano, end); err != nil {
			if _, err = time.Parse(time.RFC3339, end); err != nil {
				return platformapi.RuntimeLogsQuery{}, "", core.NewWithBase(nil, "invalid --end; use RFC3339 with a timezone")
			}
		}
	}
	query := platformapi.RuntimeLogsQuery{
		Namespace: namespace,
		Server:    name,
		Since:     since,
		Start:     start,
		End:       end,
	}
	switch {
	case req.TailChanged && req.LimitChanged:
		return platformapi.RuntimeLogsQuery{}, "", core.NewWithBase(nil, "use either --tail or --limit, not both")
	case req.TailChanged:
		if req.Tail == -1 {
			return platformapi.RuntimeLogsQuery{}, "", core.NewWithBase(nil, "platform API logs are bounded; --tail=-1 is not supported. Use --limit between 1 and 500")
		}
		if req.Tail < 1 || req.Tail > apiLogsMaxLimit {
			return platformapi.RuntimeLogsQuery{}, "", core.NewWithBase(nil, "--tail must be between 1 and 500 in platform API mode")
		}
		limit := req.Tail
		query.Limit = &limit
	case req.LimitChanged:
		if req.Limit < 1 || req.Limit > apiLogsMaxLimit {
			return platformapi.RuntimeLogsQuery{}, "", core.NewWithBase(nil, "--limit must be between 1 and 500")
		}
		limit := req.Limit
		query.Limit = &limit
	}
	return query, output, nil
}

func printRuntimeLogs(resp platformapi.RuntimeLogsResponse, output string) error {
	if output == "json" {
		payload := resp.Raw
		if len(payload) == 0 {
			encoded, err := json.Marshal(resp)
			if err != nil {
				return err
			}
			payload = encoded
		}
		_, err := os.Stdout.Write(append(payload, '\n'))
		return err
	}
	entries := append([]platformapi.RuntimeLogEntry(nil), resp.Entries...)
	sortRuntimeLogEntries(entries)
	for _, entry := range entries {
		line := formatRuntimeLogLine(entry)
		if _, err := fmt.Fprintln(os.Stdout, line); err != nil {
			return err
		}
	}
	_, _ = fmt.Fprintf(os.Stderr, "window %s to %s; returned %d of limit %d\n", resp.Start, resp.End, resp.Returned, resp.Limit)
	if resp.LimitReached {
		_, _ = fmt.Fprintln(os.Stderr, "the selected window filled the line limit; retry with a narrower window or a higher allowed --limit")
	}
	if len(entries) == 0 {
		_, _ = fmt.Fprintln(os.Stderr, "no log lines in the selected window. Try --since 24h or check --namespace (team servers: mcp-team-<slug>)")
	}
	return nil
}

func sortRuntimeLogEntries(entries []platformapi.RuntimeLogEntry) {
	sort.SliceStable(entries, func(i, j int) bool {
		if cmp := compareLogTimestamps(entries[i].Timestamp, entries[j].Timestamp); cmp != 0 {
			return cmp < 0
		}
		if entries[i].Pod != entries[j].Pod {
			return entries[i].Pod < entries[j].Pod
		}
		if entries[i].Container != entries[j].Container {
			return entries[i].Container < entries[j].Container
		}
		return entries[i].Line < entries[j].Line
	})
}

func compareLogTimestamps(a, b string) int {
	ai, aErr := strconv.ParseInt(strings.TrimSpace(a), 10, 64)
	bi, bErr := strconv.ParseInt(strings.TrimSpace(b), 10, 64)
	if aErr == nil && bErr == nil {
		switch {
		case ai < bi:
			return -1
		case ai > bi:
			return 1
		default:
			return 0
		}
	}
	return strings.Compare(a, b)
}

func formatRuntimeLogLine(entry platformapi.RuntimeLogEntry) string {
	parts := []string{sanitizeLogText(entry.Timestamp)}
	pod := sanitizeLogText(entry.Pod)
	container := sanitizeLogText(entry.Container)
	switch {
	case pod != "" && container != "":
		parts = append(parts, pod+"/"+container)
	case pod != "":
		parts = append(parts, pod)
	case container != "":
		parts = append(parts, container)
	}
	parts = append(parts, sanitizeLogText(entry.Line))
	return strings.Join(parts, " ")
}

func sanitizeLogText(value string) string {
	var b strings.Builder
	b.Grow(len(value))
	for _, r := range value {
		switch {
		case r == '\t':
			b.WriteRune(r)
		case r == '\n' || r == '\r':
			b.WriteByte(' ')
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			continue
		default:
			b.WriteRune(r)
		}
	}
	return b.String()
}

func printNamedAPIServerStatus(w io.Writer, item platformapi.ServerListItem) error {
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "NAME\tNAMESPACE\tREADY\tSTATUS\tAGE")
	_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", item.Name, item.Namespace, item.Ready, item.Status, humanAge(item.CreatedAt))
	_ = tw.Flush()
	if state := strings.TrimSpace(item.RuntimeStatus.ConnectionState); state != "" {
		_, _ = fmt.Fprintf(w, "Connection: %s\n", state)
	}
	if state := strings.TrimSpace(item.RuntimeStatus.LastSessionState); state != "" {
		_, _ = fmt.Fprintf(w, "Last session: %s\n", state)
	}
	return nil
}

// humanAge renders an RFC 3339 creation time as a short relative age (5m, 3h,
// 45d). Values that are not timestamps, such as an age the API already
// formatted, are returned unchanged. Only text tables use it; JSON output keeps
// the API value.
func humanAge(raw string) string { return humanAgeAt(raw, time.Now()) }

func humanAgeAt(raw string, now time.Time) string {
	t, err := time.Parse(time.RFC3339, strings.TrimSpace(raw))
	if err != nil {
		return raw
	}
	d := now.Sub(t)
	switch {
	case d < 0:
		return "0s"
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}

func (m *ServerManager) ServerMetrics(name, namespace, output string, linksOnly bool) error {
	if m.useKube {
		return core.NewWithBase(nil, "server metrics uses the platform API; omit --use-kube and run mcp-runtime auth login first")
	}
	name, namespace, err := validateServerInput(name, namespace)
	if err != nil {
		return err
	}
	output = strings.ToLower(strings.TrimSpace(output))
	if output == "" {
		output = "text"
	}
	if output != "text" && output != "json" {
		return core.NewWithBase(nil, "output must be text or json")
	}
	plat, err := platformapi.NewPlatformClient()
	if err != nil {
		return platformapi.AuthRequiredError(err)
	}
	links, err := plat.GetRuntimeObservabilityLinks(context.Background(), namespace, name)
	if err != nil {
		return namespaceHintErr(err, namespace)
	}
	resolved, err := resolveObservabilityLinks(plat.PublicOrigin(), links)
	if err != nil {
		return err
	}
	if linksOnly {
		return printObservabilityLinks(resolved, output)
	}
	metrics, err := plat.GetRuntimeObservabilityMetrics(context.Background(), namespace, name)
	if err != nil {
		return namespaceHintErr(err, namespace)
	}
	return printObservabilityMetrics(metrics, resolved, output)
}

func resolveObservabilityLinks(origin string, links platformapi.RuntimeObservabilityLinks) (platformapi.RuntimeObservabilityLinks, error) {
	resolved := links
	queries := make([]platformapi.RuntimePrometheusQueryLink, 0, len(links.Prometheus.Queries))
	for _, query := range links.Prometheus.Queries {
		url, err := platformapi.ResolvePublicObservabilityURL(origin, query.URL)
		if err != nil {
			return platformapi.RuntimeObservabilityLinks{}, err
		}
		query.URL = url
		if query.GrafanaURL != "" {
			grafanaURL, err := platformapi.ResolvePublicObservabilityURL(origin, query.GrafanaURL)
			if err != nil {
				return platformapi.RuntimeObservabilityLinks{}, err
			}
			query.GrafanaURL = grafanaURL
		}
		queries = append(queries, query)
	}
	resolved.Prometheus.Queries = queries
	if links.Grafana.URL != "" {
		grafanaURL, err := platformapi.ResolvePublicObservabilityURL(origin, links.Grafana.URL)
		if err != nil {
			return platformapi.RuntimeObservabilityLinks{}, err
		}
		resolved.Grafana.URL = grafanaURL
	}
	return resolved, nil
}

func printObservabilityLinks(links platformapi.RuntimeObservabilityLinks, output string) error {
	if output == "json" {
		encoded, err := json.MarshalIndent(links, "", "  ")
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(append(encoded, '\n'))
		return err
	}
	printGrafanaLink(links.Grafana)
	printPrometheusLinks(links)
	return nil
}

func printObservabilityMetrics(metrics platformapi.RuntimeMetricsSummary, links platformapi.RuntimeObservabilityLinks, output string) error {
	if output == "json" {
		payload := map[string]any{
			"metrics": metrics,
			"links":   links,
		}
		encoded, err := json.MarshalIndent(payload, "", "  ")
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(append(encoded, '\n'))
		return err
	}
	window := strings.TrimSpace(metrics.Window)
	if window == "" {
		window = "unavailable"
	}
	_, _ = fmt.Fprintf(os.Stdout, "window\t%s\n", window)
	_, _ = fmt.Fprintf(os.Stdout, "tools/call rate\t%s\n", formatMetricWithUnit(metrics.ToolCallRate, "per second"))
	_, _ = fmt.Fprintf(os.Stdout, "tools/call p95\t%s\n", formatMetricWithUnit(metrics.ToolCallP95, "seconds"))
	_, _ = fmt.Fprintf(os.Stdout, "upstream 5xx rate\t%s\n", formatMetricWithUnit(metrics.Upstream5xxRate, "per second"))
	_, _ = fmt.Fprintf(os.Stdout, "policy deny count\t%s\n", formatMetricValue(metrics.PolicyDenyCount))
	slowest := strings.TrimSpace(metrics.SlowestTool)
	if slowest == "" {
		slowest = "unavailable"
	}
	_, _ = fmt.Fprintf(os.Stdout, "slowest tool\t%s\n", slowest)
	printGrafanaLink(links.Grafana)
	printPrometheusLinks(links)
	_, _ = fmt.Fprintln(os.Stderr, "Prometheus query links require CLI credentials; Grafana links use the browser platform session")
	return nil
}

func formatMetricValue(value *float64) string {
	if value == nil {
		return "unavailable"
	}
	return strconv.FormatFloat(*value, 'f', -1, 64)
}

// formatMetricWithUnit appends the unit only when there is a value, so a
// missing series reads "unavailable" rather than "unavailable seconds".
func formatMetricWithUnit(value *float64, unit string) string {
	if value == nil {
		return "unavailable"
	}
	return formatMetricValue(value) + " " + unit
}

func printGrafanaLink(link platformapi.RuntimeGrafanaLink) {
	switch {
	case link.Available && strings.TrimSpace(link.URL) != "":
		_, _ = fmt.Fprintf(os.Stdout, "grafana\t%s\n", link.URL)
	case strings.TrimSpace(link.Reason) != "":
		_, _ = fmt.Fprintf(os.Stdout, "grafana\tunavailable: %s\n", link.Reason)
	default:
		_, _ = fmt.Fprintln(os.Stdout, "grafana\tunavailable")
	}
	if link.DirectAdminOnly {
		_, _ = fmt.Fprintln(os.Stdout, "grafana access\tdirect_admin_only")
	}
}

func printPrometheusLinks(links platformapi.RuntimeObservabilityLinks) {
	for _, query := range links.Prometheus.Queries {
		name := strings.TrimSpace(query.Name)
		if name == "" {
			name = query.ID
		}
		_, _ = fmt.Fprintf(os.Stdout, "prometheus %s\t%s\n", name, query.URL)
	}
	if links.Prometheus.DirectAdminOnly {
		_, _ = fmt.Fprintln(os.Stdout, "prometheus access\tdirect_admin_only")
	}
}
