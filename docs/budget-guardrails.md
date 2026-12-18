# Budget Guardrails & Policies

Otellix provides an enforcement layer that goes beyond cost tracking. You set hard or soft limits on LLM spend per user, per project, or for calls with no user, and Otellix applies them **before** the provider is called. Runaway costs are stopped instead of just reported.

Related guides:

- [Budget Windows](budget-windows.md): rolling, daily and monthly periods, time zones and resets.
- [Cost Attribution](attribution.md): how each call gets its user and project, and how to cap calls with no user.
- [Budget Reservations & Cost Estimates](budget-reservations.md): how concurrent calls are kept within a limit, and how a call's cost is estimated.
- [Unpriced Models](unpriced-models.md): making sure models with no price still count.
- [Verified Identity & Budgets](verified-identity.md): why limits only apply to verified user and project IDs.
- [Agent Runs](agent-runs.md): limits on what one task of an agent costs, and how many calls it makes, to stop an agent stuck in a loop.

---

## Quick start

```go
budget := &otellix.BudgetConfig{
    PerUserLimit:    1.00,  // $1.00 per user, per window
    PerProjectLimit: 25.00, // $25.00 per project, per window
    FallbackAction:  otellix.FallbackBlock,
}

result, err := otellix.Trace(ctx, provider, params,
    otellix.WithUserID("user_456"),
    otellix.WithProjectID("acme"),
    otellix.WithBudgetConfig(budget),
)

var budgetErr *otellix.BudgetExceededError
if errors.As(err, &budgetErr) {
    // The provider was never called. Nothing was spent.
}
```

With no `Store` and no `Window`, this uses an in-memory store with a rolling 24-hour window. Create the `BudgetConfig` **once** and reuse it across calls: the default in-memory store is created inside it on first use, and every later call shares it. A shared config is safe to use from many goroutines at once.

> **Fixed in this release:** earlier versions could create several default stores when the first calls on a config ran concurrently, losing the spend recorded in all but one. Under load, most spend could go uncounted.

> **Don't create a `BudgetConfig` per request.** Each new config without a `Store` gets its own empty store, so spend never adds up and limits never trigger. Create it once at startup, or pass a shared `Store`.

---

## Key concepts

### 1. The budget config (`otellix.BudgetConfig`)

The central policy object. It sets the limits, what happens when one is hit, and where spend is stored.

