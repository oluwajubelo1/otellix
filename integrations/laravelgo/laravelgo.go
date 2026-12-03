// Package laravelgo installs Otellix in a Laravel Go application. Each LLM
// call made with its Trace, TraceStream or Context is charged to the
// signed-in user, kept within the budget set in .env, and traced inside the
// request, job or command that made it.
//
// Install it in bootstrap/app.go:
//
//	import otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"
//
//	Packages: []laravel.Package{otellixlaravel.New()},
//
// Then make LLM calls with the request:
//
//	result, err := otellixlaravel.Trace(r, provider, params, otellix.WithFeatureID("summaries"))
//	if err != nil {
//		return web.Fail(err)
//	}
//
// A call over a budget fails with Laravel's 429 Too Many Requests error, so
// web.Fail answers 429 with a Retry-After header. See HTTPError.
//
// With budgets kept in Redis, the otellix:spend command shows what has been
// spent against them:
//
//	laravel otellix:spend
//	laravel otellix:spend --user=42
//
// See docs/laravel-go.md in the Otellix repository for the full guide.
package laravelgo

import (
	"context"

	laravel "go.laravel.com"
	"go.laravel.com/auth"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
)

// Package installs Otellix in an application. Pass it to
// laravel.Options.Packages.
type Package struct {
	configure []func(cfg *Config)
}

// New returns the package. Each configure function changes the settings that
// the package read from the environment, such as to set Config.Project:
//
//	otellixlaravel.New(func(cfg *otellixlaravel.Config) {
//		cfg.Project = func(ctx context.Context) string {
//			if auth.ID(ctx) == "" {
//				return "" // a guest, job or command
//			}
//			return strconv.FormatInt(auth.User[models.User](ctx).TeamID, 10)
//		}
//	})
func New(configure ...func(cfg *Config)) *Package {
	return &Package{configure: configure}
}

// Register reads the package's settings and gives the application its own
// Otellix, with its own budget, which From returns.
func (p *Package) Register(app *laravel.Registrar) error {
	cfg := configFromEnv(app.Env(), app.Config())
	for _, change := range p.configure {
		change(&cfg)
	}
	if err := cfg.validate(app.Config().Redis); err != nil {
		return err
	}
	app.Services(&Otellix{cfg: cfg, budget: cfg.budget()})
	app.Commands(&spendCommand{})

	return nil
}

// Otellix is the package's service in one application: its settings, and
// the budget that its calls share.
type Otellix struct {
	cfg    Config
	budget *otellix.BudgetConfig
}

// From returns the Otellix of ctx's application. Pass a request, or the
// context of a job, command or listener. It panics if the application
// didn't install the package with laravel.Options.Packages.
func From(ctx context.Context) *Otellix {
	return laravel.ServicesOf[*Otellix](ctx)
}

// Trace makes an LLM call with otellix.Trace, charged to the signed-in user
// and project in ctx, and kept within the application's budget. opts apply
// after the package's own options, so they may override them.
//
// A call that a budget refuses fails with Laravel's 429 Too Many Requests
// error, which wraps the *otellix.BudgetExceededError: see HTTPError.
func Trace(ctx context.Context, provider providers.Provider, params providers.CallParams, opts ...otellix.Option) (providers.CallResult, error) {
	return From(ctx).Trace(ctx, provider, params, opts...)
}

// TraceStream is Trace for a streamed call, with otellix.TraceStream. A
// stream that a budget cuts off part way returns the
// *otellix.BudgetExceededError from Recv, which HTTPError turns into a 429.
func TraceStream(ctx context.Context, provider providers.Provider, params providers.CallParams, opts ...otellix.Option) (*otellix.Stream, error) {
	return From(ctx).TraceStream(ctx, provider, params, opts...)
}

// Context returns ctx with its signed-in user and project attached for
// Otellix. See Otellix.Context.
func Context(ctx context.Context) context.Context {
	return From(ctx).Context(ctx)
}

// Trace is the package-level Trace for o's application.
func (o *Otellix) Trace(ctx context.Context, provider providers.Provider, params providers.CallParams, opts ...otellix.Option) (providers.CallResult, error) {
	result, err := otellix.Trace(o.Context(ctx), provider, params, o.Options(opts...)...)

	return result, HTTPError(err)
}

// TraceStream is the package-level TraceStream for o's application.
func (o *Otellix) TraceStream(ctx context.Context, provider providers.Provider, params providers.CallParams, opts ...otellix.Option) (*otellix.Stream, error) {
	stream, err := otellix.TraceStream(o.Context(ctx), provider, params, o.Options(opts...)...)

	return stream, HTTPError(err)
}

// Context returns ctx with the signed-in user, and the project that
// Config.Project returns, attached for Otellix. Every Otellix call made with
// the result is charged to them, including calls made through Otellix's
// OpenAI and Anthropic SDK middleware. A user or project your code already
// attached with otellix.ContextWithUser or otellix.ContextWithProject is
// kept.
//
// The user is read when Context is called, not by a middleware, so it works
// wherever the application's auth middleware runs, and in queued jobs that
// attach a user with auth.WithUser.
func (o *Otellix) Context(ctx context.Context) context.Context {
	if otellix.UserFromContext(ctx) == "" {
		if id := auth.ID(ctx); id != "" {
			ctx = otellix.ContextWithUser(ctx, id)
		}
	}
	if o.cfg.Project != nil && otellix.ProjectFromContext(ctx) == "" {
		if id := o.cfg.Project(ctx); id != "" {
			ctx = otellix.ContextWithProject(ctx, id)
		}
	}

	return ctx
}

// Options returns the options that the package applies to every call: its
// budget, then Config.Options, then opts. Use them with Otellix's SDK
// middleware, with a context from Context:
//
//	client := openai.NewClient(option.WithMiddleware(
//		otellixopenai.Middleware(otellixlaravel.From(ctx).Options()...),
//	))
//	completion, err := client.Chat.Completions.New(otellixlaravel.Context(r), params)
func (o *Otellix) Options(opts ...otellix.Option) []otellix.Option {
	all := make([]otellix.Option, 0, 1+len(o.cfg.Options)+len(opts))
	if o.budget != nil {
		all = append(all, otellix.WithBudgetConfig(o.budget))
	}
	all = append(all, o.cfg.Options...)

	return append(all, opts...)
}
