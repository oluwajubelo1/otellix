package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	echo "github.com/labstack/echo/v4"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
)

// tracerProviders returns the global provider's span recorder, and a provider of
// the application's own with its recorder, as frameworks with their own
// tracing have.
func tracerProviders(t *testing.T) (global *tracetest.SpanRecorder, app trace.TracerProvider, appSpans *tracetest.SpanRecorder) {
	t.Helper()
	global = tracetest.NewSpanRecorder()
	globalProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(global))
	previous := otel.GetTracerProvider()
	otel.SetTracerProvider(globalProvider)

	appSpans = tracetest.NewSpanRecorder()
	appProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(appSpans))
	t.Cleanup(func() {
		otel.SetTracerProvider(previous)
		_ = globalProvider.Shutdown(context.Background())
		_ = appProvider.Shutdown(context.Background())
	})
	return global, appProvider, appSpans
}

// callLLM makes an LLM call with ctx, as a handler would.
func callLLM(t *testing.T, ctx context.Context) {
	t.Helper()
	mock := &providers.MockProvider{Result: providers.CallResult{InputTokens: 10, OutputTokens: 20}}
	if _, err := otellix.Trace(ctx, mock, providers.CallParams{Model: "gpt-4o"}, otellix.WithProvider("openai")); err != nil {
		t.Errorf("Trace: %v", err)
	}
}

// assertOneTrace checks that the app's provider recorded the LLM call inside
// the middleware's span, inside the app's request span, and that the global
// provider recorded nothing.
func assertOneTrace(t *testing.T, global, app *tracetest.SpanRecorder) {
	t.Helper()
	if n := len(global.Ended()); n != 0 {
		t.Errorf("the global provider recorded %d spans, want 0", n)
	}
	ended := app.Ended()
	if len(ended) != 3 {
		t.Fatalf("the app's provider recorded %d spans, want llm.call, http.request and request", len(ended))
	}
	llm, middleware, request := ended[0], ended[1], ended[2]
	if llm.Name() != "llm.call" || middleware.Name() != "http.request" || request.Name() != "request" {
		t.Fatalf("the app's provider recorded %s, %s and %s, want llm.call, http.request and request", llm.Name(), middleware.Name(), request.Name())
	}
	if llm.Parent().SpanID() != middleware.SpanContext().SpanID() {
		t.Errorf("llm.call isn't a child of http.request")
	}
	if middleware.Parent().SpanID() != request.SpanContext().SpanID() {
		t.Errorf("http.request isn't a child of the app's request span")
	}
}

func TestGinMiddlewareJoinsTheAppsProvider(t *testing.T) {
	gin.SetMode(gin.TestMode)
	global, app, appSpans := tracerProviders(t)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		ctx, span := app.Tracer("app").Start(c.Request.Context(), "request")
		defer span.End()
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	})
	r.Use(GinMiddleware())
	r.GET("/", func(c *gin.Context) { callLLM(t, c.Request.Context()) })

	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	assertOneTrace(t, global, appSpans)
}

func TestEchoMiddlewareJoinsTheAppsProvider(t *testing.T) {
	global, app, appSpans := tracerProviders(t)

	e := echo.New()
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			ctx, span := app.Tracer("app").Start(c.Request().Context(), "request")
			defer span.End()
			c.SetRequest(c.Request().WithContext(ctx))
			return next(c)
		}
	})
	e.Use(EchoMiddleware())
	e.GET("/", func(c echo.Context) error {
		callLLM(t, c.Request().Context())
		return nil
	})

	e.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

	assertOneTrace(t, global, appSpans)
}
