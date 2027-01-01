# LLM Providers

Otellix is designed to be provider-agnostic. It wraps existing SDKs and provides a unified interface for tracing and budget enforcement.

## Supported Providers

### Provider wrappers (drop-in `Call`/`Stream`)

| Provider | Models Supported | Notes |
| --- | --- | --- |
| **OpenAI** | `gpt-6.3-astra`, `gpt-6.2-astra`/`sol`, `gpt-6.1-sol`/`terra`, `gpt-6-astra`/`sol`/`luna`, their `-healthcare` variants, `gpt-5.6-sol`/`terra`/`luna`, `gpt-5.5`, `gpt-5.5-pro`, `gpt-5.4`, `gpt-5.4-pro`/`mini`/`nano`, `gpt-5.3-codex`, `gpt-5.2`, `gpt-5.2-pro`, `gpt-5.1`, `gpt-5`, `gpt-5-mini`, `gpt-5-nano`, `gpt-4o`, `gpt-4o-mini`, `gpt-4.1*`, `gpt-4-turbo`, `gpt-4`, `gpt-3.5-turbo`, `o3`, `o3-mini`, `o3-pro`, `o4-mini`, `o1`, `o1-mini`, `o1-pro`, `gpt-oss-120b`, `gpt-oss-20b` | Uses `openai-go`. Automatically tracks cached tokens. |
| **Anthropic** | `claude-opus-5.5`, `claude-opus-5`, `claude-opus-4.5`–`4.8`, `claude-opus-4.1`, `claude-opus-4`, `claude-sonnet-5.5`, `claude-sonnet-5`, `claude-sonnet-4.5`/`4.6`, `claude-3-7-sonnet`, `claude-haiku-5.5`, `claude-haiku-4.5`, `claude-haiku-3.5`, `claude-3-haiku`, `claude-fable-5.2`/`5.1`/`5`, `claude-mythos-5.2`/`5.1`/`5` | Uses `anthropic-sdk-go`. Tracks prompt caching. |
| **Google Gemini**| `gemini-3.6-flash`, `gemini-3.5-flash`, `gemini-3.1-pro`, `gemini-3-pro`, `gemini-3-flash`, `gemini-2.5-pro`, `gemini-2.5-flash`, `gemini-2.0-flash`, `gemini-1.5-pro`, `gemini-1.5-flash` | Uses `google-genai`. |
| **Ollama** | Any (Llama 3, Mistral, Phi-3, etc.) | High-performance, zero-dependency NDJSON streaming. |

### Pricing-only support (130+ models)

Cost tracking works out of the box for the models below — pass any provider that satisfies
the `providers.Provider` interface (or a mock) to `otellix.Trace` with `otellix.WithProvider("kimi")`.
No SDK wrapper ships for these yet; call their APIs directly and feed the result through the
standard `CallResult` path.

| Provider | Models Supported |
| --- | --- |
| **Kimi (Moonshot)** | `kimi-k3`, `kimi-k2.7-code`, `kimi-k2.6`, `kimi-k2.5`, `kimi-k2`, `kimi-k2-thinking`, `moonshot-v1-8k/32k/128k` |
| **DeepSeek** | `deepseek-v4`, `deepseek-v4-flash`, `deepseek-v4-pro`, `deepseek-r1`, `deepseek-chat`, `deepseek-v3`/`v3.1`/`v3.2` |
| **Qwen** | `qwen3.5-397b`, `qwen3.5-plus`, `qwen3.5-flash`, `qwen3.7-flash`, `qwen-max`, `qwen-plus`, `qwen-turbo` |
| **GLM (Zhipu)** | `glm-5.2`, `glm-5.1`, `glm-5`, `glm-4.7`, `glm-4.6`, `glm-4.5`, `glm-4.5-air`, `glm-4.5-flash`, `glm-4.7-flash` |
| **ERNIE (Baidu)** | `ernie-4.5`, `ernie-x1`, `ernie-4.5-turbo`, `ernie-speed` |
| **Hunyuan (Tencent)** | `hunyuan-hy3`, `hunyuan-large`, `hunyuan-standard` |
| **Mistral** | `mistral-medium-3.5`, `mistral-large`, `mistral-large-3`, `mistral-small`, `mistral-small-4`, `codestral`, `mistral-nemo`, `ministral-3b/8b`, `magistral-medium/small` |
| **Grok (xAI)** | `grok-4`, `grok-4.3`, `grok-4.20`, `grok-3`, `grok-4-fast` |

