package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	_ "go.uber.org/automaxprocs" // align GOMAXPROCS with container CPU quota

	"mcp-runtime/pkg/telemetry"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("mcp-central-gateway failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}
	gw, err := newGateway(cfg, prometheus.DefaultRegisterer, logger)
	if err != nil {
		return err
	}
	// The first load must succeed: there is no last good table to fall back to.
	if err := gw.reloadRoutes(); err != nil {
		return errors.New("initial route table load failed: " + err.Error())
	}

	shutdownTracer, err := telemetry.InitTracer("mcp-central-gateway")
	if err != nil {
		logger.Warn("otel init failed", slog.String("error", err.Error()))
	} else {
		defer func() {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_ = shutdownTracer(ctx)
		}()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go gw.watchRoutes(ctx, cfg.reloadInterval)
	if gw.cert != nil || gw.upstreamCAs != nil {
		go gw.watchTLS(ctx, cfg.tlsReloadInterval)
	}

	listener, err := net.Listen("tcp", ":"+cfg.port)
	if err != nil {
		return err
	}
	metricsListener, err := net.Listen("tcp", ":"+cfg.metricsPort)
	if err != nil {
		return err
	}
	// The metrics port also serves /health, /ready and /routes/status in plain
	// HTTP, because kubelet probes and the operator cannot present the pinned
	// client certificate in mTLS mode.
	metricsServer := newHTTPServer(gw.opsHandler(), nil)
	metricsServer.WriteTimeout = 15 * time.Second

	logger.Info("mcp-central-gateway listening", slog.String("port", cfg.port), slog.String("metrics_port", cfg.metricsPort), slog.Bool("mtls", cfg.mtls()))
	errs := make(chan error, 2)
	go func() { errs <- serve(ctx, metricsServer, metricsListener, cfg.shutdownGrace) }()
	go func() {
		errs <- serve(ctx, newHTTPServer(gw.handler(), gw.serverTLSConfig()), listener, cfg.shutdownGrace)
	}()
	var failure error
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil && !errors.Is(err, http.ErrServerClosed) && failure == nil {
			failure = err
			stop() // one listener failed: shut the other down too
		}
	}
	return failure
}

func (g *gateway) opsHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("/metrics", promhttp.InstrumentMetricHandler(prometheus.DefaultRegisterer,
		promhttp.HandlerFor(prometheus.DefaultGatherer, promhttp.HandlerOpts{EnableOpenMetrics: true})))
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	mux.HandleFunc("/ready", g.serveReady)
	mux.HandleFunc("GET /routes/status", g.serveRoutesStatus)
	return mux
}
