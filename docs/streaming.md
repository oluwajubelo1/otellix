# Native Real-Time Streaming

Otellix supports native Go 1.23 iterators for real-time streaming, allowing your application to provide responsive LLM experiences while maintaining full observability and budget safety.

## The Iterator Pattern

Otellix uses a simple, pull-based iterator interface. This ensures that your application only processes tokens when it is ready, avoiding buffer overflows and keeping resource usage low.

```go
stream, err := otellix.TraceStream(ctx, provider, params)
if err != nil {
    log.Fatal(err)
}
defer stream.Close()

for {
    evt, err := stream.Recv()
    if err != nil {
        if err == io.EOF {
            break
        }
        log.Fatal(err)
    }
    fmt.Print(evt.Token) // Watch it stream live...
}
```

## Token Tracking

Unlike static calls where tokens are reported as a single number at the end, `TraceStream` keeps count of a stream's tokens as they arrive. `Recv()` returns each event as the provider sent it:

```go
type StreamEvent struct {
    Token            string
    InputTokens      int64
    OutputTokens     int64
    CacheReadTokens  int64
    CacheWriteTokens int64
}
```

Most events carry just a `Token`. Providers report usage on some of them, often near the end of the stream: Anthropic, for example, sends the input tokens as the stream starts and the output tokens as it finishes. OpenAI sends both in a last chunk, after the text, if the request asks for them, as Otellix's OpenAI provider does: see [OpenAI streams](providers.md#openai-streams). Usage counts are running totals for the whole stream, so Otellix keeps the latest of each. Until a provider reports input tokens or cache usage, Otellix estimates the prompt's input tokens from the request; reported input tokens, cache reads or cache writes replace that estimate. Until it reports output tokens, Otellix counts each token it sends as one output token, as an estimate. After every event, it works out the stream's cost from those counts. When an event brings a token, it checks that cost against the budget, as the next section describes.

Some usage comes once the stream's text is complete: on an event after the last token, as OpenAI and Anthropic send it, or on the event that ends the stream, the one returned with `io.EOF` or with an error, as `providers.MockProvider` sends it. Otellix counts that usage in the cost it records when the stream ends. It doesn't check the budget against it, since there's no text left to stop, so a stream whose final usage takes it over a limit is charged in full, as a call that costs more than its estimate is, and the user's next call is checked against it. Usage sent part way, on an event with no token, is checked with the next token.

> **Fixed in v1.11.1:** Otellix ignored the usage sent on the event that ends a stream. A stream from `providers.MockProvider` cost only what its five tokens did, whatever its `Result`.

> **Fixed in v1.11.2:** Otellix checked the budget against usage sent after a stream's last token. With `FallbackBlock`, a stream whose usage took it over a limit was cut off there, once its whole answer had arrived, and `Recv` returned a `BudgetExceededError` rather than `io.EOF`.

## Real-Time Mid-Stream Cutoff

A unique feature of Otellix is the ability to **abort a stream mid-flight** if a budget limit is reached. This is especially useful for preventing runaway generation costs for untrusted users.

