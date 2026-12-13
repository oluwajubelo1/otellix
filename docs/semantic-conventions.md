# OpenTelemetry GenAI Semantic Conventions

OpenTelemetry has a standard set of names for telemetry about calls to generative AI models: the [GenAI semantic conventions](https://github.com/open-telemetry/semantic-conventions-genai). This guide explains:

- what they are;
- which names Otellix records on its spans;
- how to choose between Otellix's original `llm.*` names and the standard ones;
- how to move your dashboards from one to the other.

Related guides:

- [Architecture](architecture.md): how Otellix's spans and metrics are exported.
- [Cost Attribution](attribution.md): where the user and project IDs on a span come from.
- [Metric Labels & Cardinality](metric-labels.md): the labels on Otellix's metrics, which this setting doesn't change.

---

## What are semantic conventions?

A span is a record of one operation, such as one call to a model. Its **attributes** are named values, such as the model's name or the tokens the call used.

Any library can choose its own attribute names. Otellix started out with names such as `llm.model` and `llm.input_tokens`. Another library might call the same things `model_name` and `prompt_tokens`. Then every dashboard, query and alert has to be written once per library.

**Semantic conventions** are names that OpenTelemetry has agreed on, so that tools can understand spans from any library. For calls to AI models, the GenAI conventions name the model `gen_ai.request.model`, and the input tokens `gen_ai.usage.input_tokens`.

When Otellix records these names, a dashboard or tool built for the GenAI conventions can read Otellix's spans without a mapping from `llm.*` names.

## Quick start

You don't have to do anything. By default Otellix records **both** its original names and the conventions' names on every span, so dashboards built on either keep working.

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

| Mode | In Go | `OTELLIX_SEMCONV` | What spans record | Span names |
| --- | --- | --- | --- | --- |
| Both (the default) | `otellix.SemConvDup` | `dup` | Otellix's original `llm.*` names **and** the GenAI conventions' names | `llm.call`, `llm.call.stream` |
| GenAI conventions only | `otellix.SemConvGenAI` | `gen_ai` | The conventions' `gen_ai.*` names, with `otellix.*` names for what the conventions don't cover, such as cost | `chat gpt-4o`, as the conventions name them |
| Original only | `otellix.SemConvLegacy` | `legacy` | Only Otellix's original `llm.*` names, as before v1.12.0 | `llm.call`, `llm.call.stream` |

Some points to note:

- **Both** is the default so that upgrading Otellix breaks nothing. Your spans get more attributes, and nothing is taken away.
- **Span names change only in GenAI mode.** In the other modes, a filter such as `name = "llm.call"` keeps working.
- `SetSemanticConventions` takes precedence over `OTELLIX_SEMCONV`. Otellix reads the variable once, the first time it records a span.
- The variable's value can be in any case, and spaces around it are ignored. Otellix reports an unknown value, such as `genai`, through the [OpenTelemetry error handler](https://pkg.go.dev/go.opentelemetry.io/otel#SetErrorHandler) and records both sets of names. If you pass an unknown value to `SetSemanticConventions`, Otellix reports it the same way and keeps the mode it had.
- The setting applies to all of Otellix's spans: `Trace`, `TraceStream`, the [SDK middleware](sdk-middleware.md), the [LangChainGo handler](integrations.md) and the identity attributes the [Gin and Echo middleware](middleware.md) set on request spans.
- **Metrics don't change.** Otellix's metrics, such as `otellix.llm.cost.usd`, keep their names and labels in every mode.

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

### Span events

An event is a timestamped note on a span. An event has one name, so in the default mode events keep their original names and carry both sets of attributes.

| Original event | GenAI mode event | Attributes, original → GenAI mode |
| --- | --- | --- |
| `budget.warning` | `otellix.budget.warning` | `llm.user_id` → `otellix.user.id`, `llm.project_id` → `otellix.project.id`, `llm.budget_remaining` → `otellix.budget.remaining` |
| `budget.aborted` | `otellix.budget.aborted` | (none) |
| `llm.anomaly` | `otellix.anomaly` | `llm.anomaly.key`, `.current_cost`, `.average_cost`, `.multiplier` and `.threshold` → the same under `otellix.anomaly.` |
| `llm.start`, `llm.end` (LangChainGo) | `otellix.langchaingo.start`, `otellix.langchaingo.end` | `llm.prompt_count` → `otellix.prompt_count`, `llm.message_count` → `otellix.message_count` |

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

So if a panel switches from `llm.input_tokens` to `gen_ai.usage.input_tokens`, it shows more input tokens for calls that use the cache. Nothing costs more: the cost is worked out as it always was.

To get Otellix's original count from the conventions' names, subtract the cached tokens:

```
gen_ai.usage.input_tokens - gen_ai.usage.cache_read.input_tokens - gen_ai.usage.cache_write.input_tokens
```

## Cost

The GenAI conventions don't have an attribute for cost yet. OpenTelemetry is discussing one in [open-telemetry/semantic-conventions-genai#443](https://github.com/open-telemetry/semantic-conventions-genai/pull/443). Until a name is agreed, Otellix records cost as `otellix.cost.usd`, in US dollars, worked out from its [pricing table](providers.md).

## Moving from `llm.*` to `gen_ai.*`

You can move at your own pace, because the default mode records both sets of names.

**1. Upgrade Otellix.** Spans now have both sets of names. Nothing you built on `llm.*` breaks.

**2. Update your dashboards, queries and alerts** to the new names, using the [table above](#a-calls-span). For example, in Grafana Tempo's TraceQL:

| Before | After |
| --- | --- |
| `{ span.llm.provider = "openai" }` | `{ span.gen_ai.provider.name = "openai" }` |
| `{ span.llm.cost_usd > 0.01 }` | `{ span.otellix.cost.usd > 0.01 }` |
| `{ span.llm.user_id = "ada" }` | `{ span.user.id = "ada" }` |
| `{ name = "llm.call" }` | `{ span.gen_ai.operation.name != nil }` |

Remember that `gen_ai.usage.input_tokens` [includes cached tokens](#input-tokens-include-cached-tokens), and that Gemini's provider name is `gcp.gemini`.

**3. Switch to GenAI mode** when nothing reads the `llm.*` names any more:

```go
otellix.SetSemanticConventions(otellix.SemConvGenAI)
```

Spans get smaller, and are named as the conventions name them, such as `chat gpt-4o`.

**To go back**, set `otellix.SemConvDup` or `OTELLIX_SEMCONV=dup`. Nothing is lost by changing modes: only spans recorded from then on are affected.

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

**My spans have both `llm.provider` and `gen_ai.provider.name`. Is that a bug?**
No, that's the default mode. Choose `SemConvGenAI` or `SemConvLegacy` to record one set.

**My input token panel went up after I switched names.**
`gen_ai.usage.input_tokens` includes cached tokens. See [Input tokens include cached tokens](#input-tokens-include-cached-tokens).

**My span names changed to `chat gpt-4o`.**
You're in GenAI mode. Use `WithSpanName` to name spans yourself, or the default mode to keep `llm.call`.

**Why is there no `gen_ai.response.model` on my streams?**
Providers' streams don't tell Otellix which model answered, so it isn't recorded.

**Do the Laravel Go and Fiber packages record the new names?**
They will once they require the Otellix version that adds this setting. Until then they record the original names.
