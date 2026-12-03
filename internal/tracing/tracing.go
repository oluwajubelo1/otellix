// Package tracing picks the tracer that Otellix starts its spans with.
package tracing

import (
	"context"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/trace"
)

// Tracer returns the tracer named name from the provider that started the
// span in ctx, so a span started with it joins that span's trace and is
// exported with it. This matters when an application traces with a provider
// of its own rather than OpenTelemetry's global one: a span from the global
// provider would be dropped if the global provider is a no-op, or exported
// separately from its parent if it isn't.
//
// When ctx has no recording span, Tracer returns the global provider's
// tracer. That includes a context that only carries the trace ID of an
// incoming request: its span records nothing and has no provider, but a span
// started from the global provider still continues that trace.
func Tracer(ctx context.Context, name string) trace.Tracer {
	if span := trace.SpanFromContext(ctx); span.IsRecording() {
		return span.TracerProvider().Tracer(name)
	}
	return otel.Tracer(name)
}
