---
name: otellix-laravel-go
description: Adds LLM cost tracking, per-user and per-team spend limits, and tracing to Laravel for Go applications with Otellix's Laravel Go package (github.com/oluwajubelo1/otellix/integrations/laravelgo). Use when a Laravel for Go app calls OpenAI, Anthropic, Gemini or Ollama and needs to charge each call to a user or team, cap what they spend per day or month, answer 429 when their AI allowance runs out, cut off streamed answers that run over, listen for the BudgetExceeded event, share budgets across servers through Redis, show spend with otellix:spend, or test any of this. Use it whenever a Laravel for Go app already imports otellix, too.
---

# Otellix for Laravel for Go

Otellix's Laravel Go package charges each LLM call to the signed-in user, and to their team if you say how to find it. It holds calls to budgets set in `.env`, answers *429 Too Many Requests* once a budget runs out, and traces each call inside its request.

This skill describes v0.5.2 of the package, with Otellix v1.11.2. Much of it is about mistakes that stop budgets working without any error: a call charged to no one, or priced at $0, still runs, so nothing looks wrong.

## 1. Install the package, and find its guide

```sh
go get github.com/oluwajubelo1/otellix/integrations/laravelgo
```

It needs Laravel for Go v0.1.2 or later. The package's full guide ships in the Otellix module, matched to the version the app now uses:

```sh
go list -m -f '{{.Dir}}/docs/laravel-go.md' github.com/oluwajubelo1/otellix
```

This skill covers the common path. For anything else, such as Otellix's SDK middleware, a store of your own or metrics, read that section of the guide instead of guessing. In particular, don't call the root `otellix.Trace` from the app: the Laravel package's functions add the app's budget and the signed-in user, and the root function knows neither.

## 2. Register the package

List it in `Packages` in `bootstrap/app.go`:

```go
import otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"

Packages: []laravel.Package{
	otellixlaravel.New(),
},
```

The package's Go name is `laravelgo`. Import it as `otellixlaravel`, as its guide does, so it doesn't read like one of Laravel's own packages. Without this line, every call panics with "no services of type *laravelgo.Otellix".

## 3. Build the provider once, in services

Read the API key and model in `services.New`, like the app's other settings, and keep the provider on `Services`. Tests then swap it for a fake, and `laraveltest.Env` controls the settings:

```go
import (
	"github.com/openai/openai-go/option"

	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/openai"
)

type Services struct {
	LLM   providers.Provider
	Model string
}

func New(env *config.Env, app *laravel.App) Services {
	return Services{
		LLM:   openai.New(option.WithAPIKey(env.String("OPENAI_API_KEY", ""))),
		Model: env.String("OPENAI_MODEL", "gpt-4o-mini"),
	}
}
```

The other providers are `anthropic.New(opts...)` (with `github.com/anthropics/anthropic-sdk-go/option`), `gemini.New(ctx, apiKey)`, which also returns an error, and `ollama.New(opts...)`, all under `github.com/oluwajubelo1/otellix/providers/`.

**Check that Otellix knows the model's price.** Budgets count dollars, priced from Otellix's table of `provider/model` prices. A model missing from it costs $0, so no budget ever runs out, and Otellix only warns once, through OpenTelemetry's error handler. Check with `otellix.GetPricing("openai", model)`, and add a missing model where the app starts, such as in `services.New`:

```go
otellix.RegisterModel("openai", "ft:gpt-4o-mini:acme", otellix.PricingEntry{
	InputPricePerMToken:  0.30,
	OutputPricePerMToken: 1.20,
})
```

## 4. Make calls with the request

Call `otellixlaravel.Trace`, or `TraceStream` for a streamed answer, and pass it the request `r`, or the `ctx` that a job, command or listener receives. The package finds everything through that context: the signed-in user, the app's budget, its Redis connection and its event dispatcher. A context that doesn't come from the app, such as `context.Background()` in a goroutine you start, has none of them.

```go
result, err := otellixlaravel.Trace(r, s.LLM, providers.CallParams{
	Model:     s.Model,
	Messages:  []providers.Message{{Role: "user", Content: input.Text}},
	MaxTokens: 300,
}, otellix.WithFeatureID("summaries"))
if err != nil {
	return web.Fail(err) // a budget's refusal is already a 429
}

completion, ok := result.RawResponse.(*openaisdk.ChatCompletion)
if !ok || len(completion.Choices) == 0 {
	return web.Fail(errors.New("summaries: the model sent no answer"))
}

return web.JSON(map[string]any{"summary": completion.Choices[0].Message.Content})
```