See [`cost.go`](../cost.go) for exact per-1M-token prices (July–August 2026 rates).

## Quick Configuration

### OpenAI
```go
import (
    "github.com/oluwajubelo1/otellix/providers/openai"
    "github.com/openai/openai-go/option"
)

provider := openai.New(option.WithAPIKey("your-key"))
```

Without `option.WithAPIKey`, the provider reads the key from the `OPENAI_API_KEY` environment variable. The options are those of OpenAI's Go SDK, so `option.WithBaseURL` points the provider at an OpenAI-compatible server.

#### Pro and codex models

OpenAI offers some models only on its Responses API. They include the pro models, such as `gpt-5.4-pro`, and the codex models, such as `gpt-5.3-codex`. `openai.New` uses the Chat Completions API, where a call to one fails with a 404, wrapped in a `ProviderError`:

```
This is not a chat model and thus not supported in the v1/chat/completions endpoint.
```

From v1.15.0, call these models with `openai.NewResponses`, which takes the same options and sends its calls and streams to the Responses API. Otellix charges them and checks them against your budgets as it does for `openai.New`:

```go
provider := openai.NewResponses(option.WithAPIKey("your-key"))

result, err := otellix.Trace(ctx, provider, providers.CallParams{
    Model:     "gpt-5.4-pro",
    Messages:  []providers.Message{{Role: "user", Content: "Review this design for race conditions: ..."}},
    MaxTokens: 2000,
}, otellix.WithBudgetConfig(budget))
if err != nil {
    return err
}
answer := result.RawResponse.(*responses.Response).OutputText()
```

`responses` is `github.com/openai/openai-go/responses`. Models that are also on the Chat Completions API work with `NewResponses` too.

OpenAI stores what goes through the Responses API unless a request turns that off. To turn it off for all of the provider's requests, add `option.WithJSONSet("store", false)`.

If your code already uses OpenAI's Go SDK, keep its `client.Responses` calls and put Otellix's [SDK middleware](sdk-middleware.md) on the client instead. It traces them in the same way.

Set `MaxTokens`. A pro model's reasoning is charged as output, at $180 per million tokens for `gpt-5.4-pro`, and it can be long. The budget check before a call assumes 500 output tokens, or `MaxTokens` if that's lower. To make it assume all of `MaxTokens`, set `BudgetConfig.ReserveWorstCase`.

#### OpenAI streams

OpenAI reports a stream's token usage only when the request asks for it, with `stream_options.include_usage`. The provider asks, so OpenAI sends the usage in a last chunk, after the text, and Otellix charges the stream for it, cached tokens included.

