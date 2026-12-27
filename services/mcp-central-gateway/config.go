package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/spiffe/go-spiffe/v2/spiffeid"
)

const defaultVerifiedSPIFFEHeader = "X-MCP-Verified-SPIFFE-ID"

// config is the validated process configuration. Tenant limits are already
// divided by the replica count: there is no shared store in the default
// install, so each replica enforces its share.
type config struct {
	port, metricsPort string
	routesFile        string
	reloadInterval    time.Duration

	tenantMaxInFlight int // 0 disables
	tenantRate        int // tokens per second; 0 disables
	tenantBurst       int

	failureThreshold      int
	cooldown              time.Duration
	responseHeaderTimeout time.Duration
	shutdownGrace         time.Duration

	tlsCertFile, tlsKeyFile, tlsClientCAFile string
	trustedProxySPIFFE                       string
	verifiedHeader                           string
	upstreamCAFile                           string
	tlsReloadInterval                        time.Duration

	now func() time.Time // test clock; nil means time.Now
}

// mtls reports whether the listener requires the pinned ingress identity.
func (c config) mtls() bool { return c.trustedProxySPIFFE != "" }

func loadConfig(getenv func(string) string) (config, error) {
	var problems []string
	str := func(key, fallback string) string {
		if value := strings.TrimSpace(getenv(key)); value != "" {
			return value
		}
		return fallback
	}
	integer := func(key string, fallback, minimum int) int {
		raw := strings.TrimSpace(getenv(key))
		if raw == "" {
			return fallback
		}
		value, err := strconv.Atoi(raw)
		if err != nil || value < minimum {
			problems = append(problems, fmt.Sprintf("%s must be an integer >= %d", key, minimum))
			return fallback
		}
		return value
	}
	duration := func(key string, fallback time.Duration) time.Duration {
		raw := strings.TrimSpace(getenv(key))
		if raw == "" {
			return fallback
		}
		value, err := time.ParseDuration(raw)
		if err != nil || value <= 0 {
			problems = append(problems, key+" must be a positive duration")
			return fallback
		}
		return value
	}

	cfg := config{
		port:                  str("PORT", "8092"),
		metricsPort:           str("METRICS_PORT", "9104"),
		routesFile:            str("ROUTES_FILE", ""),
		reloadInterval:        duration("ROUTES_RELOAD_INTERVAL", 2*time.Second),
		failureThreshold:      integer("TARGET_FAILURE_THRESHOLD", 5, 1),
		cooldown:              duration("TARGET_COOLDOWN", 5*time.Second),
		responseHeaderTimeout: duration("TARGET_RESPONSE_HEADER_TIMEOUT", 30*time.Second),
		shutdownGrace:         duration("SHUTDOWN_GRACE", 25*time.Second),
		tlsCertFile:           str("TLS_CERT_FILE", ""),
		tlsKeyFile:            str("TLS_KEY_FILE", ""),
		tlsClientCAFile:       str("TLS_CLIENT_CA_FILE", ""),
		trustedProxySPIFFE:    str("TRUSTED_PROXY_SPIFFE_ID", ""),
		verifiedHeader:        str("VERIFIED_SPIFFE_HEADER", defaultVerifiedSPIFFEHeader),
		upstreamCAFile:        str("UPSTREAM_TLS_CA_FILE", ""),
		tlsReloadInterval:     duration("TLS_RELOAD_INTERVAL", time.Minute),
	}
	if cfg.routesFile == "" {
		problems = append(problems, "ROUTES_FILE is required")
	}

	replicas := integer("REPLICA_COUNT", 1, 0)
	if replicas < 1 {
		replicas = 1
	}
	perReplica := func(limit int) int {
		if limit <= 0 {
			return 0
		}
		return (limit + replicas - 1) / replicas
	}
	cfg.tenantMaxInFlight = perReplica(integer("TENANT_MAX_IN_FLIGHT", 256, 0))
	cfg.tenantRate = perReplica(integer("TENANT_RATE_PER_SECOND", 200, 0))
	cfg.tenantBurst = perReplica(integer("TENANT_RATE_BURST", 400, 0))
	if cfg.tenantRate > 0 && cfg.tenantBurst == 0 {
		cfg.tenantBurst = cfg.tenantRate
	}

	mtlsSettings := []string{cfg.tlsCertFile, cfg.tlsKeyFile, cfg.tlsClientCAFile, cfg.trustedProxySPIFFE}
	set := 0
	for _, value := range mtlsSettings {
		if value != "" {
			set++
		}
	}
	if set != 0 && set != len(mtlsSettings) {
		problems = append(problems, "TLS_CERT_FILE, TLS_KEY_FILE, TLS_CLIENT_CA_FILE and TRUSTED_PROXY_SPIFFE_ID must be set together or not at all")
	}
	if cfg.trustedProxySPIFFE != "" {
		if _, err := spiffeid.FromString(cfg.trustedProxySPIFFE); err != nil {
			problems = append(problems, "TRUSTED_PROXY_SPIFFE_ID is not a valid SPIFFE ID")
		}
	}
	if len(problems) > 0 {
		return config{}, errors.New(strings.Join(problems, "; "))
	}
	return cfg, nil
}
