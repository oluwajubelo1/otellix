# Agent Runs

An agent calls a model in a loop. It plans, calls a tool, reads the result and calls the model again, until it has an answer. One task can take ten calls. A bug can make it take hundreds: a prompt that never lets the agent finish, a tool that keeps failing, or a plan that keeps changing. Each call can also cost more than the last, because the agent sends its whole conversation every time, and the conversation keeps growing.

A **run** is one task carried out by an agent. From v1.15.0, Otellix puts all of a run's calls in one trace, adds up what they cost, and stops the run when it reaches a limit on spend or on calls, before the next call is sent.

Related guides:

- [Budget Guardrails](budget-guardrails.md): limits on what each user and each project spends in a day or a month.
- [Budget Reservations & Cost Estimates](budget-reservations.md): how a call's cost is estimated before it's sent.
- [Native Real-Time Streaming](streaming.md): how a stream is cut off part way.
- [SDK Middleware](sdk-middleware.md): Otellix for calls made with the OpenAI and Anthropic Go SDKs.
- [Semantic Conventions](semantic-conventions.md): the names Otellix records on spans.

---

## Quick start

```go
import (
    "context"
    "errors"
    "fmt"

    "github.com/oluwajubelo1/otellix"
    "github.com/oluwajubelo1/otellix/providers"
)

func answer(ctx context.Context, provider providers.Provider, question string) (string, error) {
    // One run for this task: $0.50 and 20 calls at most.
    ctx, run := otellix.StartRun(ctx, "support-agent",
        otellix.WithRunLimit(0.50),
        otellix.WithRunMaxCalls(20),
    )
    defer run.End()

    messages := []providers.Message{{Role: "user", Content: question}}
    for {
        // Make every call with the run's context.
        result, err := otellix.Trace(ctx, provider, providers.CallParams{
            Model:     "claude-sonnet-4-6",
            Messages:  messages,
            MaxTokens: 1024,
        })

        var stopped *otellix.RunLimitError
        if errors.As(err, &stopped) {
            // The run has reached a limit. The call wasn't sent.
            return "", fmt.Errorf("the agent stopped before it finished: %w", err)
        }
        if err != nil {
            return "", err
        }

        // Your agent's own logic goes here: run the tools the model asked
        // for and add their results to messages, or return its answer.
        _ = result
    }
}
```

That's three changes to an agent's loop:

1. Call `StartRun` when the task starts, with the run's limits. It returns a context that carries the run.
2. Make every call with that context. Calls made with `Trace`, `TraceStream` or the [SDK middleware](sdk-middleware.md) count towards the run.
3. Call `End` when the task is over, usually with `defer`, so the run's span records what the run cost.

To see it work, run the example. Its agent never finishes, because its code waits for a reply that its prompt never asks for, and its run's limits stop it. It needs no API key:

```bash
go run ./examples/agent-run
```

```text
Step 7: Book what to see on stop 7, and check the drive to the next one.

🛑 Step 8 refused before sending: the run has spent $0.0180 of $0.02,
   not enough for another call. The agent stops here.

[otellix] run trip-planner ended | calls: 7 of 10 | cost: $0.018018 of $0.0200
          stopped: run trip-1 of agent "trip-planner" has spent $0.0180 of its $0.0200 limit, which leaves too little for $0.0036 more
```

With `ANTHROPIC_API_KEY` set, it calls Claude instead, for about $0.02.

---

## Runs and budgets

[Budgets](budget-guardrails.md) and runs both limit spend, but over different things:

| | What it limits | Over | Use it to |
| --- | --- | --- | --- |
| A budget | Each user, each project, and calls with no user | A window: a rolling 24 hours, a day or a month | Cap what a user or a customer costs you |
| A run's limits | One task of one agent, sub-agents included | The task, from `StartRun` on | Stop an agent that's stuck in a loop |

Use both. A user with a $5 daily budget could spend all of it in one runaway run. A run limit of $0.50 stops that run and leaves the rest of the user's budget for their other tasks. See [Runs with budgets](#runs-with-budgets).

A run doesn't need a `BudgetConfig`. Its limits apply to its calls on their own.

---

## Starting and ending a run

```go
ctx, run := otellix.StartRun(ctx, "support-agent", options...)
defer run.End()
```