`CallResult` holds the tokens and the model, but not the answer. The answer is in `RawResponse`, the SDK's own response: `*openai.ChatCompletion` from `github.com/openai/openai-go` for the OpenAI provider, imported under another name such as `openaisdk` since Otellix's provider package is also called `openai`, and `*anthropic.Message` from `github.com/anthropics/anthropic-sdk-go` for Anthropic. Use the two-value type assertion: a test's fake model sends no `RawResponse` unless you give it one.

### Streams

A budget can stop a stream in two places. `TraceStream` refuses before the call, with the 429. And `Recv` cuts the stream off part way, when the answer runs past what the budget can still cover. `Recv` returns the `*otellix.BudgetExceededError` on its own, not a 429, and by then the response's status has gone to the browser with the first token, so end the stream with a message the user understands:

```go
stream, err := otellixlaravel.TraceStream(r, s.LLM, params)
if err != nil {
	return web.Fail(err)
}

return web.Stream(func(w io.Writer) error {
	defer func() { _ = stream.Close() }()

	for {
		event, err := stream.Recv()
		if event.Token != "" {
			if _, werr := io.WriteString(w, event.Token); werr != nil {
				return werr
			}
		}

		if err == nil {
			continue
		}
		if errors.Is(err, io.EOF) {
			return nil
		}
		if _, over := errors.AsType[*otellix.BudgetExceededError](err); over {
			_, werr := io.WriteString(w, "\n\nYour AI allowance has run out, so this answer stops here.")
			return werr
		}
		return err
	}
})
```

If you read the whole stream before responding, pass `Recv`'s error through `otellixlaravel.HTTPError` instead: `web.Fail(otellixlaravel.HTTPError(err))` answers 429. Returning the raw budget error to `web.Fail` answers 500, and Laravel reports it as a failure.

Usage that a provider sends after the last token, as OpenAI does, is charged but doesn't cut the stream off, since the answer has already arrived. The user's next call is refused instead.

### SDK clients

If the app calls the OpenAI or Anthropic SDK directly, keep the client and add Otellix's SDK middleware with the package's options, then call it with `otellixlaravel.Context(r)`. The middleware is `Middleware` in `github.com/oluwajubelo1/otellix/providers/openai` or `.../providers/anthropic`:

```go
client := openaisdk.NewClient(option.WithMiddleware(otellixopenai.Middleware(otellixlaravel.From(r).Options()...)))

completion, err := client.Chat.Completions.New(otellixlaravel.Context(r), params)
if err != nil {
	return web.Fail(otellixlaravel.HTTPError(err))
}
```

Build the client once, in services, if you can. See the guide's "Otellix's SDK middleware" section.

## 5. Who a call is charged to

- **The signed-in user**, automatically. The package reads Laravel's `auth.ID` when the call is made, so the route needs the app's auth: `auth.Session` with `auth.Authenticate{}`, or an `auth.Via` guard.
- **Nobody**, for guests, queued jobs, commands and scheduled tasks, which have no signed-in user. In a job, charge the user it works for with `otellix.WithUserID(strconv.FormatInt(j.UserID, 10))`, or attach them with `auth.WithUser(ctx, user)`.
- **A team, tenant or project**, if you set `Config.Project`. Take the ID from the signed-in user's record. Never take it from request input such as a header, query or body, or a caller could name another team and spend its budget. Check `auth.ID` before `auth.User`, which panics where there's no auth guard, such as in a job:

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

`otellix.WithUserID` or `otellix.WithProjectID` on a call wins over `otellix.ContextWithUser` or `otellix.ContextWithProject`, which win over the signed-in user and `Config.Project`.

## 6. Budgets

Set limits in `.env`, in US dollars, and add them to `.env.example` too. Keep comments on lines of their own: in `.env`, a comment after an empty value becomes the value.

```ini
# Each signed-in user may spend 50 cents per window...
OTELLIX_USER_LIMIT=0.50
# ...each team $20, which needs Config.Project...
OTELLIX_PROJECT_LIMIT=20
# ...and all calls with no user $1 between them.
OTELLIX_UNATTRIBUTED_LIMIT=1

# day or month in this time zone, or a rolling duration such as 24h or 720h.
OTELLIX_BUDGET_WINDOW=day
OTELLIX_BUDGET_TIMEZONE=UTC

# block (the default) refuses a call over a limit, notify lets it run, and
# downgrade switches it to OTELLIX_FALLBACK_MODEL.
OTELLIX_BUDGET_ACTION=block

# memory (the default) or redis: see section 8.
OTELLIX_BUDGET_STORE=memory
```

