package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"mcp-runtime/pkg/httpx"
	"mcp-runtime/pkg/spiffecert"
	"mcp-runtime/pkg/telemetry"
	"mcp-runtime/pkg/transport/httptrace"
)

// gatewayMarkerHeader is set on responses this gateway produced itself, so an
// edge denial can be told apart from a sidecar denial. It is never set on, and
// is removed from, forwarded sidecar responses.
const gatewayMarkerHeader = "X-MCP-Central-Gateway"

// routeState is the runtime state of one MCPServer UID. A route table reload
// carries it over only for an unchanged UID; a server recreated under the same
// name starts from a closed breaker and a fresh connection pool.
type routeState struct {
	breaker    *targetBreaker
	base       *http.Transport
	transport  http.RoundTripper
	serverName string
	tlsEpoch   uint64
}

type gateway struct {
	cfg     config
	now     func() time.Time
	logger  *slog.Logger
	metrics *gatewayMetrics
	limiter *tenantLimiter
	proxy   *httputil.ReverseProxy
	table   atomic.Pointer[routeTable]

	cert        *certReloader     // mTLS mode only
	clientCAs   *caBundleReloader // mTLS mode only
	upstreamCAs *caBundleReloader // nil uses the system roots

	// installMu serializes route table activation and its bookkeeping.
	installMu      sync.Mutex
	tlsEpoch       uint64
	haveAttempt    bool
	lastAttempt    [sha256.Size]byte
	lastAttemptErr error
	lastLoggedErr  string
}

func newGateway(cfg config, registerer prometheus.Registerer, logger *slog.Logger) (*gateway, error) {
	g := &gateway{cfg: cfg, now: cfg.now, logger: logger, metrics: newGatewayMetrics(registerer)}
	if g.now == nil {
		g.now = time.Now
	}
	g.limiter = &tenantLimiter{
		tenants: map[string]*tenantState{}, maxInFlight: cfg.tenantMaxInFlight,
		rate: float64(cfg.tenantRate), burst: float64(cfg.tenantBurst), now: g.now,
		observe: func(tenant string, inFlight int) { g.metrics.inFlight.WithLabelValues(tenant).Set(float64(inFlight)) },
		forget:  func(tenant string) { g.metrics.inFlight.DeleteLabelValues(tenant) },
	}
	var err error
	if cfg.mtls() {
		if g.cert, err = newCertReloader(cfg.tlsCertFile, cfg.tlsKeyFile); err != nil {
			return nil, errors.New("load gateway TLS certificate: " + err.Error())
		}
		if g.clientCAs, err = newCABundleReloader(cfg.tlsClientCAFile); err != nil {
			return nil, errors.New("load TLS_CLIENT_CA_FILE: " + err.Error())
		}
	}
	if cfg.upstreamCAFile != "" {
		if g.upstreamCAs, err = newCABundleReloader(cfg.upstreamCAFile); err != nil {
			return nil, errors.New("load UPSTREAM_TLS_CA_FILE: " + err.Error())
		}
	}
	g.proxy = &httputil.ReverseProxy{
		Rewrite:        g.rewrite,
		Transport:      targetTransport{g},
		FlushInterval:  -1, // streams must not be buffered: flush every write
		ModifyResponse: func(resp *http.Response) error { resp.Header.Del(gatewayMarkerHeader); return nil },
		ErrorHandler:   g.handleTargetError,
		ErrorLog:       slog.NewLogLogger(logger.Handler(), slog.LevelDebug),
	}
	return g, nil
}

// serverTLSConfig returns the listener TLS settings, or nil in plain mode.
func (g *gateway) serverTLSConfig() *tls.Config {
	if !g.cfg.mtls() {
		return nil
	}
	return serverTLSConfig(g.cert, g.clientCAs)
}

func (g *gateway) ready() bool { return g.table.Load() != nil }

// handler serves liveness and readiness without the peer check and proxies
// everything else. Paths are not cleaned or redirected: the request reaches
// the sidecar exactly as it arrived.
func (g *gateway) handler() http.Handler {
	top := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		case "/ready":
			g.serveReady(w, r)
		default:
			g.serveProxy(w, r)
		}
	})
	return otelhttp.NewHandler(top, "http.server", otelhttp.WithFilter(telemetry.TraceableRequest))
}

