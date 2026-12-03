package tests

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"

	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"
)

// appRequest starts a request span from a provider of the application's own,
// which isn't the global provider, as frameworks with their own tracing do.
func appRequest(t *testing.T) (context.Context, trace.Span, *tracetest.SpanRecorder) {
	t.Helper()
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	t.Cleanup(func() { _ = provider.Shutdown(context.Background()) })
	ctx, span := provider.Tracer("app").Start(context.Background(), "request")
	return ctx, span, spans
}

// assertChildOf checks that the app's provider, not the global one, recorded
// the LLM span named name as a child of request.
func assertChildOf(t *testing.T, request trace.Span, app, global *tracetest.SpanRecorder, name string) {
	t.Helper()
	if n := len(global.Ended()); n != 0 {
		t.Errorf("the global provider recorded %d spans, want 0", n)
	}
	ended := app.Ended()
	if len(ended) != 1 || ended[0].Name() != name {
		t.Fatalf("the app's provider recorded %v, want just %s", ended, name)
	}
	if got, want := ended[0].Parent().SpanID(), request.SpanContext().SpanID(); got != want {
		t.Errorf("%s's parent is %v, want the request span %v", name, got, want)
	}
}

func TestTraceJoinsTheCallersProvider(t *testing.T) {
	global := recordSpans(t)
	ctx, request, app := appRequest(t)
	defer request.End()

	mock := &providers.MockProvider{Result: providers.CallResult{InputTokens: 10, OutputTokens: 20}}
	if _, err := otellix.Trace(ctx, mock, providers.CallParams{Model: "gpt-4o"}, otellix.WithProvider("openai")); err != nil {
		t.Fatal(err)
	}

	assertChildOf(t, request, app, global, "llm.call")
}

func TestTraceStreamJoinsTheCallersProvider(t *testing.T) {
	global := recordSpans(t)
	ctx, request, app := appRequest(t)
	defer request.End()

	mock := &providers.MockProvider{ProviderName: "openai"}
	stream, err := otellix.TraceStream(ctx, mock, providers.CallParams{Model: "gpt-4o"})
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := stream.Recv(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}

	assertChildOf(t, request, app, global, "llm.call.stream")
}
