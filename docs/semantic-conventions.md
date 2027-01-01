# OpenTelemetry GenAI Semantic Conventions

OpenTelemetry has a standard set of names for telemetry about calls to generative AI models: the [GenAI semantic conventions](https://github.com/open-telemetry/semantic-conventions-genai). This guide explains:

- what they are;
- which names Otellix records on its spans and metrics;
- how to choose between Otellix's original `llm.*` names and the standard ones;
- how to move your dashboards from one to the other.

Related guides:

- [Architecture](architecture.md): how Otellix's spans and metrics are exported.
- [Cost Attribution](attribution.md): where the user and project IDs on a span come from.
- [Metric Labels & Cardinality](metric-labels.md): the labels on Otellix's metrics, and which of them you can turn off.

---

## What are semantic conventions?

A span is a record of one operation, such as one call to a model. Its **attributes** are named values, such as the model's name or the tokens the call used.

Any library can choose its own attribute names. Otellix started out with names such as `llm.model` and `llm.input_tokens`. Another library might call the same things `model_name` and `prompt_tokens`. Then every dashboard, query and alert has to be written once per library.

**Semantic conventions** are names that OpenTelemetry has agreed on, so that tools can understand spans from any library. For calls to AI models, the GenAI conventions name the model `gen_ai.request.model`, and the input tokens `gen_ai.usage.input_tokens`.

The conventions name metrics too, such as `gen_ai.client.inference.duration` for how long calls take. When Otellix records these names, a dashboard or tool built for the GenAI conventions can read Otellix's spans and metrics without a mapping from Otellix's own names.

## Quick start

You don't have to do anything. By default Otellix records **both** its original names and the conventions' names, on every span and as two sets of metrics, so dashboards built on either keep working.

To record only one set of names, call `SetSemanticConventions` once, when your application starts:

```go
import "github.com/oluwajubelo1/otellix"

func main() {
	otellix.SetSemanticConventions(otellix.SemConvGenAI) // only the conventions' names
	// ...
}
```

Or set the `OTELLIX_SEMCONV` environment variable, without changing your code:

```bash
OTELLIX_SEMCONV=gen_ai ./your-app
```

## The three modes

| Mode | In Go | `OTELLIX_SEMCONV` | What spans and metrics record | Span names |
| --- | --- | --- | --- | --- |
| Both (the default) | `otellix.SemConvDup` | `dup` | Otellix's original `llm.*` names **and** the GenAI conventions' names | `llm.call`, `llm.call.stream` |
| GenAI conventions only | `otellix.SemConvGenAI` | `gen_ai` | The conventions' `gen_ai.*` names, with `otellix.*` names for what the conventions don't cover, such as cost | `chat gpt-4o`, as the conventions name them |
| Original only | `otellix.SemConvLegacy` | `legacy` | Only Otellix's original `llm.*` names, as before v1.12.0 | `llm.call`, `llm.call.stream` |

Some points to note:

- **Both** is the default so that upgrading Otellix breaks nothing. Your spans get more attributes, you get a second set of metrics, and nothing is taken away. The price is more metric series: see [What metrics record](#what-metrics-record).
- **Span names change only in GenAI mode.** In the other modes, a filter such as `name = "llm.call"` keeps working.
- `SetSemanticConventions` takes precedence over `OTELLIX_SEMCONV`. Otellix reads the variable once, the first time it records a call.
- The variable's value can be in any case, and spaces around it are ignored. Otellix reports an unknown value, such as `genai`, through the [OpenTelemetry error handler](https://pkg.go.dev/go.opentelemetry.io/otel#SetErrorHandler) and records both sets of names. If you pass an unknown value to `SetSemanticConventions`, Otellix reports it the same way and keeps the mode it had.
- The setting applies to all of Otellix's spans and metrics: `Trace`, `TraceStream`, the [SDK middleware](sdk-middleware.md), the [LangChainGo handler](integrations.md) and the identity attributes the [Gin, Echo and Fiber middleware](middleware.md#what-gets-recorded-on-the-request-span) set on request spans. The span of an [agent run](agent-runs.md) has no original names, so it records the same names in every mode, apart from its user and project: see [A run's span](#a-runs-span).

## What a span records

### A call's span

This table lists each original name, the name Otellix records in its place under the GenAI conventions, and what to know about the change.

| Original name | GenAI conventions name | Notes |
| --- | --- | --- |
| *(span name)* `llm.call`, `llm.call.stream` | `{operation} {model}`, e.g. `chat gpt-4o` | Only in GenAI mode. With no model, just the operation, e.g. `chat`. |
| | `gen_ai.operation.name` | New. `generate_content` for Gemini, `chat` for every other provider. |
| `llm.provider` | `gen_ai.provider.name` | Some providers have different names: see [Provider names](#provider-names). |
| `llm.model` | `gen_ai.request.model` | The model you asked for. |
| | `gen_ai.response.model` | New. The model the provider says answered. Not recorded on streams. |
| | `gen_ai.request.max_tokens` | New. Only when you set `MaxTokens`. |
| | `gen_ai.request.temperature` | New. Only when you set `Temperature`. |
| | `gen_ai.request.stream` | New. `true` on `TraceStream` spans. Left out on calls that don't stream. |
| | `gen_ai.response.time_to_first_chunk` | New. On streams, the seconds until the first chunk arrived. Left out on calls that don't stream, and on streams that send no text. See [Time to first chunk](#time-to-first-chunk). |
| | `server.address` | New. The server's host, when the provider implements `providers.ServerAddressReporter` (currently Ollama). Left out otherwise. |
| | `server.port` | New. The server's port, when `server.address` is set and the port is known. |
| `llm.input_tokens` | `gen_ai.usage.input_tokens` | **Includes cached tokens**, unlike `llm.input_tokens`: see [Input tokens include cached tokens](#input-tokens-include-cached-tokens). |
| `llm.output_tokens` | `gen_ai.usage.output_tokens` | The same value. |
| `llm.cache_read_tokens` | `gen_ai.usage.cache_read.input_tokens` | Only when more than 0. |
| `llm.cache_write_tokens` | `gen_ai.usage.cache_write.input_tokens` | Only when more than 0. |
| `llm.cost_usd` | `otellix.cost.usd` | The conventions don't cover cost yet. See [Cost](#cost). |
| `llm.latency_ms` | *(none)* | The span's own duration is the latency. |
| `llm.error` | `error.type` | The class of error: `rate_limit`, `timeout`, or `_OTHER` for any other error. |
| `llm.error_message` | *(none)* | The error message is in the span's status, in every mode. |
| `llm.user_id` | `user.id` and `otellix.user.id` | `user.id` is OpenTelemetry's general name for a user. |
| `llm.project_id` | `otellix.project.id` | |
| `llm.feature_id` | `otellix.feature.id` | |
| `llm.user_attributed` | `otellix.user.attributed` | Whether the call had a user ID. |
| `llm.user_verified`, `llm.project_verified` | `otellix.user.verified`, `otellix.project.verified` | See [Verified Identity & Budgets](verified-identity.md). |
| `llm.prompt_fingerprint` | `otellix.prompt.fingerprint` | Only with `WithPromptFingerprint`. |
| `llm.pricing_missing` | `otellix.pricing.missing` | See [Unpriced Models](unpriced-models.md). |
| `llm.usage_estimated` | `otellix.usage.estimated` | Set by the [SDK middleware](sdk-middleware.md) when a provider sends no usage. |

On a call's span, Otellix leaves out a `gen_ai.*` or `otellix.*` attribute rather than record an empty value. For example, a call with no user has no `user.id`. The original names keep their old behaviour, so `llm.user_id` is still recorded as an empty string.

### A run's span

An [agent run](agent-runs.md) has a span of its own, the parent of its calls' spans. It's an `internal` span named `invoke_agent` and the agent's name, such as `invoke_agent support-agent`, as the conventions name the run of an agent in your own process. It came after the original names, so it records these names in every mode:

| Name | Notes |
| --- | --- |
| `gen_ai.operation.name` | `invoke_agent` |
| `gen_ai.agent.name` | The agent's name |
| `gen_ai.agent.invocation.root` | `true` on a run that isn't part of another run. Left out on sub-runs, as the conventions ask. |
| `gen_ai.usage.input_tokens`, `gen_ai.usage.output_tokens` | The tokens of the run's calls, sub-runs' included. Input tokens include cached tokens, as on calls' spans. |
| `otellix.cost.usd` | What the run's calls cost, sub-runs' included |
| `otellix.run.id`, `otellix.run.limit.usd`, `otellix.run.max_calls`, `otellix.run.calls` | The run's ID, its limits, and how many calls it made |
| `error.type` | `run_limit`, when one of the run's limits stopped a call |

Only its user and project follow the mode, under the same names as on its calls' spans. See [What the trace shows](agent-runs.md#what-the-trace-shows).

### Span events

An event is a timestamped note on a span. An event has one name, so in the default mode events keep their original names and carry both sets of attributes.

| Original event | GenAI mode event | Attributes, original → GenAI mode |
| --- | --- | --- |
| `budget.warning` | `otellix.budget.warning` | `llm.user_id` → `otellix.user.id`, `llm.project_id` → `otellix.project.id`, `llm.budget_remaining` → `otellix.budget.remaining` |
| `budget.aborted` | `otellix.budget.aborted` | (none) |
| `llm.anomaly` | `otellix.anomaly` | `llm.anomaly.key`, `.current_cost`, `.average_cost`, `.multiplier` and `.threshold` → the same under `otellix.anomaly.` |
| `llm.start`, `llm.end` (LangChainGo) | `otellix.langchaingo.start`, `otellix.langchaingo.end` | `llm.prompt_count` → `otellix.prompt_count`, `llm.message_count` → `otellix.message_count` |

`budget.aborted` also marks a stream that an [agent run](agent-runs.md)'s limit cut off. When a run's limit stops a call, the run's span gets an `exception` event, OpenTelemetry's standard event for an error, in every mode.

### Provider names

The conventions name some providers differently from Otellix. Providers the conventions don't list keep Otellix's name.

| Otellix's name (`llm.provider`) | `gen_ai.provider.name` |
| --- | --- |
| `openai` | `openai` |
| `anthropic` | `anthropic` |
| `ollama` | `ollama` |
| `gemini` | `gcp.gemini` |
| `kimi` | `moonshot_ai` |
| `grok` | `x_ai` |
| any other, e.g. `deepseek` | the same, e.g. `deepseek` |

## What metrics record

Otellix's metrics count calls, tokens, cost and time, for dashboards and alerts. In the default mode it records two sets: its original `otellix.llm.*` metrics with their original labels, and the GenAI conventions' metrics with the conventions' labels. GenAI mode records only the second set, and legacy mode only the first.

### Metric names

| Original metric | GenAI conventions metric | Notes |
| --- | --- | --- |
| `otellix.llm.tokens.input` | `gen_ai.client.inference.usage.input_tokens` | **Includes cached tokens**, as on spans. |
| `otellix.llm.tokens.output` | `gen_ai.client.inference.usage.output_tokens` | |
| `otellix.llm.tokens.cache_read` | `gen_ai.client.inference.usage.cache_read.input_tokens` | |
| `otellix.llm.tokens.cache_write` | `gen_ai.client.inference.usage.cache_write.input_tokens` | |
| `otellix.llm.latency.ms`, in milliseconds | `gen_ai.client.inference.duration`, in **seconds** | Uses the conventions' buckets, from 0.01 to 81.92 seconds. Includes failed calls, labelled with `error.type`. |
| `otellix.llm.errors.total` | *(none)* | Count failed calls from `gen_ai.client.inference.duration`, by its `error.type` label. |
| *(none)* | `gen_ai.client.inference.operation.input_tokens` | New. A histogram of each call's input tokens, cached tokens included. See [Tokens per call](#tokens-per-call). |
| *(none)* | `gen_ai.client.inference.operation.output_tokens` | New. A histogram of each call's output tokens. |
| *(none)* | `gen_ai.client.inference.time_to_first_chunk` | New. A histogram, in seconds, of how long each stream took to send its first chunk. See [Time to first chunk](#time-to-first-chunk). |
| *(none)* | `gen_ai.client.inference.time_per_output_chunk` | New. A histogram, in seconds, of the gap between consecutive chunks in a stream. See [Time between chunks](#time-between-chunks). |
| `otellix.llm.cost.usd` | `otellix.client.inference.cost.usd` | The conventions don't cover cost yet: see [Cost](#cost). |
| `otellix.llm.calls.unpriced` | `otellix.client.inference.unpriced` | See [Unpriced Models](unpriced-models.md). |

The `otellix.client.inference.*` metrics are Otellix's own, but they have the conventions' labels, so you can put cost next to token usage in one query.

### Labels

| Original label | GenAI conventions label | Notes |
| --- | --- | --- |
| `provider` | `gen_ai.provider.name` | With the conventions' [provider names](#provider-names), e.g. `gcp.gemini`. |
| `model` | `gen_ai.request.model` | |
| | `gen_ai.operation.name` | New. `chat`, or `generate_content` for Gemini. |
| | `gen_ai.response.model` | New. The model the provider says answered. Not on streams. |
| | `server.address` | New. The server's host, when the provider implements `providers.ServerAddressReporter` (currently Ollama). Left out otherwise. |
| | `server.port` | New. The server's port, when `server.address` is set and the port is known. |
| `error_type` | `error.type` | On `gen_ai.client.inference.duration` and the [per-call token histograms](#tokens-per-call), for failed calls: `rate_limit`, `timeout`, or `_OTHER` for any other error. The original label said `unknown` instead of `_OTHER`. |
| | `gen_ai.token.modality` | New, on the token counters, but not the per-call histograms: see [Token modality](#token-modality). |
| `user_attributed` | `otellix.user.attributed` | Whether the call had a user ID. |
| `feature_id` | `otellix.feature.id` | Can be turned off, as before: see [Metric Labels & Cardinality](metric-labels.md). |
| `user_id` | `otellix.user.id` | Can be turned off. |
| `project_id` | `otellix.project.id` | Can be turned off. |

In Prometheus, the dots in names become underscores, and counters get a `_total` suffix. For example:

```promql
sum by (gen_ai_request_model) (rate(gen_ai_client_inference_usage_input_tokens_total[5m]))
histogram_quantile(0.95, sum by (le) (rate(gen_ai_client_inference_duration_seconds_bucket[5m])))
histogram_quantile(0.95, sum by (le) (rate(gen_ai_client_inference_operation_input_tokens_bucket[5m])))
sum by (otellix_feature_id) (rate(otellix_client_inference_cost_usd_total[5m]))
```

### How the new metrics differ

- **Token counts of 0 aren't recorded on the counters,** as the conventions ask. So there's no cache-read series for a model until one of its calls reads the cache. The per-call histograms are the exception: they record every call, with 0 for a call that reported no tokens.
- **Empty labels are left out.** A call with no feature has no `otellix.feature.id` label, where the original metrics recorded `feature_id=""`.
- **Failed calls are counted.** A failed call is recorded on `gen_ai.client.inference.duration` with its `error.type`, including a stream that fails to start, which the original metrics didn't count. Any tokens a failed call reported, such as those of a stream that failed partway, are counted too.
- **Two sets of metrics means more series.** In the default mode, Otellix sends about twice as many metric series as before. If your metrics backend bills by series, switch to GenAI mode once you've moved your dashboards. The per-call token histograms add more: see [What they cost](#what-they-cost).

### Tokens per call

The token counters tell you how many tokens your app uses in total. They can't tell you how big a single call is. From v1.13.0, Otellix records two histograms that can:

- `gen_ai.client.inference.operation.input_tokens` records each call's input tokens, cached tokens included, as on the input counter.
- `gen_ai.client.inference.operation.output_tokens` records each call's output tokens.

A histogram sorts each call into a bucket by its size, so you can ask questions like "how big is the prompt of a typical call, and of the biggest 5%?". That's how you spot a prompt that grows with every message of a conversation, or a feature that sends far more than the rest. For example, the 95th percentile of input tokens per call, for each model:

```promql
histogram_quantile(0.95, sum by (le, gen_ai_request_model) (rate(gen_ai_client_inference_operation_input_tokens_bucket[5m])))
```

Things to know:

- **Every call is recorded, failed ones included.** A failed call is labelled with its `error.type`, like the duration, and records the tokens it reported, or 0 if it reported none. So the histograms count as many calls as `gen_ai.client.inference.duration` does.
- **Don't add them up for totals or cost.** Use the token counters and `otellix.client.inference.cost.usd` for those. The histograms are for percentiles and outliers.
- **There's no `gen_ai.token.modality` label**, as the conventions ask. Percentiles worked out per modality don't add up to the percentile of the whole call.
- **The buckets are the conventions':** 1, 4, 16, 64 and so on, each four times the last, up to 67,108,864 tokens. A percentile is estimated from the bucket it falls in, so a 95th percentile of 3,000 tokens could be shown as anything between 1,024 and 4,096. The estimate is good for spotting change, not for exact counts.

#### What they cost

Each histogram sends 17 series in Prometheus for each set of labels: one per bucket, plus `_sum` and `_count`. With both, that's 34 series for each combination of provider, model, feature and the other labels. To turn them off, drop them with an OpenTelemetry View when you create your meter provider:

```go
import sdkmetric "go.opentelemetry.io/otel/sdk/metric"

// Drop the per-call token histograms, and keep every other metric.
dropPerCallTokens := sdkmetric.NewView(
    sdkmetric.Instrument{Name: "gen_ai.client.inference.operation.*"},
    sdkmetric.Stream{Aggregation: sdkmetric.AggregationDrop{}},
)
provider := sdkmetric.NewMeterProvider(
    sdkmetric.WithReader(reader),
    sdkmetric.WithView(dropPerCallTokens),
)
```

Turning off the labels you don't need cuts their series too: see [Metric Labels & Cardinality](metric-labels.md).

### Time to first chunk

When your app streams an answer, the user sees nothing until the first piece of it arrives. That wait is often what makes an app feel slow, more than how long the whole answer takes. From v1.14.0, Otellix records it for every stream that sends text:

- `gen_ai.client.inference.time_to_first_chunk` is a histogram, in seconds.
- `gen_ai.response.time_to_first_chunk` is the same time, on the stream's span, so you can find the slow streams themselves.

The clock starts when `TraceStream` starts the stream, before Otellix asks the provider for it, so it includes connecting to the provider. It stops when the first chunk arrives, before your code sees it. For example, the 95th percentile for each model:

```promql
histogram_quantile(0.95, sum by (le, gen_ai_request_model) (rate(gen_ai_client_inference_time_to_first_chunk_seconds_bucket[5m])))
```

Things to know:

- **A chunk is new output.** An event that carries only usage, as Anthropic's streams send first, isn't a chunk, as the conventions say. Otellix's streams carry text, so the first chunk is the first piece of text.
- **Thinking and tool calls come before the text.** The conventions also count reasoning, tool calls, audio and images as chunks, and Otellix's streams don't carry those. For a model that thinks, or calls a tool, before it answers, Otellix's time to first chunk is the time to its first text, which is later. A stream that sends no text at all, such as one that only calls a tool, isn't recorded.
- **Only streams that send a chunk are recorded.** Calls through `Trace` aren't streams, so they're left out. So are streams that fail, or end, before their first chunk. Their duration is still recorded on `gen_ai.client.inference.duration`.
- **There's no `error.type` label.** The first chunk arrived, whatever happened to the stream after it, so a stream that fails part way is recorded like any other. There's no `gen_ai.response.model` either, since streams don't report it.
- **The buckets are the conventions':** 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30 and 60 seconds. In Prometheus that's 15 series for each set of labels. To drop the metric, use a View with `sdkmetric.Instrument{Name: "gen_ai.client.inference.time_to_first_chunk"}`, as in [What they cost](#what-they-cost).
- **Legacy mode doesn't record it,** since it has no original name.

### Time between chunks

The conventions also define the gap between one chunk and the next. From v1.15.0, Otellix records it for every stream that sends text, after the first chunk:

- `gen_ai.client.inference.time_per_output_chunk` is a histogram, in seconds, of the time since the previous chunk.
- It uses the same buckets as time to first chunk and the same labels, and has no `error.type` or `gen_ai.response.model` label.
- **It adds series too:** in Prometheus, 15 for each set of labels. To drop it, use a View with `sdkmetric.Instrument{Name: "gen_ai.client.inference.time_per_output_chunk"}`, as in [What they cost](#what-they-cost).
- A chunk is new output, so an event that carries only usage doesn't start or advance the gap. The first chunk isn't recorded here; that is what time to first chunk measures.
- Streams that fail, or end, before their second chunk record nothing here. Their duration is still recorded on `gen_ai.client.inference.duration`.
- Legacy mode doesn't record it, since it has no original name.

### Token modality

The conventions label token counts with their modality: `text`, `image`, `audio`, or `unknown` when it can't be known.

- Otellix's built-in providers (Anthropic, OpenAI, Gemini and Ollama) send and receive only text, so their tokens are `text`.
- The [SDK middleware](sdk-middleware.md) can't tell, because your SDK requests can include images or audio, so its tokens are `unknown`.
- A provider you write yourself is `unknown`, unless it implements `providers.ModalityReporter`:

```go
// TokenModality tells Otellix that every token this provider counts is text.
func (p *MyProvider) TokenModality() string { return "text" }
```

### A Grafana dashboard

The [Docker demo stack](../examples/docker-compose) has two Grafana dashboards. "Otellix LLM Observability" is built on the original metrics. "Otellix LLM Observability (GenAI conventions)", in [`otellix-genai.json`](../examples/docker-compose/dashboards/otellix-genai.json), shows the same panels built on the new metrics, plus the cached share of input tokens, calls to unpriced models, and the 95th percentiles of tokens per call and of time to first chunk for each model. The demo's `chat` calls stream, so the time to first chunk panel has data. Import it into your own Grafana to start from the new names.

## Input tokens include cached tokens

This is the one change that can make the numbers on a dashboard move.

Otellix counts cached tokens apart from other input tokens, because providers charge less for them. The conventions count every token sent to the model as input, cached or not.

Take a call that sent 160 tokens: 100 new ones, 50 read from the prompt cache and 10 written to it.

| Attribute | Value |
| --- | --- |
| `llm.input_tokens` | 100 |
| `llm.cache_read_tokens` | 50 |
| `llm.cache_write_tokens` | 10 |
| `gen_ai.usage.input_tokens` | **160** |
| `gen_ai.usage.cache_read.input_tokens` | 50 |
| `gen_ai.usage.cache_write.input_tokens` | 10 |

So if a panel switches from `llm.input_tokens` to `gen_ai.usage.input_tokens`, or from the `otellix.llm.tokens.input` metric to `gen_ai.client.inference.usage.input_tokens`, it shows more input tokens for calls that use the cache. Nothing costs more: the cost is worked out as it always was.

To get Otellix's original count from the conventions' names, subtract the cached tokens:

```
gen_ai.usage.input_tokens - gen_ai.usage.cache_read.input_tokens - gen_ai.usage.cache_write.input_tokens
```

## Cost

The GenAI conventions don't have an attribute for cost yet. OpenTelemetry is discussing one in [open-telemetry/semantic-conventions-genai#443](https://github.com/open-telemetry/semantic-conventions-genai/pull/443). Until a name is agreed, Otellix records cost as `otellix.cost.usd` on spans, and on the `otellix.client.inference.cost.usd` metric, in US dollars, worked out from its [pricing table](providers.md).

The span of an [agent run](agent-runs.md) records `otellix.cost.usd` too, as the total of its calls. So to add up what calls cost from their spans, use only spans whose `gen_ai.operation.name` is `chat` or `generate_content`, or a run's cost is counted twice. The metric is unaffected: a run records no metrics of its own.

## Moving from `llm.*` to `gen_ai.*`

You can move at your own pace, because the default mode records both sets of names.

**1. Upgrade Otellix.** Spans now have both sets of names, and both sets of metrics are recorded. Nothing you built on the original names breaks.

**2. Update your dashboards, queries and alerts** to the new names, using the [table above](#a-calls-span). For example, in Grafana Tempo's TraceQL:

| Before | After |
| --- | --- |
| `{ span.llm.provider = "openai" }` | `{ span.gen_ai.provider.name = "openai" }` |
| `{ span.llm.cost_usd > 0.01 }` | `{ span.otellix.cost.usd > 0.01 }` |
| `{ span.llm.user_id = "ada" }` | `{ span.user.id = "ada" }` |
| `{ name = "llm.call" }` | `{ span.gen_ai.operation.name != nil }` |

In Prometheus's PromQL:

| Before | After |
| --- | --- |
| `sum by (feature_id) (rate(otellix_llm_cost_usd_total[5m]))` | `sum by (otellix_feature_id) (rate(otellix_client_inference_cost_usd_total[5m]))` |
| `sum by (model) (otellix_llm_tokens_output_total)` | `sum by (gen_ai_request_model) (gen_ai_client_inference_usage_output_tokens_total)` |
| `histogram_quantile(0.95, sum by (le, model) (rate(otellix_llm_latency_ms_milliseconds_bucket[5m])))` | `histogram_quantile(0.95, sum by (le, gen_ai_request_model) (rate(gen_ai_client_inference_duration_seconds_bucket[5m])))`, in seconds |
| `sum by (provider) (rate(otellix_llm_errors_total_total[5m]))` | `sum by (gen_ai_provider_name) (rate(gen_ai_client_inference_duration_seconds_count{error_type!=""}[5m]))` |

Remember that the conventions' input tokens [include cached tokens](#input-tokens-include-cached-tokens), that durations are in seconds, and that Gemini's provider name is `gcp.gemini`.

**3. Switch to GenAI mode** when nothing reads the `llm.*` names any more:

```go
otellix.SetSemanticConventions(otellix.SemConvGenAI)
```

Spans get smaller, and are named as the conventions name them, such as `chat gpt-4o`. Otellix stops recording its original metrics, so you have half as many series.

**To go back**, set `otellix.SemConvDup` or `OTELLIX_SEMCONV=dup`. Nothing already recorded changes: only spans and metrics recorded from then on are affected.

## Choosing your own span names

`WithSpanName` names a call's span whatever the mode:

```go
otellix.Trace(ctx, provider, params, otellix.WithSpanName("summarise-ticket"))
```

The attributes still follow the mode.

## Which version of the conventions?

Otellix records the names of version **0.1.0** of the GenAI semantic conventions. The constant `otellix.GenAISemConvVersion` holds this version, so your code can check it.

The conventions are still marked as in development, so OpenTelemetry may rename attributes in later versions. When Otellix follows a rename, its CHANGELOG will say so. The original `llm.*` names won't change.

## Common questions

**My spans have both `llm.provider` and `gen_ai.provider.name`, and every metric has a twin. Is that a bug?**
No, that's the default mode. Choose `SemConvGenAI` or `SemConvLegacy` to record one set.

**Why is there no time to first chunk on my calls?**
It's recorded only for streams that send text, in the default and GenAI modes: see [Time to first chunk](#time-to-first-chunk). Calls through `Trace` don't stream, so they have none.

**How do I find the calls with the biggest prompts?**
The [per-call token histograms](#tokens-per-call) show how big calls are, as percentiles for each model, feature or user. To find the calls themselves, search your traces for spans with a large `gen_ai.usage.input_tokens`.

**There's no cache-read token series for my model.**
The conventions' token counters don't record counts of 0, so the series appears once a call reads the cache.

**Why is `gen_ai.token.modality` `unknown`?**
The tokens came through the SDK middleware or a provider of your own. See [Token modality](#token-modality).

**My input token panel went up after I switched names.**
`gen_ai.usage.input_tokens` includes cached tokens. See [Input tokens include cached tokens](#input-tokens-include-cached-tokens).

**My span names changed to `chat gpt-4o`.**
You're in GenAI mode. Use `WithSpanName` to name spans yourself, or the default mode to keep `llm.call`.

**Why is there no `gen_ai.response.model` on my streams?**
Providers' streams don't tell Otellix which model answered, so it isn't recorded.

**Do the Laravel Go and Fiber packages record the new names?**
Yes, once your app uses Otellix v1.12.0 or later. The Laravel Go package requires it from v0.6.0, and the Fiber middleware from v0.3.0, so updating either package brings it in. With Laravel Go, you can set `OTELLIX_SEMCONV` in your `.env`: see [The OpenTelemetry GenAI names](laravel-go.md#the-opentelemetry-genai-names). With Fiber v0.2.0, run `go get github.com/oluwajubelo1/otellix@v1.12.0` in your app. The Fiber middleware records the user and project on its request span under the new names too: see [What gets recorded on the request span](middleware.md#what-gets-recorded-on-the-request-span).