With no limits, calls are still charged and traced, just not limited. Four things surprise people:

- **One window for every limit.** `OTELLIX_BUDGET_WINDOW` sets the window of the user, team and unattributed limits alike, so "$2 a day for each user and $50 a month for each team" can't be set. Say so, and pick one window, rather than inventing a second setting.
- **A user limit refuses calls with no user**, with `*otellix.UnattributedCallError`, unless `OTELLIX_UNATTRIBUTED_LIMIT` is set. Otherwise a guest or a job could spend without limit. `web.Fail` answers that error with a 500, so put LLM routes behind auth, and charge jobs to users or set an unattributed limit.
- **The app won't start** with a setting it can't parse, with `downgrade` but no `OTELLIX_FALLBACK_MODEL`, or with `OTELLIX_PROJECT_LIMIT` but no `Config.Project`. The error names the setting.
- `0` means no limit, and durations use Go's format: `720h`, not `30d`.

## 7. What happens over a limit

With `block`, a call that would go over a limit isn't sent. `Trace` and `TraceStream` return Laravel's 429 error, a `*web.Error` with a `Retry-After` header that wraps the `*otellix.BudgetExceededError`. `web.Fail(err)` answers it as Laravel answers any 429: `{"message": "Too Many Requests"}` to JSON requests, or the app's `errors/429.html` view. It's an expected outcome, like a 404, so it isn't logged or reported. With `notify`, the call runs anyway, and with `downgrade`, it switches to the fallback model.

To answer in your own words, find the refusal with `errors.AsType`. It holds `UserID`, `ProjectID`, `CurrentSpend`, `Limit` and `ResetAt`. Set the status and `Retry-After` yourself, since Laravel only adds the header to responses it renders:

```go
if exceeded, ok := errors.AsType[*otellix.BudgetExceededError](err); ok {
	retryAfter := max(1, int(math.Ceil(time.Until(exceeded.ResetAt).Seconds())))

	return web.JSON(map[string]any{
		"message":   "You've used today's AI allowance.",
		"resets_at": exceeded.ResetAt,
	}).WithStatus(http.StatusTooManyRequests).WithHeader("Retry-After", strconv.Itoa(retryAfter))
}
```

Do this in the handler, or in the app's `Render` function to cover every route.

In a queued job, a refusal fails the attempt like any other error, so the worker retries it only as the job's options allow, without waiting for the budget to reset. Laravel doesn't report it. To wait for the budget instead, return `queue.Release(time.Until(exceeded.ResetAt))` and give the job a `RetryFor` longer than the window.

## 8. More than one server: keep spend in Redis

The default memory store counts in each process. With three servers, a user can spend three times their limit, and every deploy starts a monthly budget again. With more than one server, or a window longer than a few hours:

```ini
OTELLIX_BUDGET_STORE=redis
REDIS_URL=redis://127.0.0.1:6379
```

That's all: the package uses the app's `default` Redis connection, which `REDIS_URL` sets, and checks and holds each call in one step, so servers can't both let through a call that only one fits. Name another connection with `OTELLIX_REDIS_CONNECTION`, but not `cache`, since clearing the cache deletes everyone's spend. Every server needs the same `APP_NAME` (or `OTELLIX_REDIS_PREFIX`), window and time zone. If Redis is down, calls run without their limits rather than fail, and Otellix reports each failure through OpenTelemetry's error handler.

Tests read `.env` too, so keep them on the memory store, in `.env.testing` or in `tests.New`'s `laraveltest.Env`:

```ini
OTELLIX_BUDGET_STORE=memory
```

## 9. Reacting to calls over a limit

Each time a call goes over a limit, the package dispatches `otellixlaravel.BudgetExceeded`: when `block` refuses it, when `notify` lets it run, when `downgrade` switches it, and when a stream is cut off. Its fields are `UserID`, `ProjectID`, `CurrentSpend`, `Limit`, `ResetAt` and `Action`, which is `otellix.FallbackBlock`, `otellix.FallbackNotify` or `otellix.FallbackDowngrade`.