### How it works:
1.  **Before start**: Otellix estimates the stream's cost from the prompt and expected output, and reserves it against the budget. If there isn't room for the estimate, the stream never starts. See [Budget Reservations & Cost Estimates](budget-reservations.md).
2.  **During start**: Otellix starts the LLM stream.
3.  **During Recv**: On every `Recv()` call, Otellix works out the stream's cost so far, including prompt-cache reads and writes. When an event brings a token and the cost has run past what the stream holds, it reserves more against the budget, so streams running at once can't overshoot together. See [Budget Reservations](budget-reservations.md#streams). Usage that comes after the last token is charged when the stream ends, without a check, since there's no text left to stop: see [Token Tracking](#token-tracking).
4.  **If budget is hit**: with `FallbackBlock`, Otellix closes the underlying provider stream and returns a `BudgetExceededError`. With `FallbackNotify` or `FallbackDowngrade`, the stream carries on, since it can't change model part way. Either way, Otellix calls the budget's `OnExceeded`, if it's set, unless it already did when the stream started. See [Reacting to calls over a limit](budget-guardrails.md#reacting-to-calls-over-a-limit).
5.  **When the stream ends**, at `io.EOF`, on an error, or on `Close()`: the actual cost is recorded and the reservations released. A stream that fails part way is charged for what it streamed, and its span is marked as an error. Call `defer stream.Close()` too, in case you stop reading early.

In an [agent run](agent-runs.md), the run's limits are checked too, before the budget's. When a stream's cost runs past what its run can cover, Otellix closes the stream, whatever the budget's `FallbackAction`, and `Recv` returns the event that went over with a `*otellix.RunLimitError`. See [Agent Runs](agent-runs.md#streams).

### Why this matters:
Traditional SDKs only track costs *after* the stream finishes. A single malicious or long-running prompt can cost significantly more than the user’s daily limit before you have a chance to stop it. Otellix stops the leak **before it happens**.

## Attribution and Budgets for Streams

`TraceStream` resolves the user and project exactly like `Trace`: from `otellix.WithUserID` / `otellix.WithProjectID` options first, then from the context. Contexts set by `otellix.ContextWithUser` / `otellix.ContextWithProject`, or by the [Gin, Echo or Fiber middleware](middleware.md), are picked up automatically:

```go
// In a Gin handler. The middleware already put the user on the request context.
stream, err := otellix.TraceStream(c.Request.Context(), provider, params,
    otellix.WithBudgetConfig(budget),
)
```

This means `PerUserLimit`, `PerProjectLimit` and `UnattributedLimit` all apply to streams, both in the pre-start check and in the mid-stream cutoff. Stream spans also carry `llm.user_attributed`. See [Cost Attribution](attribution.md).

> **Fixed in this release:** earlier versions of `TraceStream` ignored the context, so streams were only attributed (and budgeted) when you passed `WithUserID` / `WithProjectID` explicitly.

## Testing streams

`providers.MockProvider` streams five tokens, `"mock"`, `" "`, `"stream"`, `" "` and `"response"`, then ends with `io.EOF` and its `Result`'s usage, cache tokens included. So a stream from it costs what its `Result` says, as a call does:

```go
mock := &providers.MockProvider{
    ProviderName: "openai",
    Result:       providers.CallResult{InputTokens: 1000, OutputTokens: 500},
}

stream, err := otellix.TraceStream(ctx, mock, providers.CallParams{Model: "gpt-4o"},
    otellix.WithUserID("user_456"),
    otellix.WithBudgetConfig(budget),
)
```

The usage comes with the end of the stream, so the budget is charged for it when the stream ends, and the user's next call is checked against it. Part way, the stream is checked against its tokens alone, each counted as one output token, so a stream from the mock is only cut off part way if what's left of the budget is less than five output tokens' cost.

## Time to First Chunk

How long a user waits before the first words of an answer appear is often what makes a streaming app feel slow. From v1.14.0, for each stream, Otellix records the time from starting the stream to its first piece of text, on the stream's span as `gen_ai.response.time_to_first_chunk`, and on the `gen_ai.client.inference.time_to_first_chunk` histogram, in seconds. Events with only usage, such as the one Anthropic sends as a stream starts, don't count. It's recorded in the default and GenAI modes of Otellix's [semantic conventions](semantic-conventions.md#time-to-first-chunk), which explains what it measures and its limits.

From v1.15.0, each chunk after the first also records the time since the previous chunk on `gen_ai.client.inference.time_per_output_chunk`, in seconds, with the same buckets and labels as the time to first chunk metric.

## Performance Considerations

*   **Zero-Dependency Parsing**: Our **Ollama** provider uses a raw HTTP NDJSON parser instead of a heavy SDK, making it extremely fast for local development and edge deployments.
*   **Minimal Overhead**: The streaming wrapper adds negligible latency to the `Recv()` call, ensuring that your user’s UI remains snappy.
*   **Context Support**: Full support for `context.Context` ensures that if your user closes their browser tab or cancels the request, the underlying LLM stream is terminated immediately to save costs.
