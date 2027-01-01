# Changelog

All notable changes to Otellix are documented here. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and Otellix uses [Semantic Versioning](https://semver.org/). For releases before v1.6.0, see the [GitHub releases](https://github.com/oluwajubelo1/otellix/releases).

## [1.15.0] - 2027-01-01

The Laravel Go package and the Fiber middleware still require v1.12.0. To get this release with them, run `go get github.com/oluwajubelo1/otellix@v1.15.0`.

### Added

- **Agent runs, with limits on what a run spends and how many calls it makes.** An agent calls a model in a loop, and a bug can turn ten calls into hundreds. `otellix.StartRun(ctx, agent, opts...)` starts a run. Every call made with its context through `Trace`, `TraceStream` or the SDK middleware counts towards it, and the run stops before the call that would go past `WithRunLimit(usd)` or `WithRunMaxCalls(n)`. The refused call isn't sent and returns a `*RunLimitError`, which says which limit stopped it, and a stream is cut off part way when it reaches the cost limit. A run's span, `invoke_agent {agent}`, is the parent of its calls' spans, so a whole run is one trace. A run started with another run's context is a sub-run, whose calls count towards both runs' limits, so a sub-agent can't escape the limits of the agent that started it. Run limits are checked before budgets, and always refuse, whatever the budget's `FallbackAction`. Runs are kept in memory, so a run covers the calls made in one process. `Run` reports what it has spent, how many calls it has made and what's left, and `RunFromContext` finds the run a context belongs to. See [Agent Runs](docs/agent-runs.md).
- **`openai.NewResponses`, an OpenAI provider for models that are only on the Responses API**, such as `gpt-5.4-pro` and `gpt-5.3-codex`. `openai.New` uses Chat Completions, where calls to them fail with a 404. `NewResponses` takes the same options as `New`, and its calls and streams are charged and checked against budgets and runs in the same way. A response that OpenAI reports as failed, or an `error` event in a stream, returns an error, and `rate_limit_exceeded` returns a `RateLimitError`. OpenAI stores what goes through the Responses API unless a request turns that off: add `option.WithJSONSet("store", false)` to turn it off for every request. See [Pro and codex models](docs/providers.md#pro-and-codex-models).
- **Prices that depend on how long a prompt is.** `PricingEntry` has a `LongPrompt` field, a `LongPromptPricing` with the prices that apply above `AbovePromptTokens`. When a call's input, cache-read and cache-write tokens add up to more than that, every token of the call is charged at those prices, output included, as Anthropic and OpenAI charge them. The check before a call uses the same rule on its estimate. Entries without `LongPrompt` cost what they did. See [Prices that depend on prompt length](docs/providers.md#prices-that-depend-on-prompt-length).
- **Prices for current Claude models:** Claude Opus 5.5 and Sonnet 5.5, Fable and Mythos 5.1 and 5.2, and Haiku 5.5, which costs more for prompts over 100,000 tokens.
- **Prices for current OpenAI models:** `gpt-6.3-astra`, `gpt-6.2-astra`, `gpt-6.2-sol`, `gpt-6.1-sol`, `gpt-6.1-terra`, `gpt-6-astra`, `gpt-6-sol` and `gpt-6-luna`, the `-healthcare` versions of seven of them, `gpt-5.6-sol`, `gpt-5.6-terra`, `gpt-5.6-luna`, `gpt-5.4-pro`, `gpt-5.3-codex`, `gpt-5.2`, `gpt-5.2-pro` and `gpt-5.1`. All but the last four get OpenAI's higher prices for prompts over 272,000 tokens.
- **Streams record the time between their chunks**, on the GenAI conventions' `gen_ai.client.inference.time_per_output_chunk` histogram, in seconds, in the default and `gen_ai` modes. For each chunk after the first, it records the time since the one before, so it shows how fast an answer comes once it has started. A chunk is an event with text, so events with only usage don't count, and a stream with one chunk records nothing. It has the same buckets and labels as time to first chunk. See [Time between chunks](docs/semantic-conventions.md#time-between-chunks).
- A `net/http` example, `examples/net-http`, and a [net/http](docs/middleware.md#nethttp) section in the middleware guide: attributing calls to users in a server built on the standard library, with no middleware.
- A worked example in the [caching guide](docs/caching.md) of why calls with the same number of tokens cost different amounts, depending on how many are fresh input, cache reads and cache writes, checked with `CalculateCost`.
- `examples/budget-guardrail` shows a per-user budget refusing a call before it's sent, on real Claude calls if `ANTHROPIC_API_KEY` is set, and counts the requests that reached the provider. The README has a recording of it.

### Changed

- **Calls to models whose price was missing or too low now cost what the provider charges, so they use up budgets and run limits sooner.** That includes every model listed under Added, which were costed at $0 and, by default, let through by every budget, and the models under Fixed whose prices were too low. Calls to `claude-sonnet-5` cost less.
- **Dashboards show `rate_limit` where they showed `_OTHER`, or `unknown` on the original metrics**, since rate limits are now recognised. See Fixed.
- **Otellix sends more metric series in the default and `gen_ai` modes when your app streams**, since the new histogram sends 15 series in Prometheus for each set of labels. To turn it off, drop it with an OpenTelemetry View: see [Time between chunks](docs/semantic-conventions.md#time-between-chunks).
- An Anthropic stream that fails part way returns Otellix's errors, as a failed call does: a `RateLimitError`, a `TimeoutError` when its context is cancelled or times out, or a `ProviderError`. It returned the SDK's error before. Otellix's errors wrap the SDK's, so `errors.Is` and `errors.As` still find it.

### Fixed

- **A provider's rate limit, HTTP 429, was never recognised.** The OpenAI, Anthropic and Gemini providers returned it as a `ProviderError`, so `errors.As` for a `*providers.RateLimitError` never matched, and spans and metrics recorded `error.type` as `_OTHER`, not `rate_limit`. They now return a `RateLimitError`, and for OpenAI and Anthropic its `RetryAfter` holds the response's `Retry-After` header. Gemini's SDK doesn't pass headers on, so its `RetryAfter` is empty. The OpenAI and Anthropic SDKs retry a 429 twice by default, so the error comes once those retries have failed.
- **Some prices were wrong. Most were too low, so budgets let through more than they should.**
  - `claude-haiku-4-5` cost Haiku 3.5's price, $0.80 and $4 per million input and output tokens. It's now $1 and $5.
  - `gpt-5.4-mini` is now $0.75 and $4.50, not $0.30 and $1.50, so its calls had been counted at 33–40% of their cost. `gpt-5.4-nano` is now $0.20 and $1.25, not $0.10 and $0.50.
  - The cached-input prices of `gpt-4.1`, `gpt-4.1-mini` and `gpt-5.5-pro` are now $0.50, $0.10 and $30, not $0.20, $0.04 and $3.
  - `gpt-5.4`, `gpt-5.5` and `gpt-5.5-pro` get OpenAI's higher prices for prompts over 272,000 tokens.
  - `claude-sonnet-5` was too high: it's now $2 and $10, not $3 and $15, since Anthropic kept its launch price.
- **Gemini calls report the model version that answered**, such as `gemini-2.0-flash-001`, as `gen_ai.response.model` and in `CallResult.Model`, when Gemini returns one. They reported the model that was asked for. Pricing still uses the model that was asked for.
- The caching guide said cache writes are usually charged at the input price. They're charged at the model's cache-write price, which can be more: $2.50 rather than $2 per million tokens for Claude Sonnet 5.5.

## [1.14.0] - 2026-12-13

### Added

- **Streams record how long they took to send their first chunk**, as the GenAI conventions define it: on the `gen_ai.client.inference.time_to_first_chunk` histogram, in seconds, and on the stream's span as `gen_ai.response.time_to_first_chunk`, in the default and `gen_ai` modes. It's the wait before a user sees any of a streamed answer. It's timed from when `TraceStream` starts the stream, so it includes connecting to the provider, to when the first chunk arrives, before your code sees it. Events with only usage aren't chunks, and calls that don't stream, or streams that end or fail before a chunk, aren't recorded. The histogram has the conventions' buckets, from 0.01 to 60 seconds, and no `error.type` label. Otellix's streams carry text, so for a model that thinks or calls a tool before it answers, this is the time to its first text. The Laravel Go package and the Fiber middleware require v1.12.0, so with them, run `go get github.com/oluwajubelo1/otellix@v1.14.0` to get it. See [Time to first chunk](docs/semantic-conventions.md#time-to-first-chunk).
- A "P95 Time to First Chunk by Model" panel on the Grafana dashboard built on the conventions' metrics. The Docker demo's `chat` calls now stream, so the panel has data.

### Changed

- **Otellix sends more metric series in the default and `gen_ai` modes when your app streams**, since the histogram sends 15 series in Prometheus for each set of labels. To turn it off, drop it with an OpenTelemetry View: see [Time to first chunk](docs/semantic-conventions.md#time-to-first-chunk).

## [1.13.0] - 2026-12-13

### Added

- **Calls are recorded on the GenAI conventions' per-call token histograms**, `gen_ai.client.inference.operation.input_tokens` and `gen_ai.client.inference.operation.output_tokens`, in the default and `gen_ai` modes. Where the token counters show how many tokens your app uses in total, these show how big each call is, for percentiles and outliers, such as a prompt that grows with every message of a conversation. They use the conventions' buckets, from 1 to 67,108,864 tokens, and the same labels as `gen_ai.client.inference.duration`. Every call is recorded, a failed one with its `error.type`, and with 0 tokens if it reported none. Input tokens include cached tokens, and there's no `gen_ai.token.modality` label, as the conventions ask. The Laravel Go package and the Fiber middleware require v1.12.0, so with them, run `go get github.com/oluwajubelo1/otellix@v1.13.0` to get the histograms. See [Tokens per call](docs/semantic-conventions.md#tokens-per-call).
- A "P95 Tokens per Call by Model" panel on the Grafana dashboard built on the conventions' metrics, `examples/docker-compose/dashboards/otellix-genai.json`.

### Changed

- **Otellix sends more metric series in the default and `gen_ai` modes**, since each histogram sends 17 series in Prometheus for each set of labels. To turn them off, drop them with an OpenTelemetry View: see [What they cost](docs/semantic-conventions.md#what-they-cost).

## [middleware/fiber v0.3.0] - 2026-12-13

This release is of the Fiber middleware alone. Otellix itself stays at v1.12.0.

### Changed

- **The Fiber middleware requires Otellix v1.12.0, so by default the request span records the user and project under the names of the OpenTelemetry GenAI semantic conventions as well as the original `llm.*` names**: `user.id`, `otellix.user.id`, `otellix.user.verified`, `otellix.project.id`, `otellix.project.verified` and `otellix.user.attributed`. LLM spans and metrics get the conventions' names too. To record only one set, call `otellix.SetSemanticConventions` or set `OTELLIX_SEMCONV`: `gen_ai` for the conventions' names, or `legacy` for the original ones. If your app required an Otellix version before v1.12.0, upgrading the middleware also brings in the releases since then. See [What gets recorded on the request span](docs/middleware.md#what-gets-recorded-on-the-request-span).

### Fixed

- The middleware guide listed only the original `llm.*` names for the request span, though the Gin and Echo middleware have recorded the GenAI names too since v1.12.0. It now lists both.

## [integrations/laravelgo v0.6.0] - 2026-12-13

This release is of the Laravel Go package alone. Otellix itself stays at v1.12.0.

### Changed

- **The package requires Otellix v1.12.0, so by default LLM spans and metrics record the names of the OpenTelemetry GenAI semantic conventions as well as the original `llm.*` names**, such as `user.id`, `gen_ai.provider.name` and `gen_ai.usage.input_tokens`. To record only one set, set `OTELLIX_SEMCONV` in `.env`: `gen_ai` for the conventions' names, or `legacy` for the original ones. Recording both sends about twice as many metric series. See [The OpenTelemetry GenAI names](docs/laravel-go.md#the-opentelemetry-genai-names).

### Fixed

- **Calls through Otellix's Gemini provider are charged the right amount.** With v1.12.0, cached tokens are no longer charged twice, and thinking and tool-result tokens are charged. Calls that use cached content cost less than before, and calls to thinking models cost more, so they use up budgets sooner. See [Gemini token counts](docs/providers.md#gemini-token-counts).

## [1.12.0] - 2026-12-13

### Added

- **Spans record the names of the OpenTelemetry GenAI semantic conventions**, version 0.1.0, as well as Otellix's original `llm.*` names, so tools built for the conventions can read Otellix's spans. They include `gen_ai.provider.name`, `gen_ai.request.model`, `gen_ai.usage.input_tokens`, `error.type` and `user.id`. Cost, budgets and identity, which the conventions don't cover, get `otellix.*` names, such as `otellix.cost.usd`. Spans also record `gen_ai.response.model`, `gen_ai.request.max_tokens`, `gen_ai.request.temperature` and `gen_ai.request.stream`, which had no original names. See [Semantic Conventions](docs/semantic-conventions.md).
- **Calls are recorded on the conventions' metrics too**: `gen_ai.client.inference.duration`, in seconds, which counts failed calls with their `error.type`, and the `gen_ai.client.inference.usage.*` token counters. Cost and calls to unpriced models get `otellix.client.inference.cost.usd` and `otellix.client.inference.unpriced`, with the same labels, so cost can go next to token usage in one query. See [What metrics record](docs/semantic-conventions.md#what-metrics-record).
- **`SetSemanticConventions`, or the `OTELLIX_SEMCONV` environment variable, chooses which names Otellix records**: both (`SemConvDup`, or `dup`, the default); only the conventions' names (`SemConvGenAI`, or `gen_ai`), which also names spans as the conventions do, such as `chat gpt-4o`; or only the original names (`SemConvLegacy`, or `legacy`), as before this release. `GenAISemConvVersion` holds the version of the conventions Otellix follows. See [The three modes](docs/semantic-conventions.md#the-three-modes).
- `providers.ModalityReporter`, which a provider implements to say whether the tokens it counts are text, image or audio, for the conventions' `gen_ai.token.modality` label. The Anthropic, OpenAI, Gemini and Ollama providers report text. Other providers, and the SDK middleware, are recorded as `unknown`. See [Token modality](docs/semantic-conventions.md#token-modality).
- A second Grafana dashboard in the Docker demo stack, built on the conventions' metrics: `examples/docker-compose/dashboards/otellix-genai.json`.
- An agent skill that teaches coding agents to set up the Laravel Go package, installed with `npx skills add oluwajubelo1/otellix`. See [With a coding agent](docs/laravel-go.md#with-a-coding-agent).

### Changed

- **By default, Otellix records both sets of names, so spans have more attributes, and Otellix sends about twice as many metric series.** Nothing you built on the original names breaks. If your metrics backend bills by series, move your dashboards to the new names and switch to `SemConvGenAI`, or keep the original names alone with `SemConvLegacy`. The conventions count cached tokens as input tokens, so `gen_ai.usage.input_tokens` is larger than `llm.input_tokens` for calls that use the prompt cache. See [Moving from `llm.*` to `gen_ai.*`](docs/semantic-conventions.md#moving-from-llm-to-gen_ai).
- A stream that fails to start records `llm.error_message` on its span, as other failed calls do.

### Fixed

- **Gemini calls were charged the wrong amount.** Gemini's prompt count includes cached content, which the provider also reported as cache reads, so cached tokens were charged twice, at the input and the cache-read price. Gemini counts a thinking model's thinking apart from its answer, and bills it as output, but the provider left it out, so calls to thinking models, such as Gemini 2.5 Pro, were undercharged and could spend past a budget. Tool results, which Gemini bills as input, were left out too. The provider now counts each token once, in calls and streams, so a call's tokens add up to Gemini's total: calls that use cached content cost less than before, and calls to thinking models cost more. Gemini streams report their cache reads too. See [Gemini token counts](docs/providers.md#gemini-token-counts).

## [integrations/laravelgo v0.5.2] - 2026-12-04

This release is of the Laravel Go package alone. Otellix itself stays at v1.11.2.

### Fixed

- **A budget could refuse a stream after its whole answer had arrived.** The package required Otellix v1.11.1, which checked the budget against the usage that OpenAI, Anthropic and Ollama send after a stream's answer. So a stream whose usage took the user over their limit ended with a refusal rather than `io.EOF`, and a handler that collects the answer before responding, as the Laravel Go guide's does, answered 429, for an answer the user had been charged for. The package now requires Otellix v1.11.2, which charges that usage when the stream ends, without cutting the stream off, and checks the user's next call against it. See [Making LLM calls](docs/laravel-go.md#making-llm-calls).

## [1.11.2] - 2026-12-04

### Fixed

- **A budget could cut a stream off after the last of its text.** Some providers send a stream's usage once its text is complete, on an event with no token: OpenAI in a last chunk, Anthropic in `message_delta`, and Ollama in its final line. Otellix checked the budget against that event, so with `FallbackBlock`, a stream whose usage took it over a limit ended with a `BudgetExceededError` rather than `io.EOF`, once its whole answer had arrived. An application that collects the answer before responding answered with the error, for an answer it had been charged for. Through the SDK middleware, the SDK's stream ended with the error, without the usage. Otellix now checks the budget when an event brings a token, which is what a cutoff stops. Usage that comes after the last token is charged when the stream ends, and the user's next call is checked against it, as for a call that costs more than its estimate. For the same reason, that usage doesn't call `OnExceeded`, whatever the `FallbackAction`: the next call over the limit does. Usage sent part way, on an event of its own, such as Anthropic's input tokens, is checked with the next token. See [Token Tracking](docs/streaming.md#token-tracking).

## [integrations/laravelgo v0.5.1] - 2026-12-03

This release is of the Laravel Go package alone. Otellix itself stays at v1.11.1.

### Fixed

- **Streams through Otellix's OpenAI provider, which the Laravel Go guide uses, were charged for an estimate, not their usage.** The package required Otellix v1.11.0, whose OpenAI provider didn't ask OpenAI for a stream's usage. So each stream was charged for no input tokens, and one output token for each token streamed, and barely counted against the user's budget. The package now requires Otellix v1.11.1, whose provider asks for the usage, so streams are charged for it. A stream whose usage takes it over a limit is cut off when the usage arrives, after the last of the answer: see [Making LLM calls](docs/laravel-go.md#making-llm-calls). In tests, a stream from `providers.MockProvider` now costs what its `Result` says, since v1.11.1 counts the usage sent with the end of a stream.

## [1.11.1] - 2026-12-03

### Fixed

- **Streams through the OpenAI provider were charged for an estimate, not their usage.** OpenAI reports a stream's usage only when the request asks for it, with `stream_options.include_usage`, and the provider didn't ask. So every stream was charged for no input tokens, and one output token for each token streamed, however long its prompt. Streams now ask for their usage, and are charged for it, cached tokens included. OpenAI sends it in a last chunk, after the text, so with `FallbackBlock`, a stream whose usage takes it over a limit now ends on that chunk with a `BudgetExceededError`, rather than `io.EOF`. If an OpenAI-compatible server rejects `stream_options`, pass `option.WithJSONDel("stream_options")` to `openai.New`. See [OpenAI streams](docs/providers.md#openai-streams).
- **Usage sent on the event that ends a stream was ignored.** A provider can send a stream's final token counts on the event it returns with `io.EOF`, or with an error, and `Stream.Recv` dropped them. The stream was charged for its estimate instead: one output token for each token streamed, and no input tokens. `providers.MockProvider` sends its usage that way, so in tests a stream cost what its five tokens did, whatever the mock's `Result`. Otellix now counts that usage in the cost it records, in spans, metrics, budgets and analytics. Tests that stream from the mock with a `Result` now see its cost, and the user's next call is checked against it, so a test that relied on the old, smaller cost needs updating. See [Token Tracking](docs/streaming.md#token-tracking).
- `providers.MockProvider`'s streams report its `Result`'s cache tokens too, not just its input and output tokens.
- The streaming guide described a `StreamEvent` with a `CostUSD` field, and said each event carries the stream's running tokens and cost. `StreamEvent` has no cost, and `Recv` returns each event as the provider sent it.
- The providers guide's examples imported the wrong module path, `github.com/oluwajubelo/otellix`, and its OpenAI example called `openai.WithAPIKey`, which the provider doesn't have. They now import `github.com/oluwajubelo1/otellix`, and the OpenAI example passes `option.WithAPIKey` from OpenAI's Go SDK.

## [1.11.0] - 2026-12-03

### Added

- **`BudgetEnforcer.Spenders`, which lists every budget with spend in its window, the highest spend first**: each user's, each project's, and the one that calls with no user share. Each comes as a `BudgetSpend`, with the user or project, what's been spent, holds included, the limit, and when the budget resets. `UserSpend` and `ProjectSpend` look up one budget. Use them to show spend on an admin page or in a report. See [Seeing what's been spent](docs/budget-guardrails.md#seeing-whats-been-spent).
- `BudgetLister`, which a budget store implements to list the budgets it holds, as `Spenders` needs. `InMemoryBudgetStore` and the Redis store implement it. The Redis store finds its keys with `SCAN`, on every node of a Redis Cluster or Ring, so listing doesn't hold Redis up. A store of your own needs a `BudgetKeys` method: see [Stores that can list their budgets](docs/budget-guardrails.md#stores-that-can-list-their-budgets).
- **In the Laravel Go package, an `otellix:spend` command**, which lists the budgets with the most spend in the current window, with what's left of each limit and when it resets. `--user` and `--project` look up one budget, and `--top` says how many to list. It reads spend from Redis, so it needs `OTELLIX_BUDGET_STORE=redis`. With the memory store, it says why it can't see your servers' spend rather than show an empty table. Released as `integrations/laravelgo` v0.5.0, which requires this release. See [Seeing what's been spent](docs/laravel-go.md#seeing-whats-been-spent).

## [1.10.0] - 2026-12-03

### Added

- **`BudgetConfig.OnExceeded`, which Otellix calls each time a call goes over a limit**, whatever the `FallbackAction`: when Otellix refuses the call, lets it run, or switches it to the fallback model, and when a stream runs past what the budget can still cover. It gets the call's context and a `BudgetExceeded`, with the user, project, spend, limit, reset time, and what Otellix did about the call. So your code can alert your team, or tell the user, even when the call isn't refused. Calls through the SDK middleware call it too, and calls it makes with its context don't call it again. See [Reacting to calls over a limit](docs/budget-guardrails.md#reacting-to-calls-over-a-limit).
- **In the Laravel Go package, a `BudgetExceeded` event**, dispatched with Laravel's events each time a call goes over a limit, so your listeners can log it, email the user, or alert your team. A listener's error is reported, and doesn't change what happens to the call. Released as `integrations/laravelgo` v0.4.0, which requires this release. See [Listening for calls over a limit](docs/laravel-go.md#listening-for-calls-over-a-limit).
- `FallbackAction.String`, so `fmt` prints an action as `block`, `notify` or `downgrade`, rather than `0`, `1` or `2`.

### Fixed

- The Laravel Go guide, and the comment on `FallbackNotify`, said that a call `notify` lets run gets a `budget.exceeded` event on its span. The event is `budget.warning`, and Otellix adds it only if the call leaves no budget.
- The streaming docs said that a budget cuts a stream off part way whatever its `FallbackAction`. Only `FallbackBlock` does: with the others, the stream carries on.

## [integrations/laravelgo v0.3.0] - 2026-12-03

This release is of the Laravel Go package alone. Otellix itself stays at v1.9.0.

### Added

- **In the Laravel Go package, a call over a budget answers 429 Too Many Requests.** `otellixlaravel.Trace` and `TraceStream` return a budget's refusal as Laravel's 429 error, with a `Retry-After` header holding the seconds until the budget resets. So the `web.Fail(err)` a handler already has answers the way Laravel answers any 429: `{"message": "Too Many Requests"}` to a request that expects JSON, and otherwise the application's `errors/429.html` view or Laravel's error page. Neither shows the user's spend or limit. See [What happens over a limit](docs/laravel-go.md#what-happens-over-a-limit).
- `otellixlaravel.HTTPError`, which turns a budget's refusal from anywhere else into the same 429, and returns any other error as it is. `Recv` returns a refusal part way through a stream on its own, and so does an SDK call through the SDK middleware.

### Changed

- **The Laravel Go package's `Trace` and `TraceStream` return a refusal as a `*web.Error` that wraps the `*otellix.BudgetExceededError`,** not the budget error itself. `errors.As` and `errors.AsType` still find it, but a type assertion such as `err.(*otellix.BudgetExceededError)` doesn't, and the message now starts with "Too Many Requests: ". `web.Fail` used to answer a refusal with a 500 and report it as a failure. Laravel doesn't report 4xx errors, so a job that fails because of a budget is no longer reported to the error handler either. It's still in the failed jobs table, with the budget's details in its error. See [In queued jobs](docs/laravel-go.md#in-queued-jobs).

## [1.9.0] - 2026-12-03

### Fixed

- **A refused call's `BudgetExceededError` reported $0 spent with a store that needs the call's context.** `Trace` and `TraceStream` read the store with `context.Background()` to fill in the error, and to work out the budget left after a call, rather than the call's context. A store that finds its connection or tenant in the context couldn't, so `CurrentSpend` was 0. Every store read now gets the call's context.

### Added

- **Laravel Go budgets in Redis**, shared by every server. Set `OTELLIX_BUDGET_STORE=redis` and the package keeps spend in the application's own Redis connection: `default`, or the one `OTELLIX_REDIS_CONNECTION` names. `OTELLIX_REDIS_PREFIX` sets the key prefix, which defaults to the application's name, so applications sharing a Redis server keep separate budgets. Redis Cluster connections work too. The application refuses to start if the connection doesn't exist. Released as `integrations/laravelgo` v0.2.0. See [One server or many](docs/laravel-go.md#one-server-or-many).
- `otellixredis.NewUniversalRedisBudgetStore`, a Redis store on any go-redis client: one server, a Sentinel failover client, a Redis Cluster or a Ring. With a Cluster or a Ring, it puts the key prefix in a hash tag, such as `{otellix:budget}`, so a call's user and project keys share a hash slot. Without the tag, a cluster would refuse every check of two keys, and calls would run without their limits. See [Budget stores](docs/budget-guardrails.md#2-budget-stores-otellixbudgetstore).
- `BudgetEnforcer.BudgetErrorContext` and `BudgetEnforcer.RemainingContext`, which read the stores with the context you pass. `BudgetError` and `Remaining` still use `context.Background()`.

## [1.8.0] - 2026-12-03

This release closes several ways around a budget. Four fixes change default behaviour, listed first: read them before upgrading.

### Changed (breaking)

- **Budgets only apply limits to verified identity.** The HTTP middleware read the user from a JWT without checking its signature, and the project from the `X-Project-ID` header, so a caller could send a new user ID with every request to get a fresh per-user budget, or name another tenant's project to spend its budget. Otellix now tracks whether each ID was verified. If a budget limit would depend on an unverified one, the call returns `*otellix.UnverifiedIdentityError` and the provider isn't called. IDs from `WithUserFromContext`, `WithProjectFromContext`, the new `WithVerifiedJWT`, `WithUserID`/`WithProjectID` and `ContextWithUser`/`ContextWithProject` are verified. Unverified IDs still attribute calls on spans and in metrics. See [Verified Identity & Budgets](docs/verified-identity.md).
- **Calls with no user are refused when only per-user limits apply.** A call with no user ID skipped `PerUserLimit`, so a request that left out its token, or sent one that failed verification, wasn't limited at all. If a budget sets `PerUserLimit` but not `UnattributedLimit`, such calls now return `*otellix.UnattributedCallError`. Give background jobs a user ID with `WithUserID`, or set `UnattributedLimit` to cap all calls with no user together.
- **The middleware no longer reads `X-Project-ID` by default.** Read the project from your auth with `WithProjectFromContext`, or opt back in, unverified, with `WithProjectHeader("X-Project-ID")`.
- **Request deduplication keeps results within a user by default.** Identical requests from different users, including across tenants, were served each other's results. The new `CacheConfig.Scope` defaults to `CacheScopeUser`; `CacheScopeProject` shares within a project, and `CacheScopeGlobal` keeps the old behaviour. See [Request Deduplication](docs/request-deduplication.md#who-shares-results-scope).
- With the Fiber middleware, upgrade `middleware/fiber` to v0.2.0 alongside this release. Earlier Fiber versions can't mark IDs as verified, so budgets treat all their IDs as unverified.

### Fixed

- **Concurrent streams could overshoot a budget.** A stream held only its estimate, and what it spent beyond that was invisible to other calls until it finished: 5 streams at once against a $0.05 limit spent $0.25. A stream now reserves more, atomically, as soon as it runs past what it holds, so concurrent streams can't overshoot together. This needs no new store method.
- **Streams read to the end without `Close()` weren't charged.** A stream is now finished, and its cost recorded, at `io.EOF` or on an error. A stream that fails part way is charged for what it streamed, and its span marked as an error.
- **SDK responses without usage cost $0.** Some OpenAI-compatible servers and proxies leave `usage` out, and the SDK middleware recorded zero tokens. It now charges an estimate and sets `llm.usage_estimated` on the span.
- The dedup cache key left out `Temperature` and `Extra`, so a request with tools or a response format could be served the result of one without. Both are now in the key, and the key's fields can no longer run into each other.
- **Redis instances with different windows deleted each other's spend.** The Redis store deleted spend from before its own window's start, so an instance whose calendar day started later, such as one in a time zone further east, deleted spend that other instances still counted: $1.00 dropped to $0.00 in a test. It now only deletes spend no window could still count, and reports instances whose windows differ through the OpenTelemetry error handler. A Redis store whose calendar window uses `time.Local` also reports a warning. See [Every instance needs the same window](docs/budget-windows.md#every-instance-needs-the-same-window).
- **Streamed calls were missing from `GetBreakdown` and `GetForecast`,** although budgets counted them.
- **LLM spans were lost in apps that trace with a provider of their own.** Otellix always started its spans from OpenTelemetry's global provider. In an app or framework whose spans come from another provider, with no global provider set, as in Laravel Go, they were dropped. With both set, they were exported apart from the request they belonged to. `Trace`, `TraceStream`, the SDK middleware and the Gin, Echo and Fiber middleware now start their spans from the provider of the recording span in the context, and use the global provider only when there isn't one. Fiber needs `middleware/fiber` v0.2.0. Metrics still use the global meter provider. See [Tracer Providers](docs/tracer-providers.md).

### Changed

- `GetForecast` uses the calendar month in UTC, not the server's local time zone, so every server agrees on when the month starts. Use the new `GetForecastIn` for another zone.
- For rolling windows, `BudgetExceededError.ResetAt` is in UTC rather than the server's local time zone. Calendar windows still give it in the window's zone. See [Showing reset times to users](docs/budget-windows.md#showing-reset-times-to-users).

### Added

- **A Laravel Go package**, `integrations/laravelgo`. Install it in `bootstrap/app.go` with `otellixlaravel.New()`, then make calls with `otellixlaravel.Trace(r, ...)`. Each call is charged to the signed-in user, and optionally their project, and kept within per-user, per-project and no-user limits set in `.env`. Its span sits inside Laravel's request, job or command span. It's a separate module, because Laravel Go needs Go 1.27, and it's released as `integrations/laravelgo` v0.1.0. See [Laravel Go](docs/laravel-go.md).
- `UnattributedCallError`, returned for calls with no user under a budget with per-user limits and no `UnattributedLimit`.
- `WithVerifiedJWT(keyFunc, opts...)` middleware option, which checks the JWT's signature and expiry before reading the user.
- `otellix.ContextWithUnverifiedUser` and `otellix.ContextWithUnverifiedProject`, for your own middleware to attribute calls from IDs callers control.
- `llm.user_verified` and `llm.project_verified` span attributes, and `llm.usage_estimated` for calls whose usage was estimated.
- `CacheConfig.Scope`, with `CacheScopeUser`, `CacheScopeProject` and `CacheScopeGlobal`.
- `BudgetConfig.UserStore` and `BudgetConfig.ProjectStore`, so user and project limits can have different windows: for example, a rolling 24 hours for users, which is fair in every time zone, and a calendar month for projects. See [Users in many time zones](docs/budget-windows.md#users-in-many-time-zones).
- `GetForecastIn(key, loc)`, a forecast for the calendar month in a given time zone.
- `BudgetWindow.String()` and `BudgetWindow.Location()`.
- A [Spend Analytics](docs/analytics.md) guide for `GetBreakdown`, `GetForecast` and `GetOptimizationSuggestions`.

## [1.7.0] - 2026-10-24

### Added

- **SDK middleware for the official OpenAI and Anthropic Go SDKs.** `otellixopenai.Middleware(...)` and `otellixanthropic.Middleware(...)` plug into `option.WithMiddleware`, so existing SDK calls are traced, costed and budgeted with no change to the code making them. They cover OpenAI Chat Completions and Responses, and Anthropic Messages, streaming or not. Blocked calls return Otellix's error without being sent or retried, streams are cut off mid-stream when the budget runs out, and `FallbackDowngrade` rewrites the model in the request. See [SDK Middleware](docs/sdk-middleware.md).

## [1.6.1] - 2026-10-24

### Fixed

- **Streams read the budget store on every token.** The mid-stream budget check made two store reads per token, which with Redis meant thousands of network round trips for one long stream. It now reads spend on the first token and re-reads only when the stream's cost would use up the headroom it saw, or once a second. The cutoff is still exact for a single stream.
- **OpenAI cached tokens were charged twice.** OpenAI's `prompt_tokens` includes cached tokens, and the OpenAI provider reported them both as input (full price) and as cache reads. Input now excludes them, so cached prompts cost what OpenAI bills.
- Streams now count prompt-cache tokens. They were ignored, so streamed calls with Anthropic or OpenAI prompt caching were costed as if nothing was cached.

### Added

- `CacheReadTokens` and `CacheWriteTokens` on `providers.StreamEvent`, filled in by the Anthropic and OpenAI providers.

## [1.6.0] - 2026-10-24

### Fixed

- **Concurrent calls could overshoot a budget.** The budget check read spend, called the provider, then recorded spend, so calls running at the same time all saw the same spend and all went ahead. In a test of 20 simultaneous calls against a limit with room for 3, all 20 ran and spent almost 6× the limit. Budgets now reserve each call's estimated cost atomically before the call and settle to the actual cost after it, so exactly 3 run. See [Budget Reservations](docs/budget-reservations.md).

### Added

- `BudgetReserver` interface, implemented by `InMemoryBudgetStore` and `RedisBudgetStore`, for stores that can check and hold spend in one atomic step. In Redis this is a single Lua script, so it holds across every instance of your app.
- `BudgetEnforcer.Reserve` and `Reservation`, for using reservations directly.
- `EstimateCallCost`, which estimates a call's cost from its prompt and expected output.
- `BudgetConfig.EstimatedOutputTokens` and `BudgetConfig.ReserveWorstCase` to tune the pre-call estimate.
- `BudgetConfig.UnpricedModel` (`UnpricedAllow`, `UnpricedBlock`), `BudgetConfig.UnpricedModelPrice` and `UnpricedModelError`, for calls to models with no pricing. See [Unpriced Models](docs/unpriced-models.md).
- `llm.pricing_missing` span attribute, `otellix.llm.calls.unpriced` metric, and a once-per-model warning through the OpenTelemetry error handler when a model has no pricing.
- `SetMetricLabels` to drop the `user_id` (or `project_id`, `feature_id`) metric label, which can overload Prometheus with many users. See [Metric Labels & Cardinality](docs/metric-labels.md).
- `user_attributed` metric label (`true`/`false`) on every metric.

### Changed

- The pre-call cost estimate now counts the prompt's input tokens, and caps assumed output at `params.MaxTokens`. Earlier versions assumed 500 input and 500 output tokens for every call. **Long prompts can now be blocked by a budget they used to pass.**
- `TraceStream` now reserves the estimated cost before a stream starts, as `Trace` does. Earlier versions only checked that spend was under the limit, so **a stream now needs room for its estimate to start**.
- The bundled Grafana dashboard's unattributed panels filter on `user_attributed="false"` instead of `user_id=""`.
- `BudgetExceededError.CurrentSpend` and `BudgetStatus.Usage` include the holds of calls still in flight.

[1.15.0]: https://github.com/oluwajubelo1/otellix/compare/v1.14.0...v1.15.0
[1.14.0]: https://github.com/oluwajubelo1/otellix/compare/v1.13.0...v1.14.0
[1.13.0]: https://github.com/oluwajubelo1/otellix/compare/v1.12.0...v1.13.0
[middleware/fiber v0.3.0]: https://github.com/oluwajubelo1/otellix/compare/middleware/fiber/v0.2.0...middleware/fiber/v0.3.0
[integrations/laravelgo v0.6.0]: https://github.com/oluwajubelo1/otellix/compare/integrations/laravelgo/v0.5.2...integrations/laravelgo/v0.6.0
[1.12.0]: https://github.com/oluwajubelo1/otellix/compare/v1.11.2...v1.12.0
[integrations/laravelgo v0.5.2]: https://github.com/oluwajubelo1/otellix/compare/integrations/laravelgo/v0.5.1...integrations/laravelgo/v0.5.2
[1.11.2]: https://github.com/oluwajubelo1/otellix/compare/v1.11.1...v1.11.2
[integrations/laravelgo v0.5.1]: https://github.com/oluwajubelo1/otellix/compare/integrations/laravelgo/v0.5.0...integrations/laravelgo/v0.5.1
[1.11.1]: https://github.com/oluwajubelo1/otellix/compare/v1.11.0...v1.11.1
[1.11.0]: https://github.com/oluwajubelo1/otellix/compare/v1.10.0...v1.11.0
[1.10.0]: https://github.com/oluwajubelo1/otellix/compare/v1.9.0...v1.10.0
[integrations/laravelgo v0.3.0]: https://github.com/oluwajubelo1/otellix/compare/integrations/laravelgo/v0.2.0...integrations/laravelgo/v0.3.0
[1.9.0]: https://github.com/oluwajubelo1/otellix/compare/v1.8.0...v1.9.0
[1.8.0]: https://github.com/oluwajubelo1/otellix/compare/v1.7.0...v1.8.0
[1.7.0]: https://github.com/oluwajubelo1/otellix/compare/v1.6.1...v1.7.0
[1.6.1]: https://github.com/oluwajubelo1/otellix/compare/v1.6.0...v1.6.1
[1.6.0]: https://github.com/oluwajubelo1/otellix/compare/v1.5.0...v1.6.0
