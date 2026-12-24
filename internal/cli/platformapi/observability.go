package platformapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
)

const observabilityResponseTooLarge = "observability API response exceeded 4 MiB; retry with a smaller limit or narrower window"

const missingBoundedLogSupport = "deployed platform lacks bounded log support; upgrade the platform API before using mcp-runtime server logs"

// RuntimeLogsQuery is the bounded platform logs request. Empty optional fields
// are omitted so the server owns defaults and the clock.
type RuntimeLogsQuery struct {
	Namespace string
	Server    string
	Since     string
	Start     string
	End       string
	Limit     *int
}

// RuntimeLogEntry is one container log line from the platform API.
type RuntimeLogEntry struct {
	Timestamp string `json:"timestamp"`
	Line      string `json:"line"`
	Container string `json:"container,omitempty"`
	Pod       string `json:"pod,omitempty"`
}

// RuntimeLogsResponse is the bounded logs payload. Start, end, limit, returned
// and limit_reached are required by the current service contract.
type RuntimeLogsResponse struct {
	Namespace    string            `json:"namespace"`
	Server       string            `json:"server"`
	Start        string            `json:"start"`
	End          string            `json:"end"`
	Limit        int               `json:"limit"`
	Returned     int               `json:"returned"`
	LimitReached bool              `json:"limit_reached"`
	Entries      []RuntimeLogEntry `json:"entries"`
	Raw          json.RawMessage   `json:"-"`
}

// RuntimeMetricsSummary is the fixed one-hour gateway metrics payload. Nil
// numeric fields mean the sample was unavailable, not zero.
type RuntimeMetricsSummary struct {
	Window          string   `json:"window"`
	ToolCallRate    *float64 `json:"tools_call_rate_per_second"`
	ToolCallP95     *float64 `json:"tools_call_p95_seconds"`
	Upstream5xxRate *float64 `json:"upstream_5xx_rate_per_second"`
	PolicyDenyCount *float64 `json:"policy_deny_count"`
	SlowestTool     string   `json:"slowest_tool,omitempty"`
}

// RuntimeObservabilityLinks is the authorized links payload for one server.
type RuntimeObservabilityLinks struct {
	Namespace  string                 `json:"namespace"`
	Server     string                 `json:"server"`
	TeamID     string                 `json:"team_id,omitempty"`
	Prometheus RuntimePrometheusLinks `json:"prometheus"`
	Grafana    RuntimeGrafanaLink     `json:"grafana"`
}

// RuntimePrometheusLinks lists scoped platform query URLs, never the raw backend.
type RuntimePrometheusLinks struct {
	Queries         []RuntimePrometheusQueryLink `json:"queries"`
	DirectAdminOnly bool                         `json:"direct_admin_only"`
}

// RuntimePrometheusQueryLink is one authenticated platform Prometheus query URL.
type RuntimePrometheusQueryLink struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	URL         string `json:"url"`
	GrafanaURL  string `json:"grafana_url,omitempty"`
	Query       string `json:"query,omitempty"`
}

// RuntimeGrafanaLink reports whether Grafana is available to this caller.
type RuntimeGrafanaLink struct {
	Available       bool   `json:"available"`
	URL             string `json:"url,omitempty"`
	DirectAdminOnly bool   `json:"direct_admin_only"`
	Reason          string `json:"reason,omitempty"`
}

// PublicOrigin returns the saved public platform origin used to resolve links.
func (c *PlatformClient) PublicOrigin() string {
	if c == nil {
		return ""
	}
	return strings.TrimRight(strings.TrimSpace(c.baseURL), "/")
}

// QueryRuntimeLogs fetches bounded container logs for one authorized server.
func (c *PlatformClient) QueryRuntimeLogs(ctx context.Context, q RuntimeLogsQuery) (RuntimeLogsResponse, error) {
	values := url.Values{}
	values.Set("namespace", strings.TrimSpace(q.Namespace))
	values.Set("server", strings.TrimSpace(q.Server))
	if since := strings.TrimSpace(q.Since); since != "" {
		values.Set("since", since)
	}
	if start := strings.TrimSpace(q.Start); start != "" {
		values.Set("start", start)
	}
	if end := strings.TrimSpace(q.End); end != "" {
		values.Set("end", end)
	}
	if q.Limit != nil {
		values.Set("limit", fmt.Sprintf("%d", *q.Limit))
	}
	body, err := c.getObservability(ctx, "/runtime/observability/logs/query", values.Encode())
	if err != nil {
		return RuntimeLogsResponse{}, err
	}
	if err := requireBoundedLogMetadata(body); err != nil {
		return RuntimeLogsResponse{}, err
	}
	var out RuntimeLogsResponse
	if err := json.Unmarshal(body, &out); err != nil {
		return RuntimeLogsResponse{}, err
	}
	out.Raw = append(json.RawMessage(nil), body...)
	return out, nil
}