| Field | Type | Default | What it does |
| --- | --- | --- | --- |
| `PerUserLimit` | `float64` (USD) | `0` = no limit | Maximum spend per user ID, per window. |
| `PerProjectLimit` | `float64` (USD) | `0` = no limit | Maximum spend per project ID, per window. |
| `UnattributedLimit` | `float64` (USD) | `0` = none | One shared maximum for **all** calls with no user ID, per window. If `PerUserLimit` is set and this isn't, calls with no user are refused. See [Calls with no user](#calls-with-no-user). |
| `FallbackAction` | `FallbackAction` | `FallbackBlock` | What happens when a limit is hit. See [Fallback actions](#fallback-actions). |
| `FallbackModel` | `string` | `""` | The cheaper model used by `FallbackDowngrade`. |
| `OnExceeded` | `func(ctx, BudgetExceeded)` | `nil` | Called each time a call goes over a limit, whatever the `FallbackAction`. See [Reacting to calls over a limit](#reacting-to-calls-over-a-limit). |
| `Store` | `BudgetStore` | in-memory | Where spend is kept. See [Budget stores](#2-budget-stores-otellixbudgetstore). |
| `UserStore` | `BudgetStore` | `Store` | Where per-user and unattributed spend is kept, when it needs a different window from projects, e.g. rolling 24 hours for users. See [Users in many time zones](budget-windows.md#users-in-many-time-zones). |
| `ProjectStore` | `BudgetStore` | `Store` | Where per-project spend is kept, e.g. with a calendar month window. |
| `Window` | `*BudgetWindow` | rolling 24h | The window for the **default** in-memory store. Ignored when `Store` is set. See [Budget Windows](budget-windows.md). |
| `ResetInterval` | `time.Duration` | `24h` | Older way to set a rolling window for the default store. Ignored when `Store` or `Window` is set. |
| `EstimatedOutputTokens` | `int64` | `500` | Output tokens the pre-call estimate assumes, capped at `params.MaxTokens`. See [Cost estimates](budget-reservations.md#how-the-estimate-is-worked-out). |
| `ReserveWorstCase` | `bool` | `false` | Assume every call produces its full `params.MaxTokens`, so concurrent calls can never overshoot. See [Choosing how strict to be](budget-reservations.md#choosing-how-strict-to-be). |
| `UnpricedModel` | `UnpricedModelAction` | `UnpricedAllow` | `UnpricedBlock` refuses calls to models with no price. See [Unpriced Models](unpriced-models.md). |
| `UnpricedModelPrice` | `*PricingEntry` | `nil` | Price used for models with no price of their own, so they still count. |
| `PerUserDailyLimit` | `float64` | | **Deprecated:** use `PerUserLimit`. |
| `PerProjectDailyLimit` | `float64` | | **Deprecated:** use `PerProjectLimit`. |

All limits are in US dollars, and apply to the store's [budget window](budget-windows.md), which isn't necessarily a day.

> **Renamed fields.** `PerUserDailyLimit` and `PerProjectDailyLimit` still work, but always applied to the configured window rather than to a day. Use `PerUserLimit` and `PerProjectLimit` instead. If both old and new are set, the new one wins. See [Migrating](budget-windows.md#migrating-from-peruserdailylimit--perprojectdailylimit).

### 2. Budget stores (`otellix.BudgetStore`)

The store keeps track of spend. It also owns the [budget window](budget-windows.md).

| Store | Use it for | Survives restarts? | Shared across instances? |
| --- | --- | --- | --- |
| `InMemoryBudgetStore` | Local development, tests, a single process with short windows | No | No |
| `RedisBudgetStore` | Production, multiple instances, any window longer than a few hours | Yes | Yes |

In memory:

```go
store := otellix.NewInMemoryBudgetStore(24 * time.Hour)                           // rolling 24h
store := otellix.NewInMemoryBudgetStoreWithWindow(otellix.CalendarDay(time.UTC)) // resets at midnight UTC
```

Redis:

```go
import (
    "github.com/redis/go-redis/v9"
    otellixredis "github.com/oluwajubelo1/otellix/stores/redis"
)

// Initialise a go-redis client (see docker-compose.dev.yml for local Redis).
rdb := redis.NewClient(&redis.Options{Addr: "localhost:6379"})

// Rolling 24h window, shared by every instance of your app.
store := otellixredis.NewRedisBudgetStore(rdb, "otellix:budget", 24*time.Hour)

// Or a calendar month that resets on the 1st, midnight UTC.
store = otellixredis.NewRedisBudgetStoreWithWindow(rdb, "otellix:budget", otellix.CalendarMonth(time.UTC))

config := &otellix.BudgetConfig{
    Store:        store,
    PerUserLimit: 5.00,
}
```

The prefix (`"otellix:budget"`) namespaces the keys. Use a different prefix for each environment or app that shares a Redis instance. Keys look like `otellix:budget:user:<id>`, `otellix:budget:project:<id>` and `otellix:budget:unattributed`.

`NewRedisBudgetStore` and `NewRedisBudgetStoreWithWindow` take a client for one Redis server. For any other go-redis client, such as a Redis Cluster, a Sentinel failover client, or one from `redis.NewUniversalClient`, use `NewUniversalRedisBudgetStore`:

```go
rdb := redis.NewClusterClient(&redis.ClusterOptions{
    Addrs: []string{"10.0.0.1:6379", "10.0.0.2:6379", "10.0.0.3:6379"},
})

store := otellixredis.NewUniversalRedisBudgetStore(rdb, "otellix:budget", otellix.CalendarMonth(time.UTC))
```

A Redis Cluster spreads keys over its nodes by hash slot, and it runs a script only on keys in one slot. Otellix checks and holds a call against its user's and its project's keys in one script. So with a `ClusterClient` or a `Ring`, the store puts the prefix in a hash tag: `"otellix:budget"` becomes `"{otellix:budget}"`, and keys look like `{otellix:budget}:user:<id>`. Redis hashes only the part in braces, so every budget key lands in one slot, on one node. That node carries all budget traffic, which is a few commands per LLM call. A prefix that already has a hash tag, such as `"{budgets}:otellix"`, is kept as it is.

Without the hash tag, every check of two keys would fail in a cluster, and fail open: calls would run without their limits.

Laravel Go applications don't need to build a store: they set `OTELLIX_BUDGET_STORE=redis` to keep budgets in the application's own Redis connection, cluster or not. See [Laravel Go](laravel-go.md#one-server-or-many).

You can also write your own store by implementing the `BudgetStore` interface: `GetSpend`, `AddSpend` and `GetResetTime`. Also implement `BudgetReserver` (`Reserve` and `Release`), or concurrent calls can overshoot your limits, and `BudgetLister` (`BudgetKeys`) to list the budgets it holds, as [`Spenders`](#seeing-whats-been-spent) does. See [Writing your own store](budget-reservations.md#writing-your-own-store).

### 3. Budget windows

The window decides which spend counts and when it resets: a rolling period such as the last 24 hours or 30 days, a calendar day, or a calendar month. It has its own guide: [Budget Windows](budget-windows.md).

---

## How a call is checked

For `otellix.Trace`:

1. Otellix works out the call's user and project from the options or context. See [Cost Attribution](attribution.md#precedence).
2. If a limit would depend on a user or project ID that wasn't verified, such as one from an unverified JWT or a header, it returns an `UnverifiedIdentityError`. See [Verified Identity & Budgets](verified-identity.md). If `PerUserLimit` is set and the call has no user, it returns an `UnattributedCallError`, unless `UnattributedLimit` is set. See [Calls with no user](#calls-with-no-user).
3. If the model has no price and `UnpricedModel` is `UnpricedBlock`, it returns an `UnpricedModelError`. See [Unpriced Models](unpriced-models.md).
4. It estimates the call's cost from the length of the prompt and the expected output (500 tokens by default, capped at `MaxTokens`). See [Cost estimates](budget-reservations.md#how-the-estimate-is-worked-out).
5. If the call is part of an [agent run](agent-runs.md), it checks the run's limits on cost and on calls. If the call doesn't fit, it returns a `*RunLimitError`, whatever the `FallbackAction`, and goes no further. See [Runs with budgets](agent-runs.md#runs-with-budgets).
6. It checks each of the budget's limits that applies:
   - the user's `PerUserLimit`, or `UnattributedLimit` if there's no user;
   - the project's `PerProjectLimit`, if there's a project.

   A limit is exceeded if *current spend + estimate > limit*. Current spend includes calls still in flight.
7. If every limit has room, it **reserves** the estimate against them in the same atomic step, so calls made at the same time can't all slip through. See [Budget Reservations](budget-reservations.md).
8. If any limit is exceeded, the `FallbackAction` runs, and Otellix calls [`OnExceeded`](#reacting-to-calls-over-a-limit) if it's set.
9. If the call goes ahead, its **actual** cost is recorded against the user (or the unattributed budget), the project and its run, if it's part of one, and the reservation is released.

For `otellix.TraceStream`, see [Streaming](#real-time-streaming-cutoff) below.

---

## Fallback actions

| Action | Behaviour | Use case |
| --- | --- | --- |
| `FallbackBlock` | Return `BudgetExceededError` immediately. The LLM is never called. | Hard cost caps, e.g. free tiers and untrusted users. |
| `FallbackNotify` | Allow the call. If it leaves no budget, its span gets a `budget.warning` event. | Internal tools where you want to audit, not interrupt. |
| `FallbackDowngrade` | Swap to `FallbackModel` and proceed. | Keeping the service available while managing costs. |

Downgrade example:

```go
budget := &otellix.BudgetConfig{
    PerUserLimit:   5.00,
    FallbackAction: otellix.FallbackDowngrade,
    FallbackModel:  "gpt-4o-mini", // used once a user passes $5
}
```

If `FallbackModel` is empty, Otellix uses the call's `otellix.WithFallbackModel(...)` option. If neither is set, the call proceeds with the original model.

Whatever the action, `OnExceeded` can tell your code about each call over a limit. The next section explains how.

---

## Reacting to calls over a limit

With `FallbackBlock`, the code that made a call over a limit gets an error, so it knows. `FallbackNotify` and `FallbackDowngrade` let the call run, so nothing tells your code. Set `OnExceeded` to hear about every call over a limit, whatever the action. Use it to alert your team, log the overrun, or warn the user that their allowance has run out:

```go
budget := &otellix.BudgetConfig{
    PerUserLimit:   5.00,
    FallbackAction: otellix.FallbackNotify,
    OnExceeded: func(ctx context.Context, e otellix.BudgetExceeded) {
        slog.WarnContext(ctx, "An LLM call went over a budget.",
            "user", e.UserID,
            "spent", e.CurrentSpend,
            "limit", e.Limit,
            "action", e.Action.String(), // block, notify or downgrade
        )
    },
}
```

### When it's called

Otellix calls `OnExceeded`:

- **before a call starts**, if its estimated cost doesn't fit in what's left of a limit. That's whether `FallbackBlock` refuses the call, `FallbackNotify` lets it run, or `FallbackDowngrade` switches it to the fallback model.
- **part way through a stream**, if the stream's tokens run past what the budget can still cover. With `FallbackBlock`, `Recv` then returns a `BudgetExceededError`. With the other actions, the stream carries on to the end. See [Real-time streaming cutoff](#real-time-streaming-cutoff).

Calls through the [SDK middleware](sdk-middleware.md) go through `Trace` and `TraceStream`, so they call it too.

It's called at most once per call, so a stream that was over a limit before it started isn't reported again part way. It isn't called:

- for calls within their limits;
- for calls refused for another reason, such as an `UnattributedCallError` or an `UnverifiedIdentityError`;
- for a call whose estimate fits, but that then costs more than the estimate. That call has already run by the time Otellix knows its cost. So has a stream whose usage, sent after the last of its text, takes it over a limit. The next call over the limit calls `OnExceeded`.

### Keep it quick

Otellix calls `OnExceeded` after it has decided what to do about the call, and before `Trace`, `TraceStream` or `Recv` returns. So the call waits for it: a refused call's user waits for their error. Hand slow work, such as sending an email or posting to Slack, to a queue or a goroutine:

```go
OnExceeded: func(ctx context.Context, e otellix.BudgetExceeded) {
    // The request's context is canceled when the request ends, which may be
    // before the alert is sent. WithoutCancel keeps its values without that.
    go alertTeam(context.WithoutCancel(ctx), e)
},
```

Here `alertTeam` stands for a function of your own.

`OnExceeded` gets the call's context, so it can read what your code put there, such as a request ID. Calls made with that context don't call `OnExceeded` again. So it can make an LLM call charged to the same budget, such as one asking for a friendlier message, without setting off an endless chain. That call is still checked against the budget like any other.

### What it's told

| `BudgetExceeded` field | Meaning |
| --- | --- |
| `UserID` | The call's user ID (`""` for unattributed calls) |
| `ProjectID` | The call's project ID |
| `CurrentSpend` | USD spent in the window, for the budget that's over. It can be less than `Limit`: a call is over when its estimated cost doesn't fit in what's left. |
| `Limit` | That budget's limit |
| `ResetAt` | When that budget next frees up, as in [`BudgetExceededError`](#error-handling) |
| `Action` | What Otellix did about the call: `FallbackBlock` refused it or cut its stream off, `FallbackNotify` let it run as it was, and `FallbackDowngrade` switched it to the fallback model |

Like `BudgetExceededError`, it describes [whichever limit has the least remaining](#which-limit-does-the-error-report).

`Action` can differ from the budget's `FallbackAction`. A downgrade with no fallback model runs the call as it is, and a stream that goes over part way can't change its model, so both report `FallbackNotify`. An action prints as `block`, `notify` or `downgrade`.

Laravel Go applications get each call over a limit as a Laravel event. See [Listening for calls over a limit](laravel-go.md#listening-for-calls-over-a-limit).

---

## Seeing what's been spent

To see what's been spent, such as on an admin page or in a report, ask the enforcer. `UserSpend` and `ProjectSpend` look up one budget, and `Spenders` lists every budget with spend in its window, the highest spend first:

```go
enforcer := otellix.NewBudgetEnforcer(budget)

// One user's budget.
user := enforcer.UserSpend(ctx, "user_456")
fmt.Printf("$%.2f of $%.2f spent, resets at %v\n", user.Spend, user.Limit, user.ResetAt)

// Every budget with spend in the window.
budgets, err := enforcer.Spenders(ctx)
if err != nil {
    return err
}
for _, b := range budgets {
    fmt.Printf("user %q, project %q: $%.2f of $%.2f\n", b.UserID, b.ProjectID, b.Spend, b.Limit)
}
```

Build the enforcer from the `BudgetConfig` that your calls use, so it reads the same store and limits. Looking budgets up doesn't add to their spend.

Each budget is a `BudgetSpend`:

| `BudgetSpend` field | Meaning |
| --- | --- |
| `UserID` | The user whose budget it is, or `""` for a project's budget |
| `ProjectID` | The project whose budget it is, or `""` for a user's budget. Both are `""` for the budget that [calls with no user](#calls-with-no-user) share. |
| `Spend` | USD spent in the window, including the holds of calls still running |
| `Limit` | The budget's limit, or `0` if none applies |
| `ResetAt` | When the budget's spend next drops: in the window's time zone for calendar windows, UTC for rolling ones, as in [`BudgetExceededError`](#error-handling) |

Otellix keeps track of each user's and each project's spend even when no limit applies to them, so you can see what they spend before you choose a limit. It keeps the spend of calls with no user only while `UnattributedLimit` is set.

`UserSpend(ctx, "")` returns the budget of calls with no user. A user or project that hasn't spent anything gets a `BudgetSpend` with `Spend` 0 and its whole limit left.

### Stores that can list their budgets

`UserSpend` and `ProjectSpend` work with any store. `Spenders` also needs to find every budget, so it needs a store that implements `otellix.BudgetLister`, as `InMemoryBudgetStore` and the Redis store do:

```go
type BudgetLister interface {
    BudgetKeys(ctx context.Context) ([]string, error)
}
```

`BudgetKeys` returns the keys that the store keeps spend under, such as `user:42`, `project:7` and `unattributed`. It may return keys whose spend has since left the window: `Spenders` leaves out budgets with nothing spent. With a store that doesn't implement it, `Spenders` returns an error that says so. With a separate `UserStore` and `ProjectStore`, both need it.

The Redis store finds its keys with `SCAN`, on every node of a Redis Cluster. Unlike `KEYS`, `SCAN` doesn't hold Redis up while it looks. `Spenders` then reads each budget's spend and reset time, which takes two round trips per budget. That's fine for an admin page or a report, but too slow to do on every request.

`InMemoryBudgetStore` knows only what its own process has spent, so a separate program, such as a nightly report, sees nothing.

Laravel Go applications get a command that lists budgets: see [Seeing what's been spent](laravel-go.md#seeing-whats-been-spent).

---

## Calls with no user

A call with no user ID can't be held to `PerUserLimit`. That includes background jobs, anonymous routes, and requests where the middleware found no identity, such as one without a token. Set `UnattributedLimit` to give all of them one **shared** limit:

```go
budget := &otellix.BudgetConfig{
    PerUserLimit:      2.00,  // each signed-in user
    UnattributedLimit: 20.00, // all calls with no user, combined
    FallbackAction:    otellix.FallbackBlock,
}
```

If `PerUserLimit` is set and `UnattributedLimit` is left at `0`, calls with no user are **refused** with `otellix.UnattributedCallError`, and the provider isn't called. Without that, a request that left out its token would escape every per-user limit. To let such calls run, either give them a user ID, e.g. `otellix.WithUserID("system:nightly-report")` for a background job, or set `UnattributedLimit`.

> **Changed in v1.8.0:** calls with no user used to skip user-level limits when `UnattributedLimit` was `0`.

[Cost Attribution](attribution.md#calls-with-no-user) explains how to find these calls and fix them at the source.

---

## Which limit does the error report?

A call can be subject to two limits at once: a user's (or the unattributed one) and a project's. `BudgetExceededError` and `BudgetStatus` describe whichever has the **least remaining**, because that's the one that blocks.

For example, a user has spent $1.90 of their $5.00 limit, in a project that has spent $1.90 of its $2.00 limit. The error reports the project: `CurrentSpend` 1.90, `Limit` 2.00, and `ResetAt` for the project's budget.

> **Fixed in this release:** earlier versions always reported the user's budget when there was a user. A user under their own limit, blocked by their project's, got an error showing the wrong limit.

---

## Implementation patterns

### User-level guardrails

Otellix uses the call's user ID to attribute costs. Once a user hits their limit, further calls from them are blocked, downgraded or flagged, depending on `FallbackAction`.

```go
result, err := otellix.Trace(ctx, p, params,
    otellix.WithUserID("user_456"),
    otellix.WithBudgetConfig(myConfig),
)
```

In a web app, let [middleware](middleware.md) set the user for you, from verified identity if you enforce budgets.

### Real-time streaming cutoff

When using `TraceStream`, Otellix checks the budget and reserves the estimated cost before the stream starts. It then tracks the cumulative cost of the tokens received. If the budget is hit **mid-stream** with `FallbackBlock`, Otellix stops the stream and returns a `BudgetExceededError` from `Recv()`. With the other actions, the stream carries on, since it can't change model part way. Streams take their user and project from the context like `Trace` does. See [Streaming](streaming.md).

## Dynamic prompt optimization

With **prompt decorators**, you can change the request based on the remaining budget. The `BudgetStatus` passed in describes the tightest applicable budget (see [above](#which-limit-does-the-error-report)).

```go
decorator := func(ctx context.Context, status otellix.BudgetStatus, params *providers.CallParams) {
    if status.Remaining < 0.05 {
        params.SystemPrompt += "\n[BUDGET WARNING: Please be highly concise.]"
        params.MaxTokens = 50
    }
}

otellix.Trace(ctx, p, params,
    otellix.WithBudgetConfig(myConfig),
    otellix.WithPromptDecorator(decorator),
)
```

| `BudgetStatus` field | Meaning |
| --- | --- |
| `Usage` | USD spent so far in the current window |
| `Remaining` | USD left before the limit |
| `IsExceeded` | `true` once usage has reached the limit |
| `Mode` | The configured `FallbackAction` |

## Error handling

When a budget is hit with `FallbackBlock`, Otellix returns a typed `BudgetExceededError`. Use it to show the user a helpful message:

```go
var budgetErr *otellix.BudgetExceededError
if errors.As(err, &budgetErr) {
    fmt.Printf("Limit reached. Spend: $%.2f, Limit: $%.2f, Resets at: %v",
        budgetErr.CurrentSpend, budgetErr.Limit, budgetErr.ResetAt)
}
```

| `BudgetExceededError` field | Meaning |
| --- | --- |
| `UserID` | The call's user ID (`""` for unattributed calls) |
| `ProjectID` | The call's project ID |
| `CurrentSpend` | USD spent in the window, for the budget that blocked |
| `Limit` | That budget's limit |
| `ResetAt` | When that budget next frees up: in the window's time zone for calendar windows, UTC for rolling ones. Convert it to the user's time zone to show it. See [Showing reset times to users](budget-windows.md#showing-reset-times-to-users). |
