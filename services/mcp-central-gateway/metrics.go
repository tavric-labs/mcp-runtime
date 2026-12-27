package main

import (
	"strconv"
	"time"

	"github.com/prometheus/client_golang/prometheus"
)

// Request outcomes. All but outcomeForwarded are produced by this gateway.
const (
	outcomeForwarded         = "forwarded"
	outcomeRouteNotFound     = "route_not_found"
	outcomeTenantLimit       = "tenant_limit_exceeded"
	outcomeTargetUnavailable = "target_unavailable"
	outcomeTargetUnreachable = "target_unreachable"
	outcomeUntrustedProxy    = "untrusted_proxy"
	// outcomeClientClosed marks a request the client abandoned before the
	// target answered. It is not a target failure and not an edge denial.
	outcomeClientClosed = "client_closed"
)

type gatewayMetrics struct {
	requests          *prometheus.CounterVec
	inFlight          *prometheus.GaugeVec
	breakerState      *prometheus.GaugeVec
	tableGeneration   prometheus.Gauge
	tableRevision     *prometheus.GaugeVec
	lastReloadSuccess prometheus.Gauge
	lastReloadTime    prometheus.Gauge
	reloadErrors      prometheus.Counter
}

func newGatewayMetrics(registerer prometheus.Registerer) *gatewayMetrics {
	m := &gatewayMetrics{
		requests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "mcp_central_gateway_requests_total",
			Help: "Requests handled by the central gateway by tenant, route (namespace/name), outcome and status class.",
		}, []string{"tenant", "route", "outcome", "status_class"}),
		inFlight: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "mcp_central_gateway_in_flight_requests",
			Help: "Admitted requests currently in flight per tenant on this replica, including open streams.",
		}, []string{"tenant"}),
		breakerState: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "mcp_central_gateway_breaker_state",
			Help: "Target breaker state per route (namespace/name): 0 closed, 1 open, 2 half-open.",
		}, []string{"route"}),
		tableGeneration: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "mcp_central_gateway_route_table_generation",
			Help: "Generation of the active route table; it increases on every activated table.",
		}),
		tableRevision: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Name: "mcp_central_gateway_route_table_revision_info",
			Help: "Revision (sha256 of the routes file bytes) of the active route table; the value is always 1.",
		}, []string{"revision"}),
		lastReloadSuccess: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "mcp_central_gateway_route_table_last_reload_success",
			Help: "1 when the last route table load was activated, 0 when it was rejected and the previous table stayed active.",
		}),
		lastReloadTime: prometheus.NewGauge(prometheus.GaugeOpts{
			Name: "mcp_central_gateway_route_table_last_success_timestamp_seconds",
			Help: "Unix timestamp of the last activated route table.",
		}),
		reloadErrors: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "mcp_central_gateway_route_table_reload_errors_total",
			Help: "Route table loads that were rejected or could not be read.",
		}),
	}
	registerer.MustRegister(m.requests, m.inFlight, m.breakerState, m.tableGeneration, m.tableRevision, m.lastReloadSuccess, m.lastReloadTime, m.reloadErrors)
	return m
}

func (m *gatewayMetrics) recordRequest(rt *route, outcome string, status int) {
	tenant, label := "", ""
	if rt != nil {
		tenant, label = rt.Tenant, rt.label()
	}
	m.requests.WithLabelValues(tenant, label, outcome, statusClass(status)).Inc()
}

func (m *gatewayMetrics) recordReload(generation uint64, revision string, at time.Time) {
	m.tableGeneration.Set(float64(generation))
	m.tableRevision.Reset()
	m.tableRevision.WithLabelValues(revision).Set(1)
	m.lastReloadSuccess.Set(1)
	m.lastReloadTime.Set(float64(at.Unix()))
}

func (m *gatewayMetrics) recordReloadFailure() {
	m.lastReloadSuccess.Set(0)
	m.reloadErrors.Inc()
}

func statusClass(status int) string {
	if status < 100 || status > 599 {
		return "unknown"
	}
	return strconv.Itoa(status/100) + "xx"
}
