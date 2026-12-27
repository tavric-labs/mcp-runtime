package main

import (
	"context"

	"mcp-runtime/pkg/events"
	"mcp-runtime/pkg/eventsink"
)

// The gateway owns one process-local event bus. Request handling publishes an
// envelope on it and returns; audit delivery is a subscriber (events.Ingest)
// that queues the envelope and posts it to the ingest service off the request
// path. Tests may preset s.events to observe publications directly.

// eventBus returns the gateway's bus, building it on first use with the ingest
// subscriber attached when an ingest URL is configured.
func (s *gatewayServer) eventBus() *events.Bus {
	s.eventsOnce.Do(func() {
		if s.events != nil {
			return
		}
		s.events = events.NewBus()
		if s.analyticsURL != "" {
			s.events.Subscribe(s.auditSubscriber())
		}
	})
	return s.events
}

// auditSubscriber returns the subscriber that delivers events to ingest.
func (s *gatewayServer) auditSubscriber() *eventsink.Ingest {
	s.auditOnce.Do(func() {
		cfg := eventsink.IngestConfig{
			Name:      "gateway",
			URL:       s.analyticsURL,
			APIKey:    s.apiKey,
			Client:    s.httpClient,
			QueueSize: analyticsQueueSize,
			Workers:   analyticsWorkerCount,
			Timeout:   analyticsEmitTimeout,
			Observer:  gatewayAuditObserver{metrics: s.metrics},
		}
		if s.analyticsToken != nil {
			cfg.Token = s.analyticsToken.Token
		}
		s.audit = eventsink.NewIngest(cfg)
	})
	return s.audit
}

// gatewayAuditObserver records undelivered events in the gateway's metrics.
type gatewayAuditObserver struct{ metrics *gatewayMetrics }

func (o gatewayAuditObserver) EventDropped() { o.metrics.recordAnalyticsDrop() }
func (o gatewayAuditObserver) EventDeliveryFailed(reason string) {
	o.metrics.recordAnalyticsEmitFailure(reason)
}

func (s *gatewayServer) startAnalyticsDispatcher() {
	if s.analyticsURL == "" {
		return
	}
	s.auditSubscriber().Start()
}

func (s *gatewayServer) stopAnalyticsDispatcher() {
	s.auditSubscriber().Close()
}

// publishEvent publishes one event on the gateway bus. Subscribers run before
// it returns and must not block.
func (s *gatewayServer) publishEvent(ctx context.Context, event events.Envelope) {
	s.eventBus().Publish(ctx, event)
}
