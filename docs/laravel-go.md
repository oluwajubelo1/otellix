# Laravel Go

[Laravel Go](https://github.com/laravel/go-framework) is Laravel's framework for Go. Otellix's Laravel Go package installs Otellix in a Laravel Go application with one line. After that, each LLM call you make through it is:

- **charged to the signed-in user**, and to their project if you say how to find it;
- **kept within a budget** that you set in `.env`;
- **traced inside the request**, job or command that made it, in the same trace as its database queries.

This guide covers installing the package, making calls, budgets, tracing, and testing.

Related guides:

- [Budget Guardrails](budget-guardrails.md): what limits and fallback actions do.
- [Budget Windows](budget-windows.md): rolling, daily and monthly budgets.
- [Verified Identity & Budgets](verified-identity.md): why budgets only limit IDs your code vouches for.
- [Tracer Providers](tracer-providers.md): how Otellix's spans join your application's traces.

---

## Requirements

- Laravel Go v0.1.2 or later, which needs Go 1.27.
- Otellix v1.9.0 or later. The package requires it, so `go get` brings it in.

The package is its own Go module, so applications that don't use Laravel Go don't need Go 1.27 for Otellix.

## Installation

Add the module to your application:

```shell
go get github.com/oluwajubelo1/otellix/integrations/laravelgo
```

Then list the package in `bootstrap/app.go`, beside your other options:

```go
import (
	laravel "go.laravel.com"

	otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"
)

func Options() laravel.Options {
	return laravel.Options{
		// ...your routes, middleware and other options...

		Packages: []laravel.Package{
			otellixlaravel.New(),
		},
	}
}
```

The package's Go name is `laravelgo`. This guide imports it as `otellixlaravel`, so it reads clearly next to Laravel's own packages.

With no settings, the package charges calls to the signed-in user and traces them, but doesn't limit them. [Budgets](#budgets) explains how to add limits.

## Making LLM calls

Call `otellixlaravel.Trace` where you'd call `otellix.Trace`, and pass it the request:

```go
package handlers

import (
	"go.laravel.com/web"

	"github.com/oluwajubelo1/otellix"
	otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"
	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/openai"
)

// llm reads OPENAI_API_KEY from the environment.
var llm = openai.New()

func Summarise(r *web.Request) *web.Response {
	result, err := otellixlaravel.Trace(r, llm, providers.CallParams{
		Model:    "gpt-4o-mini",
		Messages: []providers.Message{{Role: "user", Content: "Summarise this ticket: ..."}},
	}, otellix.WithFeatureID("ticket-summaries"))
	if err != nil {
		return web.Fail(err)
	}

	// result.RawResponse holds the provider SDK's full response, including the text.
	return web.JSON(map[string]any{"output_tokens": result.OutputTokens})
}
```

It takes the same options as `otellix.Trace`, such as `otellix.WithFeatureID`. They apply after the package's own options, so a call can override them.

For a streamed call, use `otellixlaravel.TraceStream` and read the stream until `io.EOF`:

```go
stream, err := otellixlaravel.TraceStream(r, llm, params)
if err != nil {
	return web.Fail(err)
}
defer stream.Close()

for {
	event, err := stream.Recv()
	if errors.Is(err, io.EOF) {
		break
	}
	if err != nil {
		return web.Fail(err)
	}
	// Send event.Token to the browser...
}
```

The functions take any context from your application, not only a request. In a queued job, command or event listener, pass the `ctx` it receives.

> If the application didn't list the package in `Packages`, these functions panic, because that's a mistake in the application's setup, not in any one request.

## Who a call is charged to

### The signed-in user

The package charges each call to the user that Laravel's `auth.ID` returns for the context: the user signed in through `auth.Session`, or the user that an `auth.Via` guard authenticated.

It reads the user when the call is made. That matters because of the order middleware runs in. Laravel runs your application's `Middleware` option after every package's, and that option is where `bootstrap/app.go` appends `auth.Session[models.User]{}`. A package middleware would run before the session guard and see no user. By the time your handler makes a call, the guard has run.

The signed-in user is **verified**, so budgets apply limits to it. See [Verified Identity & Budgets](verified-identity.md).

### Guests, jobs and commands

A guest has no signed-in user, and neither do queued jobs, commands and scheduled tasks. Their calls are **unattributed**. To charge a job's call to a user, pass their ID with `otellix.WithUserID`:

```go
func (j SummariseTicket) Handle(ctx context.Context) error {
	_, err := otellixlaravel.Trace(ctx, llm, params,
		otellix.WithUserID(strconv.FormatInt(j.UserID, 10)),
	)
	return err
}
```

If the job has already loaded the user, attaching them with Laravel's `auth.WithUser(ctx, user)` works too, because the package reads `auth.ID`.

[Calls with no user](#calls-with-no-user) explains how budgets treat unattributed calls.

### Projects

Laravel Go has no built-in idea of a project, team or tenant, so tell the package how to find one with `Config.Project`. It receives the call's context and returns the project's ID, or `""` for none:

```go
otellixlaravel.New(func(cfg *otellixlaravel.Config) {
	cfg.Project = func(ctx context.Context) string {
		if auth.ID(ctx) == "" {
			return "" // a guest, job or command: there's no user to read a team from
		}
		return strconv.FormatInt(auth.User[models.User](ctx).TeamID, 10)
	}
}),
```

`Project` runs for every call, including calls from jobs and commands. Check `auth.ID` before `auth.User`: `auth.User` panics in a context with no auth guard, such as a job's, while `auth.ID` returns `""`.

Budgets limit the IDs that `Project` returns, so derive them from state you trust, like the signed-in user's record. **Never take them from request input** such as a header or query parameter: a caller could then name another team's project and spend its budget.

### Which ID wins

From highest to lowest priority:

1. `otellix.WithUserID` or `otellix.WithProjectID` passed to the call.
2. An ID your code attached to the context with `otellix.ContextWithUser` or `otellix.ContextWithProject`.
3. The signed-in user, and the project `Config.Project` returns.

So code that charges a call to someone else, such as an admin acting for a customer, keeps working.

## Budgets

Set limits in `.env`. Every amount is in US dollars:

```ini
# Each signed-in user may spend $2 a day...
OTELLIX_USER_LIMIT=2
# ...each project $50...
OTELLIX_PROJECT_LIMIT=50
# ...and all calls with no user $5 between them.
OTELLIX_UNATTRIBUTED_LIMIT=5

# A calendar day in Lagos time.
OTELLIX_BUDGET_WINDOW=day
OTELLIX_BUDGET_TIMEZONE=Africa/Lagos
```

| Variable | What it sets | Default |
| --- | --- | --- |
| `OTELLIX_USER_LIMIT` | The most each signed-in user may spend per window | No limit |
| `OTELLIX_PROJECT_LIMIT` | The most each project may spend per window. Needs [`Config.Project`](#projects) | No limit |
| `OTELLIX_UNATTRIBUTED_LIMIT` | The most that calls with no user may spend together per window | No limit |
| `OTELLIX_BUDGET_WINDOW` | `day` or `month` for a calendar day or month, or a duration such as `24h` or `720h` for a rolling window | A rolling `24h` |
| `OTELLIX_BUDGET_TIMEZONE` | The time zone of calendar windows, such as `Africa/Lagos` | `UTC` |
| `OTELLIX_BUDGET_ACTION` | What happens to a call over a limit: `block`, `notify` or `downgrade` | `block` |
| `OTELLIX_FALLBACK_MODEL` | The cheaper model that `downgrade` switches to | None |
| `OTELLIX_BUDGET_STORE` | Where spend is kept: `memory`, in each server's memory, or `redis`, in Redis, shared by every server. See [One server or many](#one-server-or-many) | `memory` |
| `OTELLIX_REDIS_CONNECTION` | The [Redis connection](#choosing-the-connection) that keeps spend while the store is `redis` | `default` |
| `OTELLIX_REDIS_PREFIX` | The start of every Redis key that keeps spend. See [Keys](#keys) | Your `APP_NAME` and `_otellix_budget`, such as `laravel_otellix_budget` |

A limit of `0` means no limit. Durations use Go's format, so 30 days is `720h`, not `30d`. [Budget Windows](budget-windows.md) explains how to choose between rolling and calendar windows.

### What happens over a limit

With `block`, the default, a call that would go over a limit isn't sent to the provider. `Trace` returns a `*otellix.BudgetExceededError` instead. It holds the user and project, what they've spent, the limit, and when the window resets. Answer with something your users understand, such as a 429 with a `Retry-After` header:

```go
result, err := otellixlaravel.Trace(r, llm, params)

var exceeded *otellix.BudgetExceededError
if errors.As(err, &exceeded) {
	return web.JSON(map[string]any{
		"message":   "You've used today's AI allowance.",
		"resets_at": exceeded.ResetAt,
	}).
		WithStatus(http.StatusTooManyRequests).
		WithHeader("Retry-After", strconv.Itoa(int(time.Until(exceeded.ResetAt).Seconds())))
}
if err != nil {
	return web.Fail(err)
}
```

With `notify`, the call runs anyway, and the overrun is recorded on its span as a `budget.exceeded` event. Use it to watch spend before you start blocking.

With `downgrade`, a call over the limit switches to `OTELLIX_FALLBACK_MODEL`, such as `gpt-4o-mini`, and runs.

### Calls with no user

While `OTELLIX_USER_LIMIT` is set and `OTELLIX_UNATTRIBUTED_LIMIT` isn't, **calls with no user are refused** with `*otellix.UnattributedCallError`. Otherwise a guest, or a job you forgot to attribute, could spend without any limit.

So when you set a user limit, also decide what jobs and guests may spend:

- set `OTELLIX_UNATTRIBUTED_LIMIT` to cap all of them together; or
- charge each job's calls to a user with `otellix.WithUserID`, as shown in [Guests, jobs and commands](#guests-jobs-and-commands).

### Settings that don't parse

If a setting is invalid, your application refuses to start, and the error names the setting, as Laravel does for its own settings:

```
config: OTELLIX_USER_LIMIT is set to "two", which isn't an amount of US dollars of zero or more, such as 5 or 0.50
```

The application also refuses to start with `OTELLIX_BUDGET_ACTION=downgrade` but no `OTELLIX_FALLBACK_MODEL`, with `OTELLIX_PROJECT_LIMIT` but no `Config.Project`, or with `OTELLIX_BUDGET_STORE=redis` and an `OTELLIX_REDIS_CONNECTION` that your application doesn't have. Each would leave a limit that doesn't do what it says. The error for a missing connection lists the connections you have:

```
otellix: the budget store is redis, but the application has no Redis connection named "budgets": set OTELLIX_REDIS_CONNECTION to one in config.Redis.Connections, which has cache, default
```

### One server or many

By default, the package keeps spend in your application's memory. That suits one server, but each server counts on its own, so with three servers a user could spend three times their limit. Spend is also lost whenever the application restarts, so a monthly budget kept in memory starts again with every deploy.

With several servers, or a window longer than a few hours, keep spend in Redis:

```ini
OTELLIX_BUDGET_STORE=redis
```

That's all it takes. The package keeps spend in your application's `default` [Redis connection](https://github.com/laravel/go-framework/blob/0.x/docs/redis.md#configuration), the one that `REDIS_URL` and `REDIS_DB` set, so there's nothing else to install or connect. Every server checks and records spend in the same place, so each limit holds across all of them, and spend survives restarts and deploys. Keeping budgets in Redis needs v0.2.0 of the package or later.

A call is checked against its limits and held in one step inside Redis, so two servers can't both let a call through when only one fits. [Budget Reservations](budget-reservations.md) explains how.

#### Choosing the connection

To keep budgets on another connection, such as a Redis server or database of their own, add the connection in your options' `Configure` function in `bootstrap/app.go`, as Laravel's Redis guide shows. Then name it in `.env`:

```go
func configure(cfg *config.Config, env *config.Env) {
	cfg.Redis.Connections["budgets"] = config.RedisConnection{
		URL: env.String("REDIS_BUDGETS_URL", "redis://127.0.0.1:6379"),
		DB:  3,
	}
}
```

```ini
OTELLIX_BUDGET_STORE=redis
OTELLIX_REDIS_CONNECTION=budgets
```

If your application has no connection with that name, it refuses to start, and the error lists the connections it has.

Don't keep budgets on the `cache` connection. If your cache uses Redis, clearing it, such as with `laravel cache:clear`, deletes every key in the cache's Redis database, and with them everything your users have spent.

#### Keys

Spend is kept in keys such as `laravel_otellix_budget:user:42`, `laravel_otellix_budget:project:7` and `laravel_otellix_budget:unattributed`. Keys such as `laravel_otellix_budget:_window:user` record the window that servers count over, so Otellix can warn when two servers disagree. Each key expires on its own once what's in it is too old to count, so keys don't pile up.

The prefix comes from `APP_NAME`, as Laravel's cache prefix does: an application named `Help Desk` uses `help_desk_otellix_budget`. So two applications that share a Redis server keep separate budgets. Changing `APP_NAME` changes the prefix too, so spend starts again from nothing under the new name.

Set `OTELLIX_REDIS_PREFIX` to choose the prefix yourself. Give two applications the same prefix and they share one budget:

```ini
OTELLIX_REDIS_PREFIX=acme_otellix_budget
```

Every server that shares a prefix must use the same `OTELLIX_BUDGET_WINDOW` and `OTELLIX_BUDGET_TIMEZONE`. See [Every instance needs the same window](budget-windows.md#every-instance-needs-the-same-window).

#### Redis Cluster

A [cluster connection](https://github.com/laravel/go-framework/blob/0.x/docs/redis.md#clusters), one that sets `Cluster` rather than `URL`, works too.

A Redis Cluster spreads keys over its nodes by hash slot, and it runs a script only on keys in one slot. Each call is checked against its user's and its project's keys in one script, so the package puts the prefix in a hash tag: `{laravel_otellix_budget}:user:42`. Redis hashes only the part in braces, so every budget key lands in one slot, on one node. If your `OTELLIX_REDIS_PREFIX` already has a hash tag, such as `{budgets}:helpdesk`, the package keeps it as it is.

#### Pass the request's context

The package finds the Redis connection through the context you pass, as Laravel's `redis.Default(r)` does. So pass the request, or the context of a job or command, as everywhere else in this guide.

`context.Background()`, such as in a goroutine you started, doesn't carry your application, so the package can't find Redis for that call. It's treated as if Redis were down, which the next section describes.

#### If Redis can't be reached

If Redis is down, or the package can't find it, calls run without their limits rather than fail, so a Redis outage doesn't take your AI features down with it.

Otellix reports each failure through OpenTelemetry's error handler, which writes it to standard error unless you set your own with `otel.SetErrorHandler`. Watch for these errors: while they continue, no limit is enforced. [Redis details](budget-reservations.md#redis-details) covers what's held and what happens to it.

#### A store of your own

To keep spend somewhere else, such as in your database, write a store and set `Config.Store`, which takes the place of `OTELLIX_BUDGET_STORE`. See [Writing your own store](budget-reservations.md#writing-your-own-store). A store has its own window, so give it `cfg.Window` to keep `OTELLIX_BUDGET_WINDOW` in charge.

## Changing settings in code

The functions you pass to `otellixlaravel.New` run after the package reads `.env`, so they can change any setting. For example, to cache identical requests for every call:

```go
otellixlaravel.New(func(cfg *otellixlaravel.Config) {
	cfg.Options = append(cfg.Options, otellix.WithRequestCache(&otellix.CacheConfig{}))
}),
```

`Config.Options` apply to every call made through the package, before each call's own options. See [Request Deduplication](request-deduplication.md).

## Tracing

Laravel Go traces requests, jobs and commands with OpenTelemetry once you set an exporter's endpoint, as its tracing guide explains:

```ini
OTEL_EXPORTER_OTLP_ENDPOINT=http://localhost:4318
```

Otellix starts each LLM span from the provider of the span in the context. So when you pass the request, the call's `llm.call` span becomes a child of Laravel's request span, beside its database queries:

```
GET /tickets/{ticket}/summary        420ms
├── select * from "tickets" ...        3ms
└── llm.call                         395ms   llm.user_id=42  llm.cost_usd=0.0021
```

Each `llm.call` records the user (`llm.user_id`) and whether it was verified (`llm.user_verified`), the project, model, tokens and cost. See [Tracer Providers](tracer-providers.md) for how this works.

### Metrics

Laravel Go doesn't set up OpenTelemetry metrics, and Otellix records its metrics, such as `otellix.llm.cost.usd`, with OpenTelemetry's global meter provider. Until something sets one, they go nowhere. To serve them to Prometheus, set Otellix's Prometheus exporter as the global meter provider in `main.go`, and add a route for it:

```go
exporter, err := exporters.NewPrometheusExporter()
if err != nil {
	log.Fatal(err)
}
otel.SetMeterProvider(exporter.MeterProvider())
```

```go
route.Handle("/metrics", exporter.Handler())
```

Keep `/metrics` away from the public internet, such as by serving it only to your monitoring network.

## Otellix's SDK middleware

If you call OpenAI or Anthropic through their own Go SDKs, with Otellix's [SDK Middleware](sdk-middleware.md), use the package in two places:

1. Give the middleware the package's options, so its calls share the application's budget.
2. Call the SDK with `otellixlaravel.Context(r)`, which attaches the signed-in user and project.

```go
client := openai.NewClient(
	option.WithMiddleware(otellixopenai.Middleware(otellixlaravel.From(r).Options()...)),
)

completion, err := client.Chat.Completions.New(otellixlaravel.Context(r), params)
```

`From` returns the package's service for the application in the context, and `Options` returns its options: the budget, then `Config.Options`. Build the client once per application rather than per request if you can, such as in one of your application's [services](https://github.com/laravel/go-framework/blob/0.x/docs/services.md).

## Testing

In tests, the package works as it does in production. Each application that `laraveltest` builds has its own budget, with nothing spent, so tests can't affect one another. Set limits with `laraveltest.Env`, and use `providers.MockProvider` instead of a real provider:

```go
func TestSummariesStopAtTheUsersLimit(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": "0.01"}))

	// ...sign in a user, call the route until it answers 429...
}
```

If your `.env` sets `OTELLIX_BUDGET_STORE=redis`, your tests read it too, unless you have a `.env.testing`. Then tests share spend through Redis, with each other and with earlier runs, and a test can find a user over their limit before it starts. Keep tests on the memory store in `.env.testing`:

```ini
OTELLIX_BUDGET_STORE=memory
```

To test with Redis on purpose, give each test a prefix of its own, such as with `laraveltest.Env(map[string]string{"OTELLIX_BUDGET_STORE": "redis", "OTELLIX_REDIS_PREFIX": "test_" + rand.Text()})`, and delete its keys when the test ends.

## Troubleshooting

**The application panics with "no services of type \*laravelgo.Otellix".**
The application calls the package but didn't list it. Add `otellixlaravel.New()` to `Packages` in `bootstrap/app.go`.

**Calls aren't charged to the signed-in user.**
Check that you passed the request, or a context made from it, and not `context.Background()`. Check that the route runs your auth middleware, such as `auth.Session` or an `auth.Via` guard. And check that your code didn't attach another user with `otellix.ContextWithUser`, which wins.

**Jobs or guests get `*otellix.UnattributedCallError`.**
`OTELLIX_USER_LIMIT` is set without `OTELLIX_UNATTRIBUTED_LIMIT`. See [Calls with no user](#calls-with-no-user).

**Users spend more than their limit.**
With several servers and the default memory store, each server counts separately. Set `OTELLIX_BUDGET_STORE=redis`: see [One server or many](#one-server-or-many). If you already keep budgets in Redis, check for Redis errors from the error handler, since calls run without limits while Redis can't be reached. Also check that every server has the same `APP_NAME`, or the same `OTELLIX_REDIS_PREFIX`. A single expensive call can also go over: the limit stops the next call, not the one in progress.

**The error handler reports that "the Redis budget store needs the context of a Laravel request, job or command".**
A call was made with a context that doesn't carry your application, such as `context.Background()` in a goroutine, so the package couldn't find Redis and the call ran without its limits. Pass the request, or the job's or command's context. See [Pass the request's context](#pass-the-requests-context).

**Spend drops to zero when the cache is cleared.**
Budgets are kept on the `cache` Redis connection, and clearing the cache empties its database. Keep them on another connection: see [Choosing the connection](#choosing-the-connection).

**The application won't start, and the error names an `OTELLIX_` setting.**
Fix the value it names. See [Settings that don't parse](#settings-that-dont-parse).

**`llm.call` spans are missing from your traces.**
Check that `OTEL_EXPORTER_OTLP_ENDPOINT` is set, that you passed the request rather than `context.Background()`, and that you use Otellix v1.8.0 or later. Earlier versions started spans from OpenTelemetry's global provider, which Laravel Go doesn't set, so they were dropped.

**Metrics are missing.**
Laravel Go doesn't set up metrics. See [Metrics](#metrics).
