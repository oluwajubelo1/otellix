# Laravel Go

[Laravel Go](https://github.com/laravel/go-framework) is Laravel's framework for Go. Otellix's Laravel Go package installs Otellix in a Laravel Go application with one line. After that, each LLM call you make through it is:

- **charged to the signed-in user**, and to their project if you say how to find it;
- **kept within a budget** that you set in `.env`, answering *429 Too Many Requests* once it runs out;
- **traced inside the request**, job or command that made it, in the same trace as its database queries.

This guide covers installing the package, making calls, budgets, tracing, and testing.

To see the package working before you install it, run the [demo app](https://github.com/oluwajubelo1/laravel-go-otellix-demo). It needs only Go: no database, and no API key, since a fake model answers until you set one. Each of its users may spend a cent a day, so a few questions show an answer charged to the user who asked, a long answer cut off when their budget runs out, and their next question refused with a 429.

Related guides:

- [Budget Guardrails](budget-guardrails.md): what limits and fallback actions do.
- [Budget Windows](budget-windows.md): rolling, daily and monthly budgets.
- [Verified Identity & Budgets](verified-identity.md): why budgets only limit IDs your code vouches for.
- [Tracer Providers](tracer-providers.md): how Otellix's spans join your application's traces.

---

## Requirements

- Laravel Go v0.1.2 or later, which needs Go 1.27.
- Otellix v1.12.0 or later. The package requires it, so `go get` brings it in.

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

### With a coding agent

If you build with a coding agent, such as Claude Code, Cursor or Codex, give it Otellix's [agent skill](https://agentskills.io) too. The skill teaches the agent to set the package up as this guide does: charging calls to users and teams, budgets, streams, Redis, `BudgetExceeded`, `otellix:spend` and tests, and the mistakes that stop budgets from working. It also sends the agent to the copy of this guide that matches the version you've installed, so the agent doesn't guess at Otellix's API.

Install it with the [skills CLI](https://github.com/vercel-labs/skills), which needs Node.js 22.20 or later. From your application's directory, run:

```shell
npx skills add oluwajubelo1/otellix
```

The CLI asks which coding agents you use. It keeps the skill in `.agents/skills/otellix-laravel-go/`, beside the skills your Laravel Go application came with. Codex, Cursor and many other agents read skills from that folder, so the CLI doesn't put the skill anywhere else for them. For the other agents you pick, it also links the skill into the agent's own folder, such as `.claude/skills/otellix-laravel-go` for Claude Code. Commit what it adds, so everyone who works on the application, and their agents, has the skill. To get a newer version of the skill later, run `npx skills update`.

Then ask your agent for what you need, such as "give each signed-in user 50 cents a day for AI answers, and answer 429 once it's spent". The skill is one Markdown file, [skills/otellix-laravel-go/SKILL.md](../skills/otellix-laravel-go/SKILL.md), so you can read what it tells your agent before you install it.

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

If a budget refuses the call, `err` is Laravel's *429 Too Many Requests* error, so `web.Fail(err)` answers 429. See [What happens over a limit](#what-happens-over-a-limit).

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
		return web.Fail(otellixlaravel.HTTPError(err))
	}
	// Add event.Token to the answer...
}
```

`TraceStream` returns a budget's refusal as a 429, as `Trace` does. A budget can also cut a stream off part way, when the answer runs past what the budget can still cover. `Recv` then returns the `*otellix.BudgetExceededError` on its own, so pass its error through `otellixlaravel.HTTPError`, as above, to answer 429 too. If you've already sent part of the answer to the browser, its status went with it, so end the stream with a message the user understands instead.

With Otellix's OpenAI provider, as in these examples, OpenAI reports a stream's usage after the last of the answer, and from v0.5.1 of the package, the stream is charged for it. From v0.5.2, that usage doesn't cut the stream off, even if it takes the user over their limit, since there's nothing left to stop: the stream ends with `io.EOF`, and the user's next call is checked against it. See [OpenAI streams](providers.md#openai-streams).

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

With `block`, the default, a call that would go over a limit isn't sent to the provider. `Trace` returns Laravel's *429 Too Many Requests* error instead, so `web.Fail(err)` answers the way Laravel answers any 429:

- A request that expects JSON, and any request to a route in `routes/api.go`, gets `{"message": "Too Many Requests"}`.
- Any other request gets your `resources/views/errors/429.html` view if you have one, or else your `errors/4xx.html` view, or else Laravel's error page. See Laravel's [error pages](https://github.com/laravel/go-framework/blob/0.x/docs/errors.md#error-pages).

Either way, the response has a `Retry-After` header with the number of seconds until the budget resets: the start of the next day or month for a calendar window, or, for a rolling window, when the oldest spend in it stops counting. Neither shows the user, project, spend or limit.

A refusal is an [expected outcome](https://github.com/laravel/go-framework/blob/0.x/docs/errors.md#failures-and-expected-outcomes), like a 404, not a failure of your application, so Laravel doesn't log it or report it to your error tracker.

Answering 429 needs v0.3.0 of the package or later. Earlier versions return the `*otellix.BudgetExceededError` itself, so `web.Fail` answers 500 and reports it.

With `notify`, the call runs anyway. If it leaves no budget, its span gets a `budget.warning` event. Use it to watch spend before you start blocking, and [listen for `BudgetExceeded`](#listening-for-calls-over-a-limit) to hear about each call over a limit.

With `downgrade`, a call over the limit switches to `OTELLIX_FALLBACK_MODEL`, such as `gpt-4o-mini`, and runs.

#### Answering in your own words

The 429 wraps the `*otellix.BudgetExceededError`, which holds the user and project, what they've spent, the limit, and `ResetAt`, when the budget resets. To answer a refusal your own way, find it with `errors.AsType` in your application's [`Render` function](https://github.com/laravel/go-framework/blob/0.x/docs/errors.md#rendering-errors). For example, this one tells API clients when they can try again, and leaves browsers, and every other error, to Laravel:

```go
func renderError(r *web.Request, err error) *web.Response {
	exceeded, ok := errors.AsType[*otellix.BudgetExceededError](err)
	if !ok || !r.ExpectsJSON() {
		return nil
	}

	// Whole seconds, rounded up, as Laravel's rate limits give them.
	retryAfter := max(int(math.Ceil(time.Until(exceeded.ResetAt).Seconds())), 1)

	return web.JSON(map[string]any{
		"message":   "You've used today's AI allowance.",
		"resets_at": exceeded.ResetAt,
	}).
		WithStatus(http.StatusTooManyRequests).
		WithHeader("Retry-After", strconv.Itoa(retryAfter))
}
```

Laravel only adds the error's `Retry-After` header to responses it renders itself, so a `Render` function sets its own, along with the status. To show `ResetAt` in the user's time zone, see [Showing reset times to users](budget-windows.md#showing-reset-times-to-users).

#### Refusals from streams and the SDK

`Trace` and `TraceStream` return a refusal as the 429. Two other places return the `*otellix.BudgetExceededError` on its own, which `web.Fail` would answer with a 500 and report as a failure:

- `Recv`, when a budget cuts a stream off part way. See [Making LLM calls](#making-llm-calls).
- An SDK call through Otellix's SDK middleware. See [Otellix's SDK middleware](#otellixs-sdk-middleware).

Pass their errors through `otellixlaravel.HTTPError`. It turns a budget's refusal into the same 429, and returns any other error as it is:

```go
return web.Fail(otellixlaravel.HTTPError(err))
```

#### In queued jobs

A job whose call a budget refuses fails, as it would with any other error, and the worker retries it if the job's options allow. It doesn't wait on the queue, as a job that a [rate limit](https://github.com/laravel/go-framework/blob/0.x/docs/rate-limiting.md#outside-a-request) refuses does, because a budget can take a day or a month to reset.

Since a refusal is an expected outcome, Laravel doesn't report the failed job to your error tracker. The job is still in the [failed jobs table](https://github.com/laravel/go-framework/blob/0.x/docs/queues.md#failed-jobs), with the budget's details in its error:

```text
Too Many Requests: budget exceeded: user=42 project= spend=$2.0130 limit=$2.0000 resets=2026-12-04T09:15:00Z
```

Its [`Failed` method](https://github.com/laravel/go-framework/blob/0.x/docs/queues.md#handling-failures) runs too, so you can tell the user their work wasn't done.

To wait for the budget instead, check for the refusal with `errors.AsType`, and release the job until the budget resets. Each release counts toward the job's `Tries`, so give it a `RetryFor` longer than your budget window instead:

```go
func (SummariseTicket) JobOptions() queue.Options {
	return queue.Options{RetryFor: 48 * time.Hour}
}

func (j SummariseTicket) Handle(ctx context.Context) error {
	_, err := otellixlaravel.Trace(ctx, llm, params,
		otellix.WithUserID(strconv.FormatInt(j.UserID, 10)),
	)
	if exceeded, ok := errors.AsType[*otellix.BudgetExceededError](err); ok {
		return queue.Release(time.Until(exceeded.ResetAt))
	}
	return err
}
```

With a rolling window, the job may come back to find the user still over their limit, since only the oldest spend has stopped counting. It then waits again, until its `RetryFor` runs out.

### Listening for calls over a limit

Each time a call goes over a limit, the package dispatches an `otellixlaravel.BudgetExceeded` [event](https://github.com/laravel/go-framework/blob/0.x/docs/events.md), whatever the budget does about it: when `block` refuses the call, when `notify` lets it run, and when `downgrade` switches it to the fallback model. It's also dispatched when a stream goes over a limit part way, and for SDK calls through [Otellix's SDK middleware](#otellixs-sdk-middleware). From v0.5.2 of the package, a stream doesn't dispatch it for usage reported after its answer, as OpenAI reports it, even if that usage takes the user over their limit. The answer has already arrived, so the user's next call over the limit dispatches it instead. Listen for it to alert your team, log the overrun, or tell the user their allowance has run out.

A listener of `BudgetExceeded` is like any other listener. For example, this one logs each call over a limit:

```go
// listeners/log_budget_exceeded.go
package listeners

import (
	"context"
	"log/slog"

	otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"
)

func LogBudgetExceeded(ctx context.Context, e otellixlaravel.BudgetExceeded) error {
	slog.WarnContext(ctx, "An LLM call went over a budget.",
		"user", e.UserID,
		"project", e.ProjectID,
		"spent", e.CurrentSpend,
		"limit", e.Limit,
		"action", e.Action.String(), // block, notify or downgrade
	)

	return nil
}
```

Register it in `listeners.All`, as Laravel's guide on [registering listeners](https://github.com/laravel/go-framework/blob/0.x/docs/events.md#registering-listeners) shows:

```go
var All = []laravel.Listener{
	laravel.Listen(LogBudgetExceeded),
}
```

The event tells the listener about the call, and about the limit it went over:

| Field | What it holds |
| --- | --- |
| `UserID` | The user the call was charged to, such as `"42"`, or `""` for a call with no user. It isn't always the signed-in user: see [Which ID wins](#which-id-wins). |
| `ProjectID` | The project the call was charged to, or `""` for none |
| `CurrentSpend` | What has been spent against the limit this window, in US dollars. It can be less than `Limit`: a call is over when its estimated cost doesn't fit in what's left. |
| `Limit` | The limit, in US dollars |
| `ResetAt` | When the budget resets |
| `Action` | What the package did about the call: `otellix.FallbackBlock` refused it, or cut its stream off; `otellix.FallbackNotify` let it run; and `otellix.FallbackDowngrade` switched it to the fallback model. |

A call can be held to a user's limit and a project's at once. The event describes the one with the least left, as the refusal's `*otellix.BudgetExceededError` does. `Action` can differ from `OTELLIX_BUDGET_ACTION`: with `downgrade`, a stream that goes over part way can't change its model, so it runs on, and reports `otellix.FallbackNotify`.

`BudgetExceeded` is Otellix's `otellix.BudgetExceeded`, which [Reacting to calls over a limit](budget-guardrails.md#reacting-to-calls-over-a-limit) describes in full.

#### Slow work belongs on the queue

The package dispatches the event with the call's context, before `Trace`, `TraceStream` or `Recv` returns. So a listener registered with `laravel.Listen` runs inside the request, while the user waits for their answer. Like any listener, it can read the request's signed-in user with `auth.User`.

For slow work, such as emailing the user, use a [queued listener](https://github.com/laravel/go-framework/blob/0.x/docs/events.md#queued-listeners). A user over their limit often tries again, and each try dispatches the event, so this one emails each user once, until their budget resets:

```go
// listeners/email_budget_exceeded.go
package listeners

import (
	"context"
	"time"

	"go.laravel.com/cache"

	otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"
)

type EmailBudgetExceeded struct {
	UserID  string
	ResetAt time.Time
}

func QueueBudgetEmail(e otellixlaravel.BudgetExceeded) EmailBudgetExceeded {
	return EmailBudgetExceeded{UserID: e.UserID, ResetAt: e.ResetAt}
}

// ShouldQueue skips calls with no user, such as a guest's.
func (j EmailBudgetExceeded) ShouldQueue() bool {
	return j.UserID != ""
}

func (j EmailBudgetExceeded) Handle(ctx context.Context) error {
	// Add stores the key only if it isn't there yet, so only the first job
	// for each user sends an email, until the key expires as the budget resets.
	first, err := cache.Add(ctx, "budget-emailed:"+j.UserID, true, time.Until(j.ResetAt))
	if err != nil || !first {
		return err
	}

	// Email user j.UserID that their AI allowance resets at j.ResetAt...

	return nil
}
```

```go
var All = []laravel.Listener{
	laravel.ListenQueued(QueueBudgetEmail),
}
```

`cache.Add` uses your default cache store, so with several servers, use a [store](https://github.com/laravel/go-framework/blob/0.x/docs/cache.md#configuration) that they all share, such as `database` or `redis`. If a job runs after the budget has reset, `time.Until` is negative, so `Add` stores nothing and the job sends no email.

#### What listeners can't change

A listener's error is [reported](https://github.com/laravel/go-framework/blob/0.x/docs/errors.md#reporting-errors), and doesn't change what happens to the call: a refused call still answers 429, and a call that `notify` lets run still runs.

The calls a listener makes with the `ctx` it receives don't dispatch `BudgetExceeded` again. So a listener can ask an LLM to word its message, charged to the same user, without setting off an endless chain of events. That call is still held to the user's budget like any other, so it's refused too if they're over their limit.

> **Don't make calls charged to the same budget from a queued listener.** A queued listener's job runs later, with a context of its own, so its calls can dispatch the event again. If they're charged to the same budget, such as with `otellix.WithUserID(j.UserID)`, they're over the limit too. Each would dispatch the event and queue the listener again, without end.

#### In a database transaction

Laravel holds events dispatched inside a [database transaction](https://github.com/laravel/go-framework/blob/0.x/docs/events.md#database-transactions) until it commits, and discards them if it rolls back. So if a call inside `db.Transaction` is refused, and your code returns the error, rolling the transaction back, your listeners never hear of it. Make LLM calls outside transactions: a call can take seconds, and the transaction holds its locks all that time.

#### Calls without the application

The package dispatches the event through the application in the call's context, as it finds [Redis](#pass-the-requests-context). A call made with `context.Background()`, such as in a goroutine you started, can't dispatch it, so Otellix reports that through OpenTelemetry's error handler instead.

Dispatching `BudgetExceeded` needs v0.4.0 of the package or later.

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

### Seeing what's been spent

The `otellix:spend` command lists the budgets with the most spend in the current window, with what's left of each limit and when it resets:

```shell
laravel otellix:spend
```

```
┌──────────────┬────────┬─────────┬────────┬──────────────────────┐
│ Budget       ┆ Spent  ┆ Limit   ┆ Left   ┆ Resets               │
╞══════════════╪════════╪═════════╪════════╪══════════════════════╡
│ project 7    ┆ $37.50 ┆ $100.00 ┆ $62.50 ┆ 2026-12-04 00:00 UTC │
│ user 42      ┆ $25.00 ┆ $30.00  ┆ $5.00  ┆ 2026-12-04 00:00 UTC │
│ unattributed ┆ $12.50 ┆ $20.00  ┆ $7.50  ┆ 2026-12-04 00:00 UTC │
│ user 43      ┆ $12.50 ┆ $30.00  ┆ $17.50 ┆ 2026-12-04 00:00 UTC │
└──────────────┴────────┴─────────┴────────┴──────────────────────┘
```

Here users 42 and 43 belong to project 7, so the project's spend is theirs added together. Each row is one budget:

| Column | Meaning |
| --- | --- |
| Budget | `user 42` for a user's budget and `project 7` for a project's, by the IDs that calls are [charged to](#who-a-call-is-charged-to), or `unattributed` for the budget that [calls with no user](#calls-with-no-user) share |
| Spent | What's been spent in the current window, counting calls still running. In a terminal, it turns yellow at 80% of the limit and red once the limit is reached. |
| Limit | The budget's limit, or `none` |
| Left | What's left of the limit |
| Resets | When spend next drops. For a calendar window, that's the start of the next day or month, in `OTELLIX_BUDGET_TIMEZONE`. For a rolling window, it's when the oldest spend in it stops counting, in UTC. |

The package keeps track of each user's and project's spend even when no limit applies to them, so you can see what they spend before you choose a limit. Their `Limit` shows `none`. The spend of calls with no user is kept only while `OTELLIX_UNATTRIBUTED_LIMIT` is set.

The command shows the 20 budgets with the most spend, and says so when there are more. `--top=50` shows 50, and `--top=0` shows them all. Budgets with the same spend come in order of their IDs.

To look up one user or project, name them:

```shell
laravel otellix:spend --user=42
laravel otellix:spend --project=7
```

A lookup shows the budget even when nothing has been spent, with its whole limit left. Name a user and a project to see both.

The command needs v0.5.0 of the package or later.

#### Where the command finds spend

A command runs in a process of its own, not in your servers. So it reads spend from where your servers keep it, which needs `OTELLIX_BUDGET_STORE=redis` on the machine you run it on, with the same Redis connection and prefix as your servers. Running it on one of your servers takes care of that.

With the memory store, each server's spend is in that server's memory, which the command can't see. It doesn't show you an empty table: it stops with an error that tells you to keep spend in Redis.

If Redis can't be reached, the command fails with the connection's error, rather than show that nothing has been spent.

With [a store of your own](#a-store-of-your-own), lookups work. To list budgets, the store has to implement `otellix.BudgetLister`. See [Stores that can list their budgets](budget-guardrails.md#stores-that-can-list-their-budgets).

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

### The OpenTelemetry GenAI names

From v0.6.0 of the package, which requires Otellix v1.12.0, each span also records the names of the [OpenTelemetry GenAI semantic conventions](semantic-conventions.md), such as `user.id`, `gen_ai.provider.name` and `gen_ai.usage.input_tokens`, so tools built for them can read your spans. Otellix records the conventions' metrics alongside its own too.

To record only one set of names, set `OTELLIX_SEMCONV` in `.env`:

```ini
# gen_ai records only the conventions' names, and names spans as they do,
# such as "chat gpt-4o". legacy records only the original llm.* names.
# dup, the default, records both.
OTELLIX_SEMCONV=gen_ai
```

Laravel Go's `App.Run` copies `.env` into the process environment, where Otellix reads it, the first time the app makes a call. See [Semantic Conventions](semantic-conventions.md) for every name, and how to move your dashboards to the new ones.

### Metrics

Laravel Go doesn't set up OpenTelemetry metrics, and Otellix records its metrics, such as `otellix.llm.cost.usd` and the conventions' `gen_ai.client.inference.duration`, with OpenTelemetry's global meter provider. Until something sets one, they go nowhere. To serve them to Prometheus, set Otellix's Prometheus exporter as the global meter provider in `main.go`, and add a route for it:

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
if err != nil {
	return web.Fail(otellixlaravel.HTTPError(err))
}
```

The SDK returns a budget's refusal as the `*otellix.BudgetExceededError` on its own, so pass its errors through `otellixlaravel.HTTPError` to answer *429 Too Many Requests*, as `Trace` does. See [What happens over a limit](#what-happens-over-a-limit).

`From` returns the package's service for the application in the context, and `Options` returns its options: the budget, then `Config.Options`. Build the client once per application rather than per request if you can, such as in one of your application's [services](https://github.com/laravel/go-framework/blob/0.x/docs/services.md).

## Testing

In tests, the package works as it does in production. Each application that `laraveltest` builds has its own budget, with nothing spent, so tests can't affect one another. Set limits with `laraveltest.Env`, and use `providers.MockProvider` instead of a real provider:

```go
func TestSummariesStopAtTheUsersLimit(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": "0.01"}))

	// ...sign in a user, and call the route until their budget runs out...

	client.GetJSON("/summaries").
		AssertTooManyRequests().
		AssertHeaderPresent("Retry-After")
}
```

If your `.env` sets `OTELLIX_BUDGET_STORE=redis`, your tests read it too, unless you have a `.env.testing`. Then tests share spend through Redis, with each other and with earlier runs, and a test can find a user over their limit before it starts. Keep tests on the memory store in `.env.testing`:

```ini
OTELLIX_BUDGET_STORE=memory
```

To test with Redis on purpose, give each test a prefix of its own, such as with `laraveltest.Env(map[string]string{"OTELLIX_BUDGET_STORE": "redis", "OTELLIX_REDIS_PREFIX": "test_" + rand.Text()})`, and delete its keys when the test ends.

To check that a call over a limit dispatches [`BudgetExceeded`](#listening-for-calls-over-a-limit), record the event with Laravel's [event fake](https://github.com/laravel/go-framework/blob/0.x/docs/events.md#testing-events). `eventtest.Only` fakes just this event, so your application's other events still run their listeners:

```go
func TestSummariesOverTheLimitDispatchBudgetExceeded(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": "0.01"}))
	dispatched := eventtest.New(client, eventtest.Only(otellixlaravel.BudgetExceeded{}))

	// ...sign in a user, and call the route until their budget runs out...

	dispatched.AssertDispatched(func(e otellixlaravel.BudgetExceeded) bool {
		return e.Action == otellix.FallbackBlock
	})
}
```

The fake records the event instead of running its listeners. To test a listener on its own, call it with `client.Context()` and an event, as Laravel's guide on [testing a listener](https://github.com/laravel/go-framework/blob/0.x/docs/events.md#testing-a-listener) shows.

## Troubleshooting

**The application panics with "no services of type \*laravelgo.Otellix".**
The application calls the package but didn't list it. Add `otellixlaravel.New()` to `Packages` in `bootstrap/app.go`.

**Calls aren't charged to the signed-in user.**
Check that you passed the request, or a context made from it, and not `context.Background()`. Check that the route runs your auth middleware, such as `auth.Session` or an `auth.Via` guard. And check that your code didn't attach another user with `otellix.ContextWithUser`, which wins.

**A call over a budget answers 500, not 429, and is reported as a failure.**
Check that you use v0.3.0 of the package or later. If you do, the error came from `Recv`, part way through a stream, or from an SDK call through Otellix's SDK middleware. Both return the budget's error on its own. Pass it through `otellixlaravel.HTTPError`: see [Refusals from streams and the SDK](#refusals-from-streams-and-the-sdk).

**Jobs that a budget refused aren't in your error tracker.**
A refusal is an expected outcome, which Laravel doesn't report. The jobs are in the failed jobs table. See [In queued jobs](#in-queued-jobs).

**Your `BudgetExceeded` listeners don't run.**
Check that you use v0.4.0 of the package or later. The package dispatches the event when a call goes over a limit before it runs, or part way through a stream. A call that fits its estimate but then costs more doesn't dispatch it, and from v0.5.2, neither does a stream whose usage after its answer takes it over a limit. In both cases, the next call over the limit does. Events dispatched in a database transaction that rolls back are discarded, and calls that a listener of the event makes don't dispatch it again. See [Listening for calls over a limit](#listening-for-calls-over-a-limit).

**The error handler reports that "a call went over a budget, but its context doesn't carry the Laravel application".**
A call over a limit was made with a context that doesn't carry your application, such as `context.Background()` in a goroutine, so the package couldn't dispatch `BudgetExceeded`. Pass the request, or the job's or command's context. See [Calls without the application](#calls-without-the-application).

**Jobs or guests get `*otellix.UnattributedCallError`.**
`OTELLIX_USER_LIMIT` is set without `OTELLIX_UNATTRIBUTED_LIMIT`. See [Calls with no user](#calls-with-no-user).

**Users spend more than their limit.**
With several servers and the default memory store, each server counts separately. Set `OTELLIX_BUDGET_STORE=redis`: see [One server or many](#one-server-or-many). If you already keep budgets in Redis, check for Redis errors from the error handler, since calls run without limits while Redis can't be reached. Also check that every server has the same `APP_NAME`, or the same `OTELLIX_REDIS_PREFIX`. A single expensive call can also go over: the limit stops the next call, not the one in progress.

**Streams cost almost nothing, so users stream past their limit.**
Check that you use v0.5.1 of the package or later, which requires Otellix v1.11.1. Before it, streams through Otellix's OpenAI provider were charged for an estimate: no input tokens, and one output token for each token streamed. In tests, a stream from `providers.MockProvider` cost what its five tokens did, whatever its `Result`. See [Making LLM calls](#making-llm-calls).

**A stream ends with a refusal, or answers 429, after its whole answer has arrived.**
Check that you use v0.5.2 of the package or later, which requires Otellix v1.11.2. With v0.5.1, the usage that a provider such as OpenAI sends after the answer could take the stream over the limit, and cut it off there. See [Making LLM calls](#making-llm-calls).

**The error handler reports that "the Redis budget store needs the context of a Laravel request, job or command".**
A call was made with a context that doesn't carry your application, such as `context.Background()` in a goroutine, so the package couldn't find Redis and the call ran without its limits. Pass the request, or the job's or command's context. See [Pass the request's context](#pass-the-requests-context).

**`otellix:spend` says that spend is kept in the memory of each server.**
The command can't see the memory of your servers, since it runs in a process of its own. Keep spend in Redis, with `OTELLIX_BUDGET_STORE=redis`, on your servers and where you run the command. See [Where the command finds spend](#where-the-command-finds-spend).

**`otellix:spend` shows nothing spent, or less than your servers have.**
The command reads the Redis connection and prefix of the environment it runs in. Check that it has the same `OTELLIX_REDIS_CONNECTION`, Redis URL and `APP_NAME` or `OTELLIX_REDIS_PREFIX` as your servers. A `.env` on your laptop usually doesn't. Also check that it has the same `OTELLIX_BUDGET_WINDOW` and `OTELLIX_BUDGET_TIMEZONE`, so it counts the same window.

**`otellix:spend` says that no budget limit is set.**
The command reads your limits from its environment, as your servers do. Set `OTELLIX_USER_LIMIT`, `OTELLIX_PROJECT_LIMIT` or `OTELLIX_UNATTRIBUTED_LIMIT` there too.

**`laravel otellix:spend` fails with "unknown command".**
Check that you use v0.5.0 of the package or later, and that `otellixlaravel.New()` is in `Packages` in `bootstrap/app.go`.

**Spend drops to zero when the cache is cleared.**
Budgets are kept on the `cache` Redis connection, and clearing the cache empties its database. Keep them on another connection: see [Choosing the connection](#choosing-the-connection).

**The application won't start, and the error names an `OTELLIX_` setting.**
Fix the value it names. See [Settings that don't parse](#settings-that-dont-parse).

**`llm.call` spans are missing from your traces.**
Check that `OTEL_EXPORTER_OTLP_ENDPOINT` is set, that you passed the request rather than `context.Background()`, and that you use Otellix v1.8.0 or later. Earlier versions started spans from OpenTelemetry's global provider, which Laravel Go doesn't set, so they were dropped.

**Metrics are missing.**
Laravel Go doesn't set up metrics. See [Metrics](#metrics).