func (g *gateway) serveReady(w http.ResponseWriter, _ *http.Request) {
	if !g.ready() {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "no route table loaded"})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

// serveRoutesStatus reports which routes file the served table came from. The
// operator hashes the same bytes and waits for every replica to report that
// revision before it publishes a server's public route.
func (g *gateway) serveRoutesStatus(w http.ResponseWriter, _ *http.Request) {
	table := g.table.Load()
	if table == nil {
		httpx.WriteJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "no route table loaded"})
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"revision": table.revision, "routes": len(table.routes)})
}

// attempt is the per-request state shared by the proxy callbacks.
type attempt struct {
	gateway *gateway
	route   *route
	lease   breakerLease
	trailer http.Header // the inbound request's trailer map, filled as its body ends
	once    sync.Once
	outcome string // set by the error handler; empty means forwarded
}

type attemptKey struct{}

func attemptFrom(ctx context.Context) *attempt {
	att, _ := ctx.Value(attemptKey{}).(*attempt)
	return att
}

// complete reports the breaker outcome of this request exactly once.
func (a *attempt) complete(outcome int) {
	a.once.Do(func() {
		a.route.state.breaker.complete(a.lease, outcome)
		a.gateway.publishBreaker(a.route)
	})
}

func (g *gateway) serveProxy(rw http.ResponseWriter, r *http.Request) {
	w := &statusWriter{ResponseWriter: telemetry.CorrelateResponse(rw, r.Context())}

	if g.cfg.mtls() {
		if !g.trustedPeer(r) {
			g.deny(w, r, nil, http.StatusForbidden, outcomeUntrustedProxy, "", 0)
			return
		}
	} else {
		// No authenticated ingress hop: a caller must not be able to assert a
		// verified identity, so the header never passes in plain mode.
		r.Header.Del(g.cfg.verifiedHeader)
	}

	var rt *route
	if table := g.table.Load(); table != nil {
		rt = table.match(r.Host, r.URL.Path)
	}
	if rt == nil {
		g.deny(w, r, nil, http.StatusNotFound, outcomeRouteNotFound, "", 0)
		return
	}

	release, limit, retryAfter := g.limiter.admit(rt.Tenant)
	if release == nil {
		g.deny(w, r, rt, http.StatusTooManyRequests, outcomeTenantLimit, limit, retryAfter)
		return
	}
	defer release()

	lease, ok, retryAfter := rt.state.breaker.acquire()
	g.publishBreaker(rt)
	if !ok {
		g.deny(w, r, rt, http.StatusServiceUnavailable, outcomeTargetUnavailable, "", retryAfter)
		return
	}
	att := &attempt{gateway: g, route: rt, lease: lease, trailer: r.Trailer}
	defer func() {
		// Reached without a round trip only if the proxy aborted first.
		att.complete(attemptCancelled)
		outcome := att.outcome
		if outcome == "" {
			outcome = outcomeForwarded
		}
		g.metrics.recordRequest(rt, outcome, w.statusOr(http.StatusOK))
	}()
	g.proxy.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), attemptKey{}, att)))
}

// trustedPeer reports whether the request arrived over verified mTLS from the
// pinned ingress identity.
func (g *gateway) trustedPeer(r *http.Request) bool {
	if r.TLS == nil || len(r.TLS.VerifiedChains) == 0 || len(r.TLS.PeerCertificates) == 0 {
		return false
	}
	return spiffecert.HasID(r.TLS.PeerCertificates[0], g.cfg.trustedProxySPIFFE)
}

func (g *gateway) rewrite(pr *httputil.ProxyRequest) {
	att := attemptFrom(pr.In.Context())
	// Only the destination changes. Path, query and Host stay as received: the
	// sidecar strips its own prefix and builds its metadata from the Host.
	pr.Out.URL.Scheme = att.route.targetURL.Scheme
	pr.Out.URL.Host = att.route.targetURL.Host
	pr.Out.Host = pr.In.Host
	// The ingress proxy in front already recorded the client chain. Keep it:
	// append the direct peer to X-Forwarded-For and only fill in
	// X-Forwarded-Host/Proto when the request arrived without them.
	if chain := pr.In.Header.Values("X-Forwarded-For"); len(chain) > 0 {
		pr.Out.Header["X-Forwarded-For"] = chain
	}
	pr.SetXForwarded()
	for _, name := range []string{"X-Forwarded-Host", "X-Forwarded-Proto"} {
		if inbound := pr.In.Header.Values(name); len(inbound) > 0 {
			pr.Out.Header[name] = inbound
		}
	}
}