// GetRuntimeObservabilityMetrics returns the scoped gateway metrics summary.
func (c *PlatformClient) GetRuntimeObservabilityMetrics(ctx context.Context, namespace, server string) (RuntimeMetricsSummary, error) {
	values := url.Values{}
	values.Set("namespace", strings.TrimSpace(namespace))
	values.Set("server", strings.TrimSpace(server))
	body, err := c.getObservability(ctx, "/runtime/observability/metrics", values.Encode())
	if err != nil {
		return RuntimeMetricsSummary{}, err
	}
	var out RuntimeMetricsSummary
	if err := json.Unmarshal(body, &out); err != nil {
		return RuntimeMetricsSummary{}, err
	}
	return out, nil
}

// GetRuntimeObservabilityLinks returns authorized observability links for a server.
func (c *PlatformClient) GetRuntimeObservabilityLinks(ctx context.Context, namespace, server string) (RuntimeObservabilityLinks, error) {
	values := url.Values{}
	values.Set("namespace", strings.TrimSpace(namespace))
	values.Set("server", strings.TrimSpace(server))
	body, err := c.getObservability(ctx, "/runtime/observability/links", values.Encode())
	if err != nil {
		return RuntimeObservabilityLinks{}, err
	}
	var out RuntimeObservabilityLinks
	if err := json.Unmarshal(body, &out); err != nil {
		return RuntimeObservabilityLinks{}, err
	}
	return out, nil
}

func (c *PlatformClient) getObservability(ctx context.Context, relPath, query string) ([]byte, error) {
	resp, err := c.do(ctx, http.MethodGet, relPath, query, nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := readObservabilityBody(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, httpAPIError(resp.StatusCode, body)
	}
	return body, nil
}

func readObservabilityBody(r io.Reader) ([]byte, error) {
	body, err := io.ReadAll(io.LimitReader(r, maxAPIBodyRead+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxAPIBodyRead {
		return nil, fmt.Errorf("%s", observabilityResponseTooLarge)
	}
	return body, nil
}

func requireBoundedLogMetadata(body []byte) error {
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(body, &keys); err != nil {
		return err
	}
	for _, key := range []string{"start", "end", "limit", "returned", "limit_reached"} {
		if _, ok := keys[key]; !ok {
			return fmt.Errorf("%s", missingBoundedLogSupport)
		}
	}
	return nil
}

// ResolvePublicObservabilityURL turns an API-provided link into a public URL on
// the saved platform origin. Raw telemetry backends and credentialed URLs fail.
func ResolvePublicObservabilityURL(origin, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	originURL, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || originURL.Scheme == "" || originURL.Host == "" {
		return "", fmt.Errorf("saved platform origin is invalid")
	}
	if originURL.User != nil {
		return "", fmt.Errorf("saved platform origin must not contain credentials")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("observability link is invalid")
	}
	if parsed.User != nil {
		return "", fmt.Errorf("observability link must not contain credentials")
	}
	if parsed.Scheme == "" && parsed.Host == "" {
		if parsed.Path == "" {
			return "", fmt.Errorf("observability link must contain a path")
		}
		if !strings.HasPrefix(parsed.Path, "/") {
			parsed.Path = "/" + parsed.Path
			parsed.RawPath = ""
		}
		base := &url.URL{Scheme: originURL.Scheme, Host: originURL.Host, Path: "/"}
		parsed = base.ResolveReference(parsed)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("observability link must be http(s)")
	}
	if !strings.EqualFold(parsed.Host, originURL.Host) || !strings.EqualFold(parsed.Scheme, originURL.Scheme) {
		return "", fmt.Errorf("observability link does not match the saved platform origin")
	}
	return parsed.String(), nil
}