```go
func LogBudgetExceeded(ctx context.Context, e otellixlaravel.BudgetExceeded) error {
	slog.WarnContext(ctx, "An LLM call went over a budget.",
		"user", e.UserID, "project", e.ProjectID,
		"spent", e.CurrentSpend, "limit", e.Limit, "action", e.Action.String())

	return nil
}
```

Register it in `listeners.All` with `laravel.Listen(LogBudgetExceeded)`. It runs inside the request, before the call returns, so do slow work such as email in a queued listener, with `laravel.ListenQueued`. Users over a limit often try again, and each try dispatches the event, so send at most one email per user per window. A queued listener's job runs later with its own context, so it mustn't make LLM calls charged to the same budget: each would go over, dispatch the event and queue the listener again. Events dispatched inside a database transaction that rolls back are dropped, so make LLM calls outside transactions.

## 10. Seeing who has spent what

```sh
laravel otellix:spend               # or: go run . otellix:spend
laravel otellix:spend --user=42
laravel otellix:spend --project=7
laravel otellix:spend --top=50      # 20 by default; 0 shows every budget
```

A command runs in a process of its own, so it can't see the servers' memory. It needs `OTELLIX_BUDGET_STORE=redis` where it runs, with the servers' Redis connection, prefix, window and limits. With the memory store, it stops with an error saying so.

## 11. Tests

Swap the provider for `providers.MockProvider`, and set limits with `laraveltest.Env`. Each test's application starts with nothing spent. Two details decide whether a budget test can fail at all:

- **Set `ProviderName`** to the provider the model belongs to, such as `"openai"`. The mock's name is `"mock"` by default, which has no prices, so its calls cost $0 and never use up a budget.
- **Make one call cost more than the limit.** `Result` sets the usage each call reports. Before a call, Otellix checks an estimate: the prompt's length divided by four for input tokens, plus 500 output tokens, or `MaxTokens` if that's lower. After the call, it charges the usage. So with a limit below one call's cost, the first call is allowed and the second is refused. 100,000 output tokens of gpt-4o-mini cost $0.06.

```go
func TestSummariesStopAtTheUsersLimit(t *testing.T) {
	client := tests.New(t, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": "0.05"}))
	llm := &providers.MockProvider{
		ProviderName: "openai",
		Result: providers.CallResult{
			InputTokens:  100,
			OutputTokens: 100_000,
			RawResponse: &openaisdk.ChatCompletion{Choices: []openaisdk.ChatCompletionChoice{
				{Message: openaisdk.ChatCompletionMessage{Content: "A short summary."}},
			}},
		},
	}
	services.From(client.Context()).LLM = llm
	user := client.Create(factories.User)

	client.ActingAs(&user).PostJSON("/summaries", map[string]any{"text": "A long ticket..."}).
		AssertOK()
	client.ActingAs(&user).PostJSON("/summaries", map[string]any{"text": "Another ticket..."}).
		AssertTooManyRequests().
		AssertHeaderPresent("Retry-After")

	if llm.CallCount != 1 {
		t.Errorf("the model was called %d times, want 1: a refused call shouldn't reach it", llm.CallCount)
	}
}
```

The mock's stream sends five tokens, "mock stream response", then reports `Result`'s usage with `io.EOF`. To check that a call over a limit dispatches the event, fake just that event, so the app's other listeners still run:

```go
dispatched := eventtest.New(client, eventtest.Only(otellixlaravel.BudgetExceeded{}))

// ...use up the budget...

dispatched.AssertDispatched(func(e otellixlaravel.BudgetExceeded) bool {
	return e.Action == otellix.FallbackBlock
})
```

## Before you finish

- `otellixlaravel.New()` is in `Packages`, and the app builds.
- Every LLM call goes through `otellixlaravel.Trace` or `TraceStream`, or the SDK middleware with `otellixlaravel.Context(r)`, with the request or the job's context.
- `otellix.GetPricing` knows the model.
- The limits are in `.env` and `.env.example`, and calls with no user are either behind auth, charged to a user, or covered by `OTELLIX_UNATTRIBUTED_LIMIT`.
- A stream that's cut off ends with a message, and a refusal answers 429, not 500.
- With more than one server, spend is in Redis, not on the `cache` connection, and tests stay on the memory store.
- A test shows a user's call refused with 429 and `Retry-After` once their budget runs out, and `go test ./...` passes.
- Tell the user what you set up: the limits and window, who calls are charged to, and how to see spend.
