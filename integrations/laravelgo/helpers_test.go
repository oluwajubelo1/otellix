package laravelgo_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"github.com/oluwajubelo1/otellix"
	otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"
	"github.com/oluwajubelo1/otellix/providers"
)

// user is the application's user model, as far as auth needs one.
type user struct {
	ID int64
}

// signedIn authenticates each request as the user whose ID the X-User header
// holds, and rejects a request without one, as a token guard would.
var signedIn = auth.Via(func(r *web.Request) (*user, error) {
	id, err := strconv.ParseInt(r.Header.Get("X-User"), 10, 64)
	if err != nil {
		return nil, nil
	}
	return &user{ID: id}, nil
})

// expensive is what each call costs: far more than the limits the tests set,
// although its estimate before the call fits within them. So a user's first
// call runs, and any after it are over the limit.
var expensive = providers.CallResult{InputTokens: 1_000_000, OutputTokens: 1_000_000}

// limit is a budget limit that one expensive call fits under, by its
// estimate, and then goes over.
var limit = fmt.Sprint(otellix.CalculateCost("openai", "gpt-4o", expensive) / 2)

// app is a test application with the package installed.
type app struct {
	*laraveltest.Client
	// llm is the provider that the application's routes call.
	llm *providers.MockProvider
}

// newApp returns an application with the package installed, configured by
// configure, and these routes, which make an LLM call with the package and
// answer with its outcome:
//
//   - GET /call as a guest;
//   - GET /user/call as the user the X-User header names;
//   - GET /user/stream, a streamed call, as that user;
//   - GET /user/sdk, a call through otellix.Trace with Context and Options,
//     as Otellix's SDK middleware makes it, as that user.
//
// GET /user/fail makes a call as that user, as an application's handler
// would: it answers "called", or fails with the call's error.
func newApp(t testing.TB, options laravel.Options, configure func(cfg *otellixlaravel.Config), with ...laraveltest.Option) *app {
	t.Helper()

	llm := &providers.MockProvider{ProviderName: "openai", Result: expensive}
	params := providers.CallParams{Model: "gpt-4o"}
	call := func(r *web.Request) *web.Response {
		_, err := otellixlaravel.Trace(r, llm, params)
		return web.Text(outcome(err))
	}

	if configure != nil {
		options.Packages = append(options.Packages, otellixlaravel.New(configure))
	} else {
		options.Packages = append(options.Packages, otellixlaravel.New())
	}
	options.Routes.Bare = func(route *routing.Router, _ *config.Config) {
		route.Get("/call", call)
		route.Get("/user/call", call).Middleware(signedIn)
		route.Get("/user/stream", func(r *web.Request) *web.Response {
			stream, err := otellixlaravel.TraceStream(r, llm, params)
			if err != nil {
				return web.Text(outcome(err))
			}
			defer func() { _ = stream.Close() }()
			for {
				if _, err := stream.Recv(); err != nil {
					return web.Text(outcome(ignoreEOF(err)))
				}
			}
		}).Middleware(signedIn)
		route.Get("/user/sdk", func(r *web.Request) *web.Response {
			_, err := otellix.Trace(otellixlaravel.Context(r), llm, params, otellixlaravel.From(r).Options()...)
			return web.Text(outcome(err))
		}).Middleware(signedIn)
		route.Get("/user/fail", func(r *web.Request) *web.Response {
			if _, err := otellixlaravel.Trace(r, llm, params); err != nil {
				return web.Fail(err)
			}
			return web.Text("called")
		}).Middleware(signedIn)
	}

	return &app{Client: laraveltest.New(t, options, with...), llm: llm}
}

// as returns a client whose requests are signed in as the user with id.
func (a *app) as(id int64) *laraveltest.Client {
	return a.WithHeader("X-User", strconv.FormatInt(id, 10))
}

// outcome describes how an LLM call ended.
func outcome(err error) string {
	var exceeded *otellix.BudgetExceededError
	var unattributed *otellix.UnattributedCallError
	switch {
	case err == nil:
		return "called"
	case errors.As(err, &exceeded):
		return fmt.Sprintf("over budget for user %q project %q", exceeded.UserID, exceeded.ProjectID)
	case errors.As(err, &unattributed):
		return "refused: no user"
	}
	return "error: " + err.Error()
}

// ignoreEOF returns nil for the end of a stream, and err otherwise.
func ignoreEOF(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// teamOf charges users 1 and 2 to team "a", and other users to their own
// team, as a Project function reading the signed-in user's record would.
func teamOf(ctx context.Context) string {
	id := auth.ID(ctx)
	switch id {
	case "":
		return ""
	case "1", "2":
		return "a"
	}
	return "team-" + id
}
