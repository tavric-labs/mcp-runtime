// Package events defines the platform event envelope shared by the MCP
// gateway, ingest and the processor.
//
// Envelope carries timestamp, trace id, source, event type and a raw JSON
// payload; NewEnvelope validates required fields. MCPRequest is the typed audit
// payload for a proxied MCP call.
//
// Bus is the process-local publish/subscribe point each service owns. A
// publisher builds an Envelope and calls Publish; subscribers decide what
// happens next. Delivery to ingest is the eventsink.Ingest subscriber, so
// audit happens because the event exists, not because the publisher knows
// about ingest or Kafka.
package events
