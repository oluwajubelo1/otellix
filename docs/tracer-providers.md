# Tracer Providers

Otellix records each LLM call as an OpenTelemetry span. This guide explains which **tracer provider** records those spans, why that matters when your app or framework traces with a provider of its own, and what to check when spans don't arrive where you expect.

Related guides:

- [Architecture](architecture.md): how spans and metrics are exported.
- [Middleware & Identity](middleware.md): the Gin, Echo and Fiber middleware.
- [SDK Middleware](sdk-middleware.md): tracing OpenAI and Anthropic SDK clients.

---

## What a tracer provider is

A tracer provider is the part of OpenTelemetry that decides what happens to spans: which exporter sends them (OTLP, stdout, Jaeger, a hosted backend), how many are sampled, and what resource (service name, version) they're tagged with. Every span is started from a provider, and it's exported by that provider.

Most Go apps create one provider and make it the **global** provider:

```go
tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter))
otel.SetTracerProvider(tp)
```

Until something calls `otel.SetTracerProvider`, the global provider is a **no-op**: spans started from it are never recorded or exported.

Not every app works this way. Some frameworks trace with a provider of their own and never set the global one. Laravel Go, for example, starts request, query and job spans from its own provider. An app can also keep several providers, such as one per tenant or one for a separate backend.

## How Otellix picks a provider

When Otellix starts a span, it looks at the `context.Context` you passed in:

1. **If the context holds a recording span**, meaning a span that a provider is recording right now, such as your request span, Otellix starts its span from that span's provider. The LLM span becomes a child of your span and is exported with it, in the same trace and to the same backend.
2. **Otherwise**, Otellix uses the global provider.

| What's in the context | Provider Otellix uses | Result |
| --- | --- | --- |
| A span your code, framework or tracing middleware started | That span's provider | The LLM span is a child of your span, in the same trace and backend |
| No span (e.g. `context.Background()`) | The global provider | A new trace, or nothing if no global provider is set |
| Only an incoming trace ID, from propagation, with no span started yet | The global provider | The LLM span continues the incoming trace |
| A span that wasn't sampled | The global provider | With the default parent-based sampler, the LLM span isn't recorded either, like its parent |

This applies everywhere Otellix starts a span:

- `otellix.Trace` and `otellix.TraceStream`;
- the [SDK middleware](sdk-middleware.md) for the OpenAI and Anthropic SDKs, which uses the context of each SDK request;
- the `http.request` span of the Gin, Echo and Fiber [middleware](middleware.md).

The [LangChainGo handler](integrations.md) records on the span already in the context. It only starts its own span when there isn't a recording one, and then it uses the global provider.

> **Changed in v1.8.0:** Otellix used to start every span from the global provider. In an app whose spans came from a provider of its own, with no global provider set, Otellix's spans were dropped. With both set, LLM spans went to the global provider and were exported apart from the request they belonged to.

## Example: an app with its own provider

This app traces with its own provider and never sets the global one:

```go
package main

import (
	"context"
	"log"

	"go.opentelemetry.io/otel/exporters/stdout/stdouttrace"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/openai"
)

func main() {
	exporter, err := stdouttrace.New(stdouttrace.WithPrettyPrint())
	if err != nil {
		log.Fatal(err)
	}
	// The app's own provider. Note there's no otel.SetTracerProvider(tp).
	tp := sdktrace.NewTracerProvider(sdktrace.WithBatcher(exporter))
	defer func() { _ = tp.Shutdown(context.Background()) }()

	// The app's span for this piece of work, e.g. an HTTP request.
	ctx, span := tp.Tracer("my-app").Start(context.Background(), "summarise-ticket")
	defer span.End()

	// Pass the context that holds the span into Otellix. openai.New reads
	// OPENAI_API_KEY from the environment.
	provider := openai.New()
	_, err = otellix.Trace(ctx, provider, providers.CallParams{
		Model:    "gpt-4o-mini",
		Messages: []providers.Message{{Role: "user", Content: "Summarise this ticket..."}},
	})
	if err != nil {
		log.Fatal(err)
	}
}
```

The `llm.call` span is printed as a child of `summarise-ticket`, with the same trace ID. Before this change it went to the global no-op provider and was lost.

The one thing to get right is **passing the context that holds your span**. If you pass `context.Background()` instead, Otellix can't see your span, falls back to the global provider, and the LLM call won't appear in your trace.

## Middleware order

The Gin, Echo and Fiber middleware start an `http.request` span and pass a context holding it to your handlers. If a tracing middleware that runs earlier has already started a span, such as `otelgin`, `otelecho` or `otelhttp` configured with its own provider, Otellix's span joins that span's provider.

So register Otellix's middleware **after** your tracing middleware:

```go
r := gin.New()
r.Use(otelgin.Middleware("my-service", otelgin.WithTracerProvider(tp))) // tracing first
r.Use(middleware.GinMiddleware())                                       // then Otellix
```

The resulting trace is your request span, with Otellix's `http.request` inside it and each `llm.call` inside that.

With the Fiber middleware, an earlier middleware passes its span on with `c.SetContext(ctx)`. Fiber is a separate module, so you need `middleware/fiber` v0.2.0 or later for this behaviour.

## Metrics aren't affected

Metrics, such as `otellix.llm.cost.usd` and `otellix.llm.tokens.input`, have no span to follow, so Otellix always records them with the **global meter provider**. If your app doesn't set one, Otellix's metrics go nowhere, even when its spans arrive. Set one with `otel.SetMeterProvider`, for example from the Prometheus exporter:

```go
exp, err := exporters.NewPrometheusExporter()
if err != nil {
	log.Fatal(err)
}
otel.SetMeterProvider(exp.MeterProvider())
```

## The dev printer

The one-line `[otellix]` summary from `SetupDev`, `SetupDevConsole` and `RegisterDevPrinter` is printed by Otellix itself, so it appears whichever provider records the span.

The raw span JSON from `SetupDev` is different. `SetupDev` sets a stdout provider as the global provider, so it only prints spans that go to the global provider. If your context holds a span from a provider of your own, the LLM span goes there instead, and `SetupDev` won't print its JSON. Look for it in your provider's exporter, or use `SetupDevConsole` for just the summary.

## Troubleshooting

**LLM spans don't appear anywhere.**
Otellix found no recording span in the context and fell back to the global provider, which isn't set. Either pass the context that holds your request span into `Trace`, or set a global provider with `otel.SetTracerProvider`.

**LLM spans appear as a separate trace, not inside the request.**
The context you passed didn't hold the request span. Common causes:

- calling `Trace` with `context.Background()` or `context.TODO()` instead of the request's context;
- starting a goroutine with a fresh context instead of passing the request's context on;
- registering Otellix's middleware before your tracing middleware, so its `http.request` span starts before your request span exists.

**LLM spans appear in a different backend from the request.**
You're on a version from before this change, which always used the global provider. Upgrade Otellix, and `middleware/fiber` to v0.2.0 or later if you use Fiber.

**`SetupDev` prints the request span but not the LLM span, or neither.**
Your spans come from a provider of your own, not the global stdout provider that `SetupDev` sets. See [The dev printer](#the-dev-printer).

**Spans arrive but metrics don't.**
Metrics always use the global meter provider. See [Metrics aren't affected](#metrics-arent-affected).