// targetTransport sends a request to its route's target and reports the
// outcome to that route's breaker.
type targetTransport struct{ gateway *gateway }

func (t targetTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	att := attemptFrom(r.Context())
	if att == nil {
		return nil, errors.New("request has no route")
	}
	resp, err := att.route.state.transport.RoundTrip(r)
	switch {
	case err != nil && r.Context().Err() != nil:
		att.complete(attemptCancelled) // the client left; not a target failure
	case err != nil:
		att.complete(attemptFailed)
	case resp.StatusCode == http.StatusBadGateway || resp.StatusCode == http.StatusServiceUnavailable || resp.StatusCode == http.StatusGatewayTimeout:
		att.complete(attemptFailed)
	default:
		// Any other answer, including sidecar policy denials, is a healthy target.
		att.complete(attemptSucceeded)
	}
	return resp, err
}

// singleAttemptTransport is the innermost wrapper around a target's
// http.Transport.
//
// It makes every request non-replayable. net/http replays a request on a new
// connection when a reused connection fails and the request has no body (or
// can rewind it) and is idempotent or carries an Idempotency-Key. The gateway
// must send each request at most once, so such requests get an empty body
// that the transport cannot rewind.
//
// It also restores the inbound trailer map. Wrappers above clone the request
// before the body is read, which would detach trailer values that only arrive
// with the end of the body.
type singleAttemptTransport struct{ base http.RoundTripper }

func (t singleAttemptTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	out := r.WithContext(r.Context())
	if out.Body == nil || out.Body == http.NoBody {
		out.Body = unreplayableEmptyBody{}
	}
	out.GetBody = nil
	if att := attemptFrom(r.Context()); att != nil && att.trailer != nil {
		out.Trailer = att.trailer
	}
	return t.base.RoundTrip(out)
}

type unreplayableEmptyBody struct{}

func (unreplayableEmptyBody) Read([]byte) (int, error) { return 0, io.EOF }
func (unreplayableEmptyBody) Close() error             { return nil }

func (g *gateway) newTargetTransport(serverName string) *http.Transport {
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: serverName}
	if g.upstreamCAs != nil {
		tlsConfig.RootCAs = g.upstreamCAs.pool()
	}
	if g.cert != nil {
		tlsConfig.GetClientCertificate = g.cert.GetClientCertificate
	}
	return &http.Transport{
		// No Proxy: targets are in-cluster Services and are never reached
		// through an environment-configured proxy.
		DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		TLSClientConfig:       tlsConfig,
		TLSHandshakeTimeout:   5 * time.Second,
		ForceAttemptHTTP2:     true,
		MaxIdleConnsPerHost:   64,
		IdleConnTimeout:       90 * time.Second,
		ResponseHeaderTimeout: g.cfg.responseHeaderTimeout,
		ExpectContinueTimeout: time.Second,
		// Pass the caller's encoding through; never decode or buffer a body.
		DisableCompression: true,
	}
}

func (g *gateway) handleTargetError(w http.ResponseWriter, r *http.Request, err error) {
	att := attemptFrom(r.Context())
	if r.Context().Err() != nil {
		att.outcome = outcomeClientClosed
		w.WriteHeader(499) // nobody is listening; recorded for metrics only
		return
	}
	att.outcome = outcomeTargetUnreachable
	cause := "transport"
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		cause = "timeout"
	}
	telemetry.RecordSpanFailure(r.Context(), "central_gateway.target", outcomeTargetUnreachable, http.StatusBadGateway, nil)
	g.writeError(w, http.StatusBadGateway, outcomeTargetUnreachable, "", 0)
	g.logDenial(r, att.route, http.StatusBadGateway, outcomeTargetUnreachable, slog.String("cause", cause))
}

// deny answers a request at the edge without contacting any target.
func (g *gateway) deny(w *statusWriter, r *http.Request, rt *route, status int, outcome, limit string, retryAfter int) {
	telemetry.RecordSpanFailure(r.Context(), "central_gateway.edge", outcome, status, nil)
	g.writeError(w, status, outcome, limit, retryAfter)
	g.metrics.recordRequest(rt, outcome, status)
	g.logDenial(r, rt, status, outcome)
}