`StartRun` takes:

- **The context the run starts from**, such as the request's context. The run records the user and project in it, if your middleware or `ContextWithUser` put them there.
- **The agent's name**, such as `"support-agent"`. It names the run's span, and goes in its `gen_ai.agent.name` attribute. Use the kind of agent, not something that's different for every run, such as a request ID. `WithRunID` is for that.
- **Options**:

| Option | Default | What it does |
| --- | --- | --- |
| `otellix.WithRunLimit(usd float64)` | No limit | Caps what the run's calls cost in all, in US dollars, sub-runs' calls included. See [The cost limit](#the-cost-limit). |
| `otellix.WithRunMaxCalls(n int)` | No limit | Caps how many calls the run makes, sub-runs' calls included. See [The call limit](#the-call-limit). |
| `otellix.WithRunID(id string)` | A random UUID | The run's ID, such as the ID of the job or the conversation it's for, so you can find its trace by it. |

It returns a new context and the `*otellix.Run`. **Make the run's calls with the new context**, or a context made from it, such as one with a timeout. A call made with any other context, such as `context.Background()` inside a tool, isn't part of the run.

`End` ends the run's span and records the run's totals on it. Call it once the run's calls are done. Calling it again does nothing.

### What a run can tell you

| Method | What it returns |
| --- | --- |
| `run.ID()` | The run's ID |
| `run.Agent()` | The agent's name |
| `run.Spend()` | What the run's calls have cost so far, in US dollars: calls that have returned, and streams that have been closed |
| `run.Calls()` | How many calls the run has made, counting calls still running |
| `run.Remaining()` | What the run can still spend before it reaches its cost limit. See [Wrapping up before the limit](#wrapping-up-before-the-limit). |
| `run.Err()` | The `*RunLimitError` of the first call a limit stopped, or `nil`. See [When a run reaches a limit](#when-a-run-reaches-a-limit). |

They all count the calls of the run's [sub-runs](#sub-agents) too, and they're safe to call from several goroutines.

`otellix.RunFromContext(ctx)` returns the run a context carries, or `nil` if it carries none. Every method is safe to call on `nil`, so code deep inside your agent, such as a tool, can ask about its run without checking first:

```go
func search(ctx context.Context, query string) (string, error) {
    run := otellix.RunFromContext(ctx) // nil outside a run, which is fine
    slog.InfoContext(ctx, "searching", "run", run.ID(), "spent", run.Spend())
    // ...
}
```

---

## The cost limit

`WithRunLimit` caps what the run's calls cost in all. Before each call, Otellix estimates what it will cost, as it does for budgets: the length of the prompt gives its input tokens, and it assumes 500 output tokens, or `MaxTokens` if that's less. It refuses the call if:

> what the run has spent + the estimates of its calls still running + this call's estimate > the limit

A refused call isn't sent, so it costs nothing. If the call has a `BudgetConfig`, the estimate uses its `EstimatedOutputTokens` and `ReserveWorstCase`. See [How the estimate is worked out](budget-reservations.md#how-the-estimate-is-worked-out).

While a call runs, its estimate is **held** against the run. When the call returns, its actual cost takes the estimate's place. So an agent that makes several calls at once, such as one for each of its tools' results, can't overshoot the limit with them: each call has to fit alongside the estimates of the others.

Some things to know:

- **Set `MaxTokens` on your calls.** Without it, Otellix assumes 500 output tokens, and a call that writes more costs more than its estimate. The run can then go a little over its limit. Its next call is refused.
- **Each call costs more than the last.** An agent sends its whole conversation with each call. The estimate counts the prompt, so Otellix refuses the call that wouldn't fit before it's sent, rather than finding out after.
- **A model with no price costs $0**, so it never uses up a cost limit, unless the call's `BudgetConfig` gives it a [fallback price](unpriced-models.md#2-set-a-fallback-price). Give the model a price with `otellix.RegisterModel`, and set a call limit too. See [Unpriced Models](unpriced-models.md).

## The call limit

`WithRunMaxCalls` caps how many calls the run makes. It stops a loop even when each call is cheap, or free.

A call counts once its limits have let it go ahead:

- a call the provider answers counts;
- a call that fails counts, so an agent that keeps retrying a failing call is stopped;
- a call that the [request cache](request-deduplication.md) answers counts, though it costs nothing, so an agent that keeps asking the same thing is stopped;
- a call that a limit refuses doesn't count, whether it's the run's limit or a budget's.

A stream counts as one call.

The OpenAI and Anthropic SDKs retry some failed requests, such as one that got a 429 or a 500. Each attempt goes through the [SDK middleware](sdk-middleware.md), so a call the SDK retries twice counts as three. Allow for that when you choose the limit.

To choose a limit, look at how many calls your agent's runs usually make, and allow two or three times as many.

---

## When a run reaches a limit

The call that would take the run over a limit returns a `*otellix.RunLimitError`, and isn't sent:

```go
result, err := otellix.Trace(ctx, provider, params)

var stopped *otellix.RunLimitError
if errors.As(err, &stopped) {
    if stopped.MaxCallsReached {
        log.Printf("run %s has made %d calls, all it's allowed", stopped.RunID, stopped.Calls)
    } else {
        log.Printf("run %s has spent $%.4f of its $%.2f limit", stopped.RunID, stopped.CurrentSpend, stopped.Limit)
    }
}
```

| `RunLimitError` field | Meaning |
| --- | --- |
| `Agent`, `RunID` | The run whose limit was reached. For a call in a [sub-run](#sub-agents), it can be a run the sub-run is part of. |
| `MaxCallsReached` | `true` if the run had made all the calls it's allowed, `false` if the call didn't fit in what was left of its cost limit |
| `CurrentSpend` | What the run's calls had cost, in US dollars, including the estimates held for its calls still running |
| `Limit` | The run's cost limit, or `0` if it has none |
| `Estimate` | What the call needed to fit: its estimated cost or, for a [stream](#streams) cut off part way, what the stream had cost beyond what it held |
| `Calls` | How many calls the run had made |
| `MaxCalls` | The run's call limit, or `0` if it has none |

What happens next is up to your agent. Usually it stops, and returns an error or what it has so far.

The run keeps the error too: `run.Err()` returns the first one. That helps when an agent framework makes your calls and doesn't pass their errors back to you:

```go
answer, err := framework.Run(ctx, question) // your framework
if stopped := run.Err(); stopped != nil {
    // A limit stopped the run, whatever the framework returned.
}
```

Some things to know:

- **Each call is checked on its own.** After a refusal, a call cheap enough to fit in what's left of the cost limit, such as a short last message, can still go ahead. Once a run has made all its calls, though, every call after that is refused.
- **A run's limits come before budgets.** When a run's limit refuses a call, budgets never see it, so their `FallbackAction` doesn't apply: a run's limits always refuse. See [Runs with budgets](#runs-with-budgets).
- **`BudgetConfig.OnExceeded` isn't called** for a run's limits. It's for [budgets](budget-guardrails.md#reacting-to-calls-over-a-limit). The call's error, and `run.Err()`, tell you about the run.
- **Calls made after `End` still count**, so an agent left running in a goroutine can't spend past its run's limits.

### Streams

A stream is checked when it starts, like any call, and holds its estimate. As its tokens arrive, Otellix works out what it has cost so far. When that goes past what the stream holds, it holds more against the run. If the run can't cover it, the stream is **cut off**: `Recv` closes the stream and returns the event that went over with a `*RunLimitError`.

```go
stream, err := otellix.TraceStream(ctx, provider, params)
if err != nil {
    return err // a *RunLimitError if the run can't cover the stream's estimate
}
defer stream.Close()

for {
    evt, err := stream.Recv()
    fmt.Print(evt.Token) // the event that went over a limit still has its text
    if errors.Is(err, io.EOF) {
        break
    }
    var stopped *otellix.RunLimitError
    if errors.As(err, &stopped) {
        break // cut off part way; the text it sent has been charged
    }
    if err != nil {
        return err
    }
}
```

A run's limit always cuts a stream off, whatever the budget's `FallbackAction`. As with budgets, usage that a provider sends after a stream's last token is charged when the stream ends, without a check, since there's no text left to stop. See [Native Real-Time Streaming](streaming.md#real-time-mid-stream-cutoff).

---

## Wrapping up before the limit

An agent that's stopped part way through its task has no answer to give. To end with an answer instead, check `run.Remaining()` before each call, and ask the model to wrap up when little is left:

```go
for {
    if run.Remaining() < 0.05 {
        messages = append(messages, providers.Message{
            Role:    "user",
            Content: "You're almost out of budget. Give your best final answer now, without calling any more tools.",
        })
    }

    result, err := otellix.Trace(ctx, provider, providers.CallParams{
        Model:     "claude-sonnet-4-6",
        Messages:  messages,
        MaxTokens: 1024,
    })
    // ...
}
```

`Remaining` returns what's left of the run's cost limit, after what its calls have cost and the estimates held for its calls still running. For a sub-run, it's whichever is less: what's left of its own limit, or of the limit of a run it's part of. It returns `+Inf` when no limit applies, and can be less than 0 if calls cost more than their estimates.

Choose a threshold that covers one more call with the whole conversation. In the example above, $0.05 covers a call to Claude Sonnet 4.6 with about 10,000 tokens of conversation and a full 1,024-token answer.

---

## Sub-agents

An agent can hand part of its task to another agent, such as a planner that sends a researcher to look something up. Start the sub-agent's run with the planner's context, and it's a **sub-run** of the planner's:

```go
ctx, planner := otellix.StartRun(ctx, "planner", otellix.WithRunLimit(1.00))
defer planner.End()

// Later, in the planner's loop:
researchCtx, researcher := otellix.StartRun(ctx, "researcher", otellix.WithRunLimit(0.20))
findings, err := research(researchCtx, topic)
researcher.End()
```

A sub-run's calls count towards its own limits **and** the limits of every run it's part of. Here each researcher can spend $0.20 at most, and the planner and all its researchers spend $1.00 at most between them. A sub-agent can't escape the limits of the agent that started it.

- A run's `Spend`, `Calls` and span totals include its sub-runs' calls.
- When a sub-run's own limit stops it, the error names the sub-run, and only the sub-run's `Err` returns it. The planner can carry on, such as by trying another approach.
- When the planner's limit stops a call in the researcher, the error names the planner, and both runs' `Err` return it.
- A sub-run's `Remaining` is whichever is less: what's left of its own limit, or of the planner's.

Sub-runs that work at the same time, such as researchers running in parallel, share the planner's limit safely. Their calls hold their estimates against it, as the calls of one run do.

---

## Runs with budgets

Give the calls a `BudgetConfig` as usual, and make them with the run's context. Each call is then checked against the run's limits, the user's budget and the project's:

```go
// Created once, when your app starts.
budget := &otellix.BudgetConfig{
    PerUserLimit:    5.00,   // each user, per day
    PerProjectLimit: 200.00, // each customer, per day
    FallbackAction:  otellix.FallbackBlock,
}

// For each task, in a handler whose middleware set the user and project.
ctx, run := otellix.StartRun(r.Context(), "support-agent", otellix.WithRunLimit(0.50))
defer run.End()

result, err := otellix.Trace(ctx, provider, params, otellix.WithBudgetConfig(budget))

var stopped *otellix.RunLimitError
var overBudget *otellix.BudgetExceededError
switch {
case errors.As(err, &stopped):
    // This task has used its $0.50, or its calls.
case errors.As(err, &overBudget):
    // The user or the customer has used their budget for the day.
}
```

A call is checked in this order:

1. If it has a `BudgetConfig`, its user and project, and its model's price. See [How a call is checked](budget-guardrails.md#how-a-call-is-checked).
2. The limits of its run, and of every run that run is part of. A call they refuse goes no further.
3. Its budgets, which apply their `FallbackAction`. A call that a budget refuses doesn't count towards the run's calls.

A call that goes ahead is charged to its run, its user and its project.

---

## What the trace shows

A run's span is the parent of the spans of its calls, so a whole run is one trace:

```text
invoke_agent planner              the run
├── llm.call                      one of its calls
├── invoke_agent researcher       a sub-run
│   ├── llm.call
│   └── llm.call.stream
└── llm.call
```

In `gen_ai` mode, calls' spans are named as the conventions name them, such as `chat claude-sonnet-4-6`. See [Semantic Conventions](semantic-conventions.md#the-three-modes).

The run's span is an `internal` span named `invoke_agent` followed by the agent's name, as the OpenTelemetry GenAI semantic conventions name the run of an agent in your own process. It records:

| Attribute | When | Meaning |
| --- | --- | --- |
| `gen_ai.operation.name` | Always | `invoke_agent` |
| `gen_ai.agent.name` | When the agent has a name | The agent's name |
| `gen_ai.agent.invocation.root` | On runs that aren't sub-runs | `true`. The conventions leave it unset on sub-runs, rather than `false`. |
| `otellix.run.id` | Always | The run's ID |
| `otellix.run.limit.usd` | With `WithRunLimit` | The run's cost limit |
| `otellix.run.max_calls` | With `WithRunMaxCalls` | The run's call limit |
| `otellix.run.calls` | When it ends | How many calls the run made, sub-runs' included |
| `otellix.cost.usd` | When it ends | What the run's calls cost, sub-runs' included |
| `gen_ai.usage.input_tokens` | When it ends | The input tokens of the run's calls, cached tokens included |
| `gen_ai.usage.output_tokens` | When it ends | The output tokens of the run's calls |
| `error.type` | When a limit stopped one of its calls | `run_limit` |
| `llm.user_id`, `user.id`, `otellix.user.id`, `llm.project_id`, `otellix.project.id` | When the context it started with has a user or a project | As on its calls' spans |

A run's span has no original `llm.*` names, so it records these names in every [mode](semantic-conventions.md#the-three-modes). Only its user and project follow the mode, as they do on its calls' spans.

When a limit refuses a call, or cuts one off, the run's span gets an `exception` event with the error, at the moment it happened, and its status is `Error` when the run ends. A stream cut off part way also gets a `budget.aborted` event on its own span (`otellix.budget.aborted` in `gen_ai` mode). A refused call has no span, since it was never made.

> **Don't add up cost over every span.** A run's span holds the total of its calls, and a run's total includes its sub-runs'. To add up what calls cost from their spans, use only the calls' spans: those whose `gen_ai.operation.name` is `chat` or `generate_content`. The conventions give the same advice for token counts. Totals of `llm.cost_usd` don't change, since only calls' spans have it, and nor do Otellix's metrics, since a run records none of its own.

### In your terminal

With `otellix.SetupDev()` or `otellix.SetupDevConsole()`, each call's summary names its run, and each run prints a summary when it ends:

```text
[otellix] anthropic/claude-sonnet-4-6 | run: trip-planner
          tokens: 186 in + 150 out | cost: $0.002808 | latency: 0ms

[otellix] run trip-planner ended | calls: 7 of 10 | cost: $0.018018 of $0.0200
          stopped: run trip-1 of agent "trip-planner" has spent $0.0180 of its $0.0200 limit, which leaves too little for $0.0036 more
```

---

## Where runs work

- **`Trace` and `TraceStream`**: every call made with the run's context.
- **The [SDK middleware](sdk-middleware.md)**: pass the run's context to the SDK's call, such as `client.Messages.New(ctx, params)`. A refused call returns the `*RunLimitError` through the SDK, and isn't sent or retried. A stream that's cut off part way ends, and the SDK stream's `Err()` returns the error.
- **Agent frameworks**: a run covers the calls a framework makes through Otellix's providers or the SDK middleware, as long as the framework passes your context on to them.
- **The [LangChainGo handler](integrations.md#inside-an-agent-run)**: inside a run, each call gets a span of its own, a child of the run's span. But the run doesn't count its calls, or what they cost: LangChainGo's callbacks can't stop a call, so the run's limits couldn't apply to them.
- **[Laravel Go](laravel-go.md)**: start the run from `otellixlaravel.Context(r)`, so that its span records the signed-in user, and pass the run's context to `otellixlaravel.Trace` and `TraceStream`. Their calls count towards the run:

  ```go
  ctx, run := otellix.StartRun(otellixlaravel.Context(r), "support-agent", otellix.WithRunLimit(0.50))
  defer run.End()

  result, err := otellixlaravel.Trace(ctx, llm, params)
  ```

  The package turns only a budget's refusal into *429 Too Many Requests*. It returns a `*RunLimitError` as it is, so handle it before `web.Fail`, which would answer it with a 500. The package requires an older Otellix, so run `go get github.com/oluwajubelo1/otellix@latest` in your app to get runs.

A run's spend and calls are kept in memory, in its `*Run`, so a run covers the calls made in one process. If your agent's steps run as separate jobs, possibly on different servers, give each job a run of its own, and use [budgets](budget-guardrails.md) with the Redis store for limits that span them.

---

## Troubleshooting

**My run's `Spend` and `Calls` stay at 0.**
Its calls aren't made with its context. Pass the context that `StartRun` returns, or one made from it, to `Trace`, `TraceStream` and the SDK's calls. Look for code that makes a context of its own, such as `context.Background()` in a tool or a goroutine. Calls through the LangChainGo handler don't count: see [Where runs work](#where-runs-work).

**The run's first call is refused.**
The call's estimate is more than the run's limit. Without `MaxTokens`, Otellix assumes 500 output tokens, and a long prompt adds input tokens. Set `MaxTokens`, or raise the limit. The error's `Estimate` shows what the call needed.

**The run spent a little more than its limit.**
A call cost more than its estimate. It may have written more than 500 tokens without `MaxTokens`, or it may be a stream whose usage arrived after its last token. A stream that's cut off is charged for the text it sent, the token that went over included. Otellix knows what a call cost only once it has returned, and refuses the run's next call. Set `MaxTokens` to keep the difference small.

**The cost limit doesn't stop my agent.**
Check that its model has a price: a model with no price costs $0. Otellix logs `no pricing for ...` once for each such model. Add a price with `otellix.RegisterModel`, and set `WithRunMaxCalls` too. See [Unpriced Models](unpriced-models.md).

**My agent's call limit is used up by retries.**
With the SDK middleware, each attempt the SDK makes counts as a call. Raise the limit, or lower the SDK's retries with its `WithMaxRetries` option.

**A sub-agent's calls count towards the wrong run.**
A run started with another run's context is its sub-run. To start a run of its own, start it from a context without the other run, such as the request's context.

**A run's span shows an error, but my agent finished.**
A limit refused one of its calls, and your agent carried on, such as with a smaller call. The span's `exception` event shows when. The status says that a limit stopped a call, whatever happened after it.

**My agent framework retries the refused call.**
Retrying doesn't help, since the run's spend only grows. Look for the error with `errors.As(err, &stopped)` where the framework's errors reach you, or check `run.Err()` once the framework returns. With the SDK middleware, the SDK doesn't retry a refused call.

**The run's span has no totals.**
`End` wasn't called, or was called before the run's calls finished. Call it once the run's work is done, usually with `defer`.

**`Remaining` returns `+Inf`.**
Neither the run nor any run it's part of has a cost limit.

---

## API reference

| Name | Description |
| --- | --- |
| `otellix.StartRun(ctx, agent string, opts ...RunOption) (context.Context, *Run)` | Starts a run of the agent. If `ctx` carries a run, the new run is its sub-run. |
| `otellix.WithRunLimit(usd float64) RunOption` | Caps what the run's calls cost in all, in US dollars. |
| `otellix.WithRunMaxCalls(n int) RunOption` | Caps how many calls the run makes. |
| `otellix.WithRunID(id string) RunOption` | Sets the run's ID. Default: a random UUID. |
| `otellix.RunFromContext(ctx) *Run` | The run that `ctx` carries, or `nil`. |
| `(*Run).End()` | Ends the run's span, with its totals. |
| `(*Run).ID() string`, `(*Run).Agent() string` | The run's ID, and its agent's name. |
| `(*Run).Spend() float64` | What the run's calls have cost so far, in US dollars. |
| `(*Run).Calls() int` | How many calls the run has made. |
| `(*Run).Remaining() float64` | What the run can still spend, or `+Inf` with no limit. |
| `(*Run).Err() error` | The first `*RunLimitError` a call in the run got, or `nil`. |
| `otellix.RunLimitError` | The error of a call that a run's limit stopped. See [When a run reaches a limit](#when-a-run-reaches-a-limit). |

All of `*Run`'s methods are safe to call on `nil`, and from several goroutines.
