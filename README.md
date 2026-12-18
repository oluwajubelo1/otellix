# Otellix

**Stop the LLM Bill Shock. Cost tracking and per-user budgets for LLM calls in Go, built on OpenTelemetry.**

![A per-user budget refusing an LLM call before it's sent](assets/demo.gif)

*Real Anthropic calls: alice's fourth call is refused before it's sent, and bob still gets an answer. Try it with `go run ./examples/budget-guardrail`, which uses a mock provider when there's no API key.*

[![CI](https://github.com/oluwajubelo1/otellix/actions/workflows/ci.yml/badge.svg)](https://github.com/oluwajubelo1/otellix/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/oluwajubelo1/otellix.svg)](https://pkg.go.dev/github.com/oluwajubelo1/otellix)
[![Go Report Card](https://goreportcard.com/badge/github.com/oluwajubelo1/otellix)](https://goreportcard.com/report/github.com/oluwajubelo1/otellix)
[![License: MIT](https://img.shields.io/badge/License-MIT-yellow.svg)](https://opensource.org/licenses/MIT)


---

### 💸 The Problem: "Bill Shock" is Real
Most LLM observability tools tell you what you spent *after* the money is gone. In production, a recursive prompt loop or a single "power user" can rack up thousands in costs before your billing alerts even trigger. 

**Otellix is different.** It brings real-time cost enforcement to the application layer.

---

## ⚡ Key Features

- **🧩 One-Line SDK Middleware**: Already using the official OpenAI or Anthropic Go SDK? Add `option.WithMiddleware(otellixopenai.Middleware(...))` and every call is traced, costed and budgeted. Your calls don't change.
- **🤖 Agent Runs**: Start a run with `otellix.StartRun` when your agent takes on a task, and every call it makes goes in one trace, under a span for the run, with what the run cost in all. Give the run a limit on cost or on calls, and an agent stuck in a loop is stopped before its next call is sent. Sub-agents count towards the limits of the agent that started them.
- **⛓️ LangChainGo Integration**: Drop-in `callbacks.Handler` for LangChainGo. Automatic token, cost, and span capture for chains.
- **🔌 Automatic Attribution**: Capture `user_id` and `project_id` with Gin, Echo or Fiber middleware, from your auth or a verified JWT. No more manual context plumbing, and no way for callers to forge their way past a budget.
- **🧱 Laravel Go Package**: Add `otellixlaravel.New()` to your Laravel Go app. Every call is charged to the signed-in user, limited by budgets you set in `.env`, shared by every server through your app's Redis, and traced inside the request that made it. A call over budget answers *429 Too Many Requests*, as Laravel's rate limits do, and dispatches a `BudgetExceeded` event for your listeners. `laravel otellix:spend` shows who has spent the most, and what's left of their limits. To try it first, run the [demo app](https://github.com/oluwajubelo1/laravel-go-otellix-demo), which needs only Go. If a coding agent writes your code, `npx skills add oluwajubelo1/otellix` gives it Otellix's [agent skill](docs/laravel-go.md#with-a-coding-agent), which teaches it to set the package up.
- **🗄️ Redis Budget Store**: Distributed budget enforcement for high-availability production clusters, on one Redis server, Sentinel or a Redis Cluster.
- **🚀 Go-Native**: Needs Go 1.23 or later. Streams are Go iterators, and tracing uses OpenTelemetry's Go SDK.
- **📊 Built on OpenTelemetry**: Spans and metrics go to any OpenTelemetry backend, such as Jaeger, Honeycomb, Prometheus or Grafana. They carry the names of OpenTelemetry's [GenAI semantic conventions](#-standardized-otel-attributes), which are still in development, and by default Otellix's original `llm.*` names as well.
- **💎 Prompt Caching ROI**: Track exactly how much you save with Anthropic/OpenAI prompt caching.

---

## 🚀 Quick Start

```bash
go get github.com/oluwajubelo1/otellix
```

### 🕹️ Try it Locally (Docker)
Want to see the full stack (Prometheus + Grafana) in action? Run our one-liner demo:
```bash
curl -sL https://raw.githubusercontent.com/oluwajubelo1/otellix/main/scripts/demo.sh | bash
```

Grafana has two dashboards: one on Otellix's original metrics, and one on the OpenTelemetry GenAI conventions' metrics.

---

### 1. Simple Tracing
Wrap your provider calls to get instant cost attribution and standard OTel spans.

```go
p := openai.New()
result, err := otellix.Trace(ctx, p, params,
    otellix.WithUserID("user_456"),
)
```

### 2. LangChainGo Integration
Just add the Otellix handler to your LLM configuration.

```go
import "github.com/oluwajubelo1/otellix/integrations/langchaingo"

handler := langchaingo.NewOtellixHandler(
	langchaingo.WithProvider("openai"), // required for accurate costs
	langchaingo.WithModel("gpt-4o"),
)
p, _ := openai.New(openai.WithCallback(handler))

// Automatically captures token usage, cost, and spans.
res, err := p.GenerateContent(ctx, parts)
```

The handler records its attributes on a span in the context, or creates its
own span if none exists, so telemetry is always captured. Set
`WithProvider`/`WithModel` (LangChainGo doesn't expose them in its callbacks)
to enable cost tracking.

### 3. Middleware Attribution
Stop manually passing IDs. The middleware puts each request's user and project on the context, so every LLM call made while handling it is attributed.

```go
import otellixmw "github.com/oluwajubelo1/otellix/middleware"

r := gin.Default()
r.Use(authMiddleware) // your auth: c.Set("user_id", ...), c.Set("org_id", ...)
r.Use(otellixmw.GinMiddleware(
    otellixmw.WithUserFromContext("user_id"),
    otellixmw.WithProjectFromContext("org_id"),
))
```

Budgets only apply limits to verified identity, so a caller can't dodge a per-user limit by forging a new user ID. See [Verified Identity & Budgets](docs/verified-identity.md).

### 4. Local Development
Two dev modes help you see traces while building:

```go
shutdown := otellix.SetupDev()        // (1) Pretty summary + raw OTel span JSON
defer shutdown()

shutdown := otellix.SetupDevConsole() // (2) Pretty summary only — clean terminal
defer shutdown()
```

- **`SetupDev()`** configures an OpenTelemetry stdout trace exporter (human-readable summary **and** the raw span JSON) — best for inspecting the exact span payload.
- **`SetupDevConsole()`** prints only the one-line `[otellix]` summary per call and leaves your existing `TracerProvider` untouched — ideal for demos and presentations.
- `RegisterDevPrinter()` enables just the summary printer when you already have your own `TracerProvider` configured.

---

## 📊 Standardized OTel Attributes
Otellix records the names of the [OpenTelemetry GenAI semantic conventions](https://github.com/open-telemetry/semantic-conventions-genai) on its spans and metrics, such as the `gen_ai.client.inference.duration` histogram, so tools built for them can read Otellix's telemetry. By default it also records its original `llm.*` names and `otellix.llm.*` metrics, so dashboards built on them keep working:

| GenAI conventions | Original | Description |
|---|---|---|
| `gen_ai.provider.name` | `llm.provider` | The LLM provider (`openai`, `anthropic`, `gcp.gemini`, etc.) |
| `gen_ai.request.model` | `llm.model` | The model used (e.g. `claude-sonnet-4-6`) |
| `gen_ai.usage.input_tokens` / `gen_ai.usage.output_tokens` | `llm.input_tokens` / `llm.output_tokens` | Token usage for the call. The conventions' input tokens include cached tokens. |
| `gen_ai.usage.cache_read.input_tokens` | `llm.cache_read_tokens` | Tokens served from provider cache (Savings!) |
| `otellix.cost.usd` | `llm.cost_usd` | Real-time USD cost of the call |
| `user.id` | `llm.user_id` | The user the call is charged to |

Call `otellix.SetSemanticConventions(otellix.SemConvGenAI)`, or set `OTELLIX_SEMCONV=gen_ai`, to record only the conventions' names. See [Semantic Conventions](docs/semantic-conventions.md) for every span and metric name, and how to move your dashboards.

---

## 🏗️ Supported Providers

**Provider wrappers** (drop-in `Call`/`Stream`):

- **Anthropic**: Claude Opus/Sonnet/Haiku families with full **Prompt Caching** metrics.
- **OpenAI**: GPT-5.x, GPT-4.x, o-series, gpt-oss with caching support.
- **Google Gemini**: Gemini 3.x, 2.5, 2.0 & 1.5 Pro/Flash.
- **Ollama**: Local models with zero-dependency streaming.

**Pricing-only support** (built-in cost table for `llm.cost_usd`; bring your own provider/API): Kimi (Moonshot), DeepSeek, Qwen, GLM, ERNIE, Hunyuan, Mistral, Grok, plus every model above — 130+ models total. See [docs/providers.md](docs/providers.md).

---

## 📖 Deep Dives
*   [**Architecture**](docs/architecture.md) — How Otellix fits into the OTel ecosystem.
*   [**Semantic Conventions**](docs/semantic-conventions.md) — The OpenTelemetry GenAI names Otellix records on spans and metrics, choosing them or the original names, and moving your dashboards.
*   [**Tracer Providers**](docs/tracer-providers.md) — Which provider records Otellix's spans, and using Otellix in apps that trace with their own.
*   [**Budget Guardrails**](docs/budget-guardrails.md) — Limits, fallback actions, a hook for calls over a limit, seeing what's been spent, Redis & InMemory stores.
*   [**Budget Reservations & Cost Estimates**](docs/budget-reservations.md) — Keeping concurrent calls within a limit, and how costs are estimated.
*   [**Budget Windows**](docs/budget-windows.md) — Rolling, daily and monthly budgets, time zones and resets.
*   [**Agent Runs**](docs/agent-runs.md) — One trace for each task an agent carries out, and limits on its cost and its calls that stop an agent stuck in a loop, sub-agents included.
*   [**Unpriced Models**](docs/unpriced-models.md) — Making sure models with no price still count against budgets.
*   [**Cost Attribution**](docs/attribution.md) — Who spent what, and capping calls with no user.
*   [**Spend Analytics**](docs/analytics.md) — Breakdowns, monthly forecasts and cheaper-model suggestions from recent calls.
*   [**Metric Labels & Cardinality**](docs/metric-labels.md) — Dropping the `user_id` label so metrics scale to many users.
*   [**SDK Middleware**](docs/sdk-middleware.md) — Trace and budget existing OpenAI and Anthropic SDK clients with one option.
*   [**Integrations**](docs/integrations.md) — LangChainGo setup.
*   [**Middleware & Identity**](docs/middleware.md) — Gin, Echo, Fiber and net/http attribution, verified identity.
*   [**Laravel Go**](docs/laravel-go.md) — Installing Otellix in a Laravel Go app: per-user budgets from `.env`, shared across servers through Redis, 429 Too Many Requests and a `BudgetExceeded` event once a budget runs out, an `otellix:spend` command that shows who has spent the most, and LLM calls traced inside requests. The [demo app](https://github.com/oluwajubelo1/laravel-go-otellix-demo) shows it working, and an [agent skill](docs/laravel-go.md#with-a-coding-agent) teaches coding agents to set it up.
*   [**Verified Identity & Budgets**](docs/verified-identity.md) — Why budgets only limit verified user and project IDs, and how to set them up.
*   [**Prompt Caching**](docs/caching.md) — ROI analysis and tracking.
*   [**Request Deduplication**](docs/request-deduplication.md) — One provider call for repeated and concurrent identical requests.

---

## 🤝 Contributing
We love stars and contributions! Please see [CONTRIBUTING.md](CONTRIBUTING.md).
Licensed under **MIT**.

Created by [Oluwasegun Ige](https://oluwasegunige.com).