func (g *gateway) writeError(w http.ResponseWriter, status int, code, limit string, retryAfter int) {
	w.Header().Set(gatewayMarkerHeader, "1")
	if retryAfter > 0 {
		w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	}
	body := map[string]string{"error": code}
	if limit != "" {
		body["limit"] = limit
	}
	httpx.WriteJSON(w, status, body)
}

// logDenial writes the one structured line per gateway-produced error. It
// carries identifiers only: never headers, tokens, bodies or the request URL.
func (g *gateway) logDenial(r *http.Request, rt *route, status int, outcome string, extra ...any) {
	attrs := []any{
		slog.String("trace_id", telemetry.TraceIDFromContext(r.Context())),
		slog.String("outcome", outcome),
		slog.Int("status", status),
	}
	if rt != nil {
		attrs = append(attrs, slog.String("tenant", rt.Tenant), slog.String("namespace", rt.Namespace),
			slog.String("name", rt.Name), slog.String("uid", rt.UID))
	} else {
		attrs = append(attrs, slog.String("tenant", ""), slog.String("namespace", ""), slog.String("name", ""), slog.String("uid", ""))
	}
	g.logger.Warn("central gateway edge denial", append(attrs, extra...)...)
}

// publishBreaker exports rt's breaker state unless rt was replaced meanwhile.
func (g *gateway) publishBreaker(rt *route) {
	table := g.table.Load()
	if table == nil {
		return
	}
	if current := table.byUID[rt.UID]; current != nil && current.state.breaker == rt.state.breaker {
		g.metrics.breakerState.WithLabelValues(rt.label()).Set(float64(rt.state.breaker.state()))
	}
}

// reloadRoutes reads the routes file and activates it when its content
// changed. An invalid file is rejected as a whole and the last good table
// stays active; the error is returned so the first load can abort startup.
func (g *gateway) reloadRoutes() error {
	g.installMu.Lock()
	defer g.installMu.Unlock()
	data, err := readRoutesFile(g.cfg.routesFile)
	if err != nil {
		g.haveAttempt = false
		return g.reloadFailed(errors.New("routes file is unreadable"))
	}
	sum := sha256.Sum256(data)
	if g.haveAttempt && sum == g.lastAttempt {
		return g.lastAttemptErr // unchanged content: keep the earlier verdict
	}
	routes, err := parseRoutes(data)
	g.haveAttempt, g.lastAttempt, g.lastAttemptErr = true, sum, err
	if err != nil {
		return g.reloadFailed(err)
	}
	table := g.install(routes, "sha256:"+hex.EncodeToString(sum[:]))
	g.lastLoggedErr = ""
	g.metrics.recordReload(table.generation, table.revision, g.now())
	g.logger.Info("route table activated", slog.Uint64("generation", table.generation),
		slog.String("revision", table.revision), slog.Int("routes", len(routes)))
	return nil
}

func (g *gateway) reloadFailed(err error) error {
	g.metrics.recordReloadFailure()
	if message := err.Error(); message != g.lastLoggedErr {
		g.lastLoggedErr = message
		g.logger.Error("route table rejected; keeping the last good table", slog.String("error", message), slog.Bool("serving", g.ready()))
	}
	return err
}

// install activates routes as the next table generation. revision identifies
// the routes file bytes they were parsed from. Callers hold installMu.
func (g *gateway) install(routes []*route, revision string) *routeTable {
	old := g.table.Load()
	generation := uint64(1)
	if old != nil {
		generation = old.generation + 1
	}
	tenants, labels := map[string]bool{}, map[string]bool{}
	for _, rt := range routes {
		var previous *routeState
		if old != nil {
			if same := old.byUID[rt.UID]; same != nil {
				previous = same.state
			}
		}
		rt.state = g.stateFor(rt, previous)
		tenants[rt.Tenant], labels[rt.label()] = true, true
	}
	table := newRouteTable(routes, generation)
	table.revision = revision
	g.table.Store(table)
	if old != nil {
		for _, gone := range old.routes {
			if current := table.byUID[gone.UID]; current == nil || current.state.base != gone.state.base {
				gone.state.base.CloseIdleConnections()
			}
			if !labels[gone.label()] {
				g.metrics.breakerState.DeleteLabelValues(gone.label())
			}
		}
	}
	for _, rt := range routes {
		g.publishBreaker(rt)
	}
	g.limiter.retain(tenants)
	return table
}