Until that chunk arrives, Otellix estimates the stream's cost from its prompt and text: the prompt's estimated input tokens, and one output token for each token streamed. It checks the budget against that as the tokens arrive, as [Token Tracking](streaming.md#token-tracking) describes. The usage comes once the text is complete, when there's nothing left to stop, so Otellix doesn't check the budget against it. The stream ends with `io.EOF`, and is charged for its usage, even if that takes it over a limit. The user's next call is checked against it.

If an OpenAI-compatible server rejects `stream_options`, take it out of the provider's requests:

```go
provider := openai.New(
    option.WithBaseURL("http://localhost:8000/v1"),
    option.WithJSONDel("stream_options"),
)
```

Unless the server sends usage without being asked, its streams are then charged for an estimate: the prompt's estimated input tokens, and one output token for each token streamed.

> **Fixed in v1.11.1:** the provider didn't ask for a stream's usage, so OpenAI sent none, and every stream was charged for that estimate, however long its prompt.

> **Fixed in v1.11.2:** with `FallbackBlock`, a stream whose usage took it over a limit was cut off on that last chunk, after its text, and `Recv` returned a `BudgetExceededError` rather than `io.EOF`.

### Anthropic
```go
import (
    "github.com/oluwajubelo1/otellix/providers/anthropic"
    "github.com/anthropics/anthropic-sdk-go/option"
)

provider := anthropic.New(option.WithAPIKey("your-key"))
```

### Google Gemini
```go
import "github.com/oluwajubelo1/otellix/providers/gemini"

provider, err := gemini.New(ctx, "your-api-key")
```

#### Gemini token counts

Gemini counts a call's tokens differently from the way Otellix prices them, so the provider converts its counts:

- Gemini's prompt count includes any cached content. Otellix charges cached tokens at the model's cache-read price, so the provider takes them out of the input tokens and reports them as cache reads.
- Gemini counts the model's thinking apart from its answer, and bills it as output. The provider adds the thinking tokens to the output tokens, so calls to thinking models, such as Gemini 2.5 Pro, are charged for them.
- Gemini counts the results of tool executions apart from the prompt, and bills them as input. The provider adds them to the input tokens.

Each token is counted once, so a call's input, cache-read and output tokens add up to Gemini's total.

Before v1.12.0, the provider charged cached tokens twice and left out thinking and tool-result tokens, so calls that used cached content cost more than they should have, and calls to thinking models less.

### Ollama (Local LLM)
```go
import "github.com/oluwajubelo1/otellix/providers/ollama"

provider := ollama.New(ollama.WithBaseURL("http://localhost:11434"))
```

## Custom Models & Pricing

Otellix uses an internal pricing table for cost attribution. You can override or add your own models using `RegisterModel`.

```go
otellix.RegisterModel("openai", "custom-model-v1", otellix.PricingEntry{
    InputPricePerMToken:      15.0,  // $15.00 per 1M tokens
    OutputPricePerMToken:     60.0,  // $60.00 per 1M tokens
    CacheReadPricePerMToken:  7.5,   // $7.50 per 1M cached tokens read
    CacheWritePricePerMToken: 15.0,  // $15.00 per 1M cached tokens written
})
```

### Prices that depend on prompt length

Some models charge more when a prompt is long. Claude Haiku 5.5, for example, costs $0.10 per million input tokens for a prompt of up to 100,000 tokens, and $0.50 above that. Its output costs more too, $2.50 per million instead of $0.50. Otellix's built-in price for Haiku 5.5 already does this.

OpenAI's newer models, from `gpt-5.4` on, do the same above 272,000 prompt tokens: `gpt-5.4`'s input goes from $2.50 to $5 per million, and its output from $15 to $22.50. OpenAI's mini, nano and older models have one price at any length. Otellix's built-in OpenAI prices follow OpenAI's pricing page.

From v1.15.0, for a model you register yourself, put the higher prices in `LongPrompt`:

```go
otellix.RegisterModel("custom", "my-model", otellix.PricingEntry{
    InputPricePerMToken:  1.00,
    OutputPricePerMToken: 4.00,
    LongPrompt: otellix.LongPromptPricing{
        AbovePromptTokens:    200_000, // these prices apply above 200,000 prompt tokens
        InputPricePerMToken:  2.00,
        OutputPricePerMToken: 8.00,
    },
})
```

How Otellix applies them:

- A call's prompt length is its input tokens plus its cache read and cache write tokens.
- If that's more than `AbovePromptTokens`, every token of the call is charged at the `LongPrompt` prices, output included. A prompt of exactly `AbovePromptTokens` pays the standard prices.
- The budget check before a call follows the same rule, using the prompt length it estimates.
- Fill in every `LongPrompt` price the model has. A price you leave at 0 makes those tokens free on long prompts. If the model has cache prices, set `CacheReadPricePerMToken` and `CacheWritePricePerMToken` in `LongPrompt` as well.
- Leave `LongPrompt` out for a model whose prices don't depend on prompt length.

## Creating a Custom Provider

To implement your own provider, satisfy the `providers.Provider` interface:

```go
type Provider interface {
    Name() string
    Call(ctx context.Context, params CallParams) (CallResult, error)
    Stream(ctx context.Context, params CallParams) (Stream, error)
}
```

By ensuring your provider returns a `CallResult` or `Stream`, Otellix automatically handles the OpenTelemetry spans and budget enforcement.

### Streams

A `Stream`'s `Recv` returns one event at a time, and `io.EOF` once the stream has finished. Report usage as the provider does:

- `InputTokens`, `OutputTokens`, `CacheReadTokens` and `CacheWriteTokens` are running totals for the whole stream, not amounts for one event. Send the latest totals whenever the provider gives them. As in `CallResult`, `InputTokens` doesn't include the cache tokens.
- Until an event reports `OutputTokens`, Otellix counts each `Token` as one output token, as an estimate.
- Send the final usage either on an event of its own before `io.EOF`, as Otellix's own providers do, or on the event you return with `io.EOF`. Otellix counts both. It checks the budget when an event brings a `Token`, which is what a cutoff stops. So usage sent part way, on an event with no token, is checked with the next token, and usage sent after the last token, or with `io.EOF`, is only charged.

See [Token Tracking](streaming.md#token-tracking).
