package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"path"
	"sort"
	"strings"
)

// routesSchemaVersion is the only routes file version this build accepts.
const routesSchemaVersion = 1

// maxRoutesFileBytes bounds one read of the rendered route table.
const maxRoutesFileBytes = 4 << 20

// protectedResourcePrefix is the RFC 9728 metadata location. The sidecar serves
// the document, so "<this prefix><pathPrefix>" routes like "<pathPrefix>".
const protectedResourcePrefix = "/.well-known/oauth-protected-resource"

// route is one MCPServer entry of the rendered route table. The identity fields
// come from the operator; the gateway never derives a target from a request.
type route struct {
	Namespace     string `json:"namespace"`
	Name          string `json:"name"`
	UID           string `json:"uid"`
	Tenant        string `json:"tenant"`
	Host          string `json:"host,omitempty"`
	PathPrefix    string `json:"pathPrefix"`
	Target        string `json:"target"`
	TLSServerName string `json:"tlsServerName,omitempty"`

	targetURL *url.URL
	state     *routeState
}

func (r *route) label() string { return r.Namespace + "/" + r.Name }

type routesFile struct {
	Version int     `json:"version"`
	Routes  []route `json:"routes"`
}

// parseRoutes decodes and validates a whole routes file. Any invalid entry
// rejects the file, so a partial table is never activated.
func parseRoutes(data []byte) ([]*route, error) {
	var file routesFile
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&file); err != nil {
		return nil, fmt.Errorf("decode routes file: %w", err)
	}
	if _, err := decoder.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("routes file has trailing data")
	}
	if file.Version != routesSchemaVersion {
		return nil, fmt.Errorf("unsupported routes file version %d (want %d)", file.Version, routesSchemaVersion)
	}
	routes := make([]*route, 0, len(file.Routes))
	seenKey, seenUID, seenServer := map[string]bool{}, map[string]bool{}, map[string]bool{}
	for i := range file.Routes {
		rt := &file.Routes[i]
		if err := rt.validate(); err != nil {
			return nil, fmt.Errorf("route %d (%s/%s): %w", i, rt.Namespace, rt.Name, err)
		}
		key := rt.Host + " " + rt.PathPrefix
		if seenKey[key] {
			return nil, fmt.Errorf("route %d: duplicate route for host %q pathPrefix %q", i, rt.Host, rt.PathPrefix)
		}
		if seenUID[rt.UID] {
			return nil, fmt.Errorf("route %d: duplicate uid %q", i, rt.UID)
		}
		if seenServer[rt.label()] {
			return nil, fmt.Errorf("route %d: duplicate server %s", i, rt.label())
		}
		seenKey[key], seenUID[rt.UID], seenServer[rt.label()] = true, true, true
		routes = append(routes, rt)
	}
	return routes, nil
}

func (r *route) validate() error {
	for _, field := range []struct{ name, value string }{
		{"namespace", r.Namespace}, {"name", r.Name}, {"uid", r.UID}, {"tenant", r.Tenant}, {"pathPrefix", r.PathPrefix},
	} {
		if strings.TrimSpace(field.value) == "" {
			return fmt.Errorf("%s is required", field.name)
		}
	}
	prefix := r.PathPrefix
	if !strings.HasPrefix(prefix, "/") || prefix == "/" || strings.HasSuffix(prefix, "/") || path.Clean(prefix) != prefix {
		return fmt.Errorf("pathPrefix %q must be a clean absolute path below the root without a trailing slash", prefix)
	}
	for _, reserved := range []string{"/health", "/ready", "/.well-known"} {
		if hasPathPrefix(prefix, reserved) {
			return fmt.Errorf("pathPrefix %q is reserved by the gateway", prefix)
		}
	}
	r.Host = strings.ToLower(r.Host)
	if strings.ContainsAny(r.Host, "/:@?# \t") || strings.HasSuffix(r.Host, ".") {
		return fmt.Errorf("host %q must be a bare host name without scheme, port or path", r.Host)
	}
	target, err := url.Parse(r.Target)
	if err != nil {
		return errors.New("target is not a valid URL")
	}
	if (target.Scheme != "http" && target.Scheme != "https") || target.Host == "" || target.Hostname() == "" {
		return errors.New("target must be an absolute http or https URL with a host")
	}
	if target.Path != "" || target.RawQuery != "" || target.ForceQuery || target.Fragment != "" || target.User != nil || target.Opaque != "" {
		return errors.New("target must not carry a path, query, fragment or userinfo")
	}
	r.targetURL = target
	return nil
}

// routeTable is one immutable, validated generation of routes.
type routeTable struct {
	generation uint64
	revision   string // "sha256:<hex>" of the exact routes file bytes behind this table
	routes     []*route
	byUID      map[string]*route
	byHost     map[string][]*route // longest pathPrefix first
	anyHost    []*route            // longest pathPrefix first
}

func newRouteTable(routes []*route, generation uint64) *routeTable {
	table := &routeTable{generation: generation, routes: routes, byHost: map[string][]*route{}, byUID: map[string]*route{}}
	for _, rt := range routes {
		table.byUID[rt.UID] = rt
		if rt.Host == "" {
			table.anyHost = append(table.anyHost, rt)
		} else {
			table.byHost[rt.Host] = append(table.byHost[rt.Host], rt)
		}
	}
	longestFirst := func(list []*route) {
		sort.SliceStable(list, func(i, j int) bool { return len(list[i].PathPrefix) > len(list[j].PathPrefix) })
	}
	longestFirst(table.anyHost)
	for _, list := range table.byHost {
		longestFirst(list)
	}
	return table
}

// match resolves a request to a route by exact host first and then by routes
// without a host; within each set the longest pathPrefix wins. There is no
// fallback by server name of any kind.
func (t *routeTable) match(host, requestPath string) *route {
	if rest, ok := cutPathPrefix(requestPath, protectedResourcePrefix); ok {
		requestPath = rest
	}
	for _, list := range [][]*route{t.byHost[normalizeHost(host)], t.anyHost} {
		for _, rt := range list {
			if hasPathPrefix(requestPath, rt.PathPrefix) {
				return rt
			}
		}
	}
	return nil
}

// hasPathPrefix reports whether p equals prefix or continues it with "/".
func hasPathPrefix(p, prefix string) bool {
	_, ok := cutPathPrefix(p, prefix)
	return ok
}

func cutPathPrefix(p, prefix string) (string, bool) {
	if !strings.HasPrefix(p, prefix) {
		return "", false
	}
	rest := p[len(prefix):]
	return rest, rest == "" || rest[0] == '/'
}

func normalizeHost(host string) string {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	return strings.ToLower(strings.TrimSuffix(host, "."))
}

// readRoutesFile reads the path fresh each time. ConfigMap mounts update
// through a symlink swap, so a held file handle would keep the old content.
func readRoutesFile(file string) ([]byte, error) {
	// #nosec G304 -- operator-rendered, administrator-configured mount path; never derived from a request.
	source, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	data, err := io.ReadAll(io.LimitReader(source, maxRoutesFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxRoutesFileBytes {
		return nil, errors.New("routes file exceeds its size bound")
	}
	return data, nil
}