// stateFor returns the runtime state for rt. previous is the state of the same
// UID in the active table, or nil for a UID that was not there.
func (g *gateway) stateFor(rt *route, previous *routeState) *routeState {
	if previous != nil && previous.serverName == rt.TLSServerName && previous.tlsEpoch == g.tlsEpoch {
		return previous
	}
	state := &routeState{serverName: rt.TLSServerName, tlsEpoch: g.tlsEpoch}
	if previous != nil {
		state.breaker = previous.breaker
	} else {
		state.breaker = &targetBreaker{threshold: g.cfg.failureThreshold, cooldown: g.cfg.cooldown, now: g.now}
	}
	state.base = g.newTargetTransport(rt.TLSServerName)
	state.transport = httptrace.TracedTransport(singleAttemptTransport{state.base})
	return state
}

func (g *gateway) watchRoutes(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = g.reloadRoutes() // failures are counted and logged; the last good table stays
		}
	}
}

// reloadTLS picks up rotated certificates and CA bundles. A failed read keeps
// the previous material. New target connections use the new material: a
// rotated certificate drops idle connections, and changed target roots rebuild
// the per-route transports while keeping every breaker.
func (g *gateway) reloadTLS() {
	g.installMu.Lock()
	defer g.installMu.Unlock()
	rebuild, dropIdle := false, false
	if g.cert != nil {
		changed, err := g.cert.reload()
		if err != nil {
			g.logger.Error("gateway TLS certificate reload failed; keeping the previous certificate", slog.String("error", err.Error()))
		}
		dropIdle = changed
	}
	if g.clientCAs != nil {
		if _, err := g.clientCAs.reload(); err != nil {
			g.logger.Error("client CA reload failed; keeping the previous trust", slog.String("error", err.Error()))
		}
	}
	if g.upstreamCAs != nil {
		changed, err := g.upstreamCAs.reload()
		if err != nil {
			g.logger.Error("target CA reload failed; keeping the previous trust", slog.String("error", err.Error()))
		}
		rebuild = changed
	}
	table := g.table.Load()
	if table == nil {
		return
	}
	switch {
	case rebuild:
		g.tlsEpoch++
		routes := make([]*route, 0, len(table.routes))
		for _, rt := range table.routes {
			next := *rt
			routes = append(routes, &next)
		}
		g.install(routes, table.revision) // same file, new transports
	case dropIdle:
		for _, rt := range table.routes {
			rt.state.base.CloseIdleConnections()
		}
	}
}

func (g *gateway) watchTLS(ctx context.Context, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			g.reloadTLS()
		}
	}
}

// statusWriter records the status for metrics. Unwrap keeps
// http.ResponseController operations (flush, hijack, deadlines) working.
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (w *statusWriter) WriteHeader(status int) {
	if w.status == 0 && status >= 200 {
		w.status = status
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(body []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(body)
}

func (w *statusWriter) Flush() { _ = http.NewResponseController(w.ResponseWriter).Flush() }

func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *statusWriter) statusOr(fallback int) int {
	if w.status == 0 {
		return fallback
	}
	return w.status
}

func newHTTPServer(handler http.Handler, tlsConfig *tls.Config) *http.Server {
	return &http.Server{
		Handler:           handler,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       60 * time.Second,
		// No ReadTimeout or WriteTimeout: Streamable HTTP and SSE streams are
		// long-lived, and the sidecar owns request deadlines.
	}
}

// serve runs srv on listener until ctx is cancelled, then stops accepting and
// gives in-flight requests up to grace to finish.
func serve(ctx context.Context, srv *http.Server, listener net.Listener, grace time.Duration) error {
	errs := make(chan error, 1)
	go func() {
		if srv.TLSConfig != nil {
			errs <- srv.ServeTLS(listener, "", "")
		} else {
			errs <- srv.Serve(listener)
		}
	}()
	select {
	case err := <-errs:
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), grace)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close() // grace expired: end the remaining streams
		return err
	}
	return nil
}
