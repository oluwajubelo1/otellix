package tracing

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// recorder returns a provider and the spans it records, shut down when the
// test ends.
func recorder(t *testing.T) (*sdktrace.TracerProvider, *tracetest.SpanRecorder) {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	return provider, spans
}

// useGlobal makes provider the global provider until the test ends.
func useGlobal(t *testing.T, provider trace.TracerProvider) {
	t.Helper()
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(provider)
	t.Cleanup(func() { otel.SetTracerProvider(previous) })
}

func TestTracerUsesTheProviderOfTheSpanInTheContext(t *testing.T) {
	global, globalSpans := recorder(t)
	useGlobal(t, global)
	app, appSpans := recorder(t)

	ctx, parent := app.Tracer("app").Start(context.Background(), "request")
	_, child := Tracer(ctx, "otellix").Start(ctx, "llm.call")
	child.End()
	parent.End()

	if n := len(globalSpans.Ended()); n != 0 {
		t.Fatalf("the global provider recorded %d spans, want 0", n)
	}
	ended := appSpans.Ended()
	if len(ended) != 2 || ended[0].Name() != "llm.call" {
		t.Fatalf("the app's provider recorded %v, want llm.call then request", ended)
	}
	if got, want := ended[0].Parent().SpanID(), parent.SpanContext().SpanID(); got != want {
		t.Errorf("llm.call's parent is %v, want the request span %v", got, want)
	}
}

func TestTracerUsesTheGlobalProviderWithoutASpan(t *testing.T) {
	global, globalSpans := recorder(t)
	useGlobal(t, global)

	_, span := Tracer(context.Background(), "otellix").Start(context.Background(), "llm.call")
	span.End()

	if n := len(globalSpans.Ended()); n != 1 {
		t.Fatalf("the global provider recorded %d spans, want 1", n)
	}
}

func TestTracerContinuesAnIncomingTraceWithTheGlobalProvider(t *testing.T) {
	global, globalSpans := recorder(t)
	useGlobal(t, global)

	// A context with only the trace ID of an incoming request, as propagation
	// leaves it. Its span records nothing, and its provider is a no-op.
	remote := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{1},
		SpanID:     trace.SpanID{2},
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	})
	ctx := trace.ContextWithRemoteSpanContext(context.Background(), remote)

	_, span := Tracer(ctx, "otellix").Start(ctx, "llm.call")
	span.End()

	ended := globalSpans.Ended()
	if len(ended) != 1 {
		t.Fatalf("the global provider recorded %d spans, want 1", len(ended))
	}
	if ended[0].SpanContext().TraceID() != remote.TraceID() || ended[0].Parent().SpanID() != remote.SpanID() {
		t.Errorf("llm.call is in trace %v with parent %v, want trace %v with parent %v",
			ended[0].SpanContext().TraceID(), ended[0].Parent().SpanID(), remote.TraceID(), remote.SpanID())
	}
}
