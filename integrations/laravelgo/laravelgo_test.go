package laravelgo_test

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/oluwajubelo1/otellix"
	otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"
	"github.com/oluwajubelo1/otellix/providers"
)

func TestCallsAreChargedToTheSignedInUser(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))

	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
	a.as(1).Get("/user/call").AssertOK().AssertSee(`over budget for user "1"`)
	a.as(2).Get("/user/call").AssertOK().AssertSee("called")

	if a.llm.CallCount != 2 {
		t.Errorf("the provider was called %d times, want 2: the call over budget shouldn't reach it", a.llm.CallCount)
	}
}

func TestStreamsAndSDKCallsAreChargedToTheSignedInUser(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))

	// User 1 spends their budget, so their streamed and SDK calls are refused
	// as theirs.
	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
	a.as(1).Get("/user/stream").AssertOK().AssertSee(`over budget for user "1"`)
	a.as(1).Get("/user/sdk").AssertOK().AssertSee(`over budget for user "1"`)

	// User 2's SDK call is charged to user 2, which their next call shows.
	a.as(2).Get("/user/sdk").AssertOK().AssertSee("called")
	a.as(2).Get("/user/call").AssertOK().AssertSee(`over budget for user "2"`)

	// So is user 3's stream, charged its usage when it ends.
	a.as(3).Get("/user/stream").AssertOK().AssertSee("called")
	a.as(3).Get("/user/call").AssertOK().AssertSee(`over budget for user "3"`)
}

func TestStreamsAreNotCutOffForUsageAfterTheirAnswer(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))
	llm := &usageAfterAnswer{MockProvider: providers.MockProvider{ProviderName: "openai"}, usage: expensive}

	stream, err := otellixlaravel.TraceStream(auth.WithUser(a.Context(), &user{ID: 1}), llm, providers.CallParams{Model: "gpt-4o"})
	if err != nil {
		t.Fatalf("the stream didn't start: %v", err)
	}
	defer func() { _ = stream.Close() }()
	var answer string
	for {
		evt, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("the stream ended with %v after %q, want io.EOF, since its usage came after the whole answer", err, answer)
		}
		answer += evt.Token
	}

	if answer != "Hello" {
		t.Errorf("the stream gave %q, want Hello", answer)
	}
	// The usage took user 1 over their limit, which their next call shows.
	a.as(1).Get("/user/call").AssertOK().AssertSee(`over budget for user "1"`)
}

// usageAfterAnswer is a provider whose streams answer "Hello", then send
// usage on an event of its own, as OpenAI's streams do.
type usageAfterAnswer struct {
	providers.MockProvider
	usage providers.CallResult
}

func (p *usageAfterAnswer) Stream(ctx context.Context, params providers.CallParams) (providers.Stream, error) {
	return &eventStream{events: []providers.StreamEvent{
		{Token: "Hel"}, {Token: "lo"},
		{InputTokens: p.usage.InputTokens, OutputTokens: p.usage.OutputTokens},
	}}, nil
}

// eventStream returns its events in turn, then io.EOF.
type eventStream struct {
	events []providers.StreamEvent
	sent   int
}

func (s *eventStream) Recv() (providers.StreamEvent, error) {
	if s.sent == len(s.events) {
		return providers.StreamEvent{}, io.EOF
	}
	s.sent++
	return s.events[s.sent-1], nil
}

func (s *eventStream) Close() error { return nil }

func TestCallsWithNoUserAreRefusedWhileOnlyUsersAreLimited(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))

	a.Get("/call").AssertOK().AssertSee("refused: no user")
}

func TestCallsWithNoUserShareTheUnattributedLimit(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{
		"OTELLIX_USER_LIMIT":         limit,
		"OTELLIX_UNATTRIBUTED_LIMIT": limit,
	}))

	a.Get("/call").AssertOK().AssertSee("called")
	a.Get("/call").AssertOK().AssertSee(`over budget for user ""`)
	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
}

func TestCallsAreChargedToTheProject(t *testing.T) {
	a := newApp(t, laravel.Options{}, func(cfg *otellixlaravel.Config) {
		cfg.Project = teamOf
	}, laraveltest.Env(map[string]string{"OTELLIX_PROJECT_LIMIT": limit}))

	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
	// User 2 hasn't spent anything, but shares team a's budget with user 1.
	a.as(2).Get("/user/call").AssertOK().AssertSee(`over budget for user "2" project "a"`)
	a.as(3).Get("/user/call").AssertOK().AssertSee("called")
}

func TestWithoutLimitsCallsAreNotLimited(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil)

	for range 3 {
		a.Get("/call").AssertOK().AssertSee("called")
		a.as(1).Get("/user/call").AssertOK().AssertSee("called")
	}
}

func TestDowngradeSwitchesCallsOverTheLimitToTheFallbackModel(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{
		"OTELLIX_USER_LIMIT":     limit,
		"OTELLIX_BUDGET_ACTION":  "downgrade",
		"OTELLIX_FALLBACK_MODEL": "gpt-4o-mini",
	}))

	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
	if got := a.llm.LastParams.Model; got != "gpt-4o" {
		t.Errorf("the call within the limit used %q, want gpt-4o", got)
	}
	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
	if got := a.llm.LastParams.Model; got != "gpt-4o-mini" {
		t.Errorf("the call over the limit used %q, want the fallback model gpt-4o-mini", got)
	}
}

func TestCodeMayChangeTheSettingsFromTheEnvironment(t *testing.T) {
	a := newApp(t, laravel.Options{}, func(cfg *otellixlaravel.Config) {
		cfg.UserLimit = 0
	}, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))

	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
}

func TestCallsOutsideARequestHaveNoUser(t *testing.T) {
	a := newApp(t, laravel.Options{}, func(cfg *otellixlaravel.Config) {
		cfg.Project = teamOf
	}, laraveltest.Env(map[string]string{"OTELLIX_UNATTRIBUTED_LIMIT": limit}))

	// The application's context, as a job or command gets, has no auth guard.
	_, err := otellixlaravel.Trace(a.Context(), a.llm, providers.CallParams{Model: "gpt-4o"})
	if got := outcome(err); got != "called" {
		t.Fatalf("the first call outside a request was %s, want called", got)
	}
	_, err = otellixlaravel.Trace(a.Context(), a.llm, providers.CallParams{Model: "gpt-4o"})
	if got := outcome(err); got != `over budget for user "" project ""` {
		t.Errorf("the second call outside a request was %s, want over the shared limit for calls with no user", got)
	}
}

func TestCallsAreChargedToTheUserAJobAttaches(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))

	// A job or command acting for a user attaches them with auth.WithUser.
	ctx := auth.WithUser(a.Context(), &user{ID: 5})
	_, err := otellixlaravel.Trace(ctx, a.llm, providers.CallParams{Model: "gpt-4o"})
	if got := outcome(err); got != "called" {
		t.Fatalf("the job's first call was %s, want called", got)
	}
	_, err = otellixlaravel.Trace(ctx, a.llm, providers.CallParams{Model: "gpt-4o"})
	if got := outcome(err); got != `over budget for user "5" project ""` {
		t.Errorf("the job's second call was %s, want over user 5's limit", got)
	}
}

func TestAUserTheCodeAttachedIsKept(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))
	ctx := otellix.ContextWithUser(context.Background(), "billing-account-9")

	got := otellixlaravel.From(a.Context()).Context(ctx)
	if user := otellix.UserFromContext(got); user != "billing-account-9" {
		t.Errorf("Context changed the user to %q, want the one the code attached", user)
	}
}

func TestSpansAreInsideTheRequestAndRecordTheUser(t *testing.T) {
	spans := tracetest.NewSpanRecorder()
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(spans))
	a := newApp(t, laravel.Options{TracerProvider: provider}, nil)

	a.as(7).Get("/user/call").AssertOK().AssertSee("called")

	var llm, request sdktrace.ReadOnlySpan
	for _, span := range spans.Ended() {
		switch {
		case span.Name() == "llm.call":
			llm = span
		case span.SpanKind() == trace.SpanKindServer:
			request = span
		}
	}
	if llm == nil || request == nil {
		t.Fatalf("Laravel's provider recorded %d spans without both an llm.call and a request span", len(spans.Ended()))
	}
	if llm.Parent().SpanID() != request.SpanContext().SpanID() {
		t.Errorf("llm.call's parent is %v, want the request span %q", llm.Parent().SpanID(), request.Name())
	}
	attrs := map[string]string{}
	for _, kv := range llm.Attributes() {
		attrs[string(kv.Key)] = kv.Value.String()
	}
	if attrs["llm.user_id"] != "7" || attrs["llm.user_verified"] != "true" {
		t.Errorf("llm.call records user %q verified %q, want user 7, verified", attrs["llm.user_id"], attrs["llm.user_verified"])
	}
	// By default, Otellix records the OpenTelemetry GenAI conventions'
	// names too.
	if attrs["user.id"] != "7" || attrs["otellix.user.verified"] != "true" || attrs["gen_ai.operation.name"] != "chat" {
		t.Errorf("llm.call records user.id %q, otellix.user.verified %q and gen_ai.operation.name %q, want 7, true and chat",
			attrs["user.id"], attrs["otellix.user.verified"], attrs["gen_ai.operation.name"])
	}
}

func TestInvalidSettingsStopTheApplicationStarting(t *testing.T) {
	for _, tc := range []struct {
		name      string
		env       map[string]string
		configure func(cfg *otellixlaravel.Config)
		want      string
	}{
		{"limit that isn't a number", map[string]string{"OTELLIX_USER_LIMIT": "five"}, nil, "OTELLIX_USER_LIMIT is set to \"five\", which isn't an amount of US dollars"},
		{"negative limit", map[string]string{"OTELLIX_PROJECT_LIMIT": "-1"}, nil, "OTELLIX_PROJECT_LIMIT is set to \"-1\", which isn't an amount of US dollars"},
		{"unknown window", map[string]string{"OTELLIX_BUDGET_WINDOW": "week"}, nil, "isn't day, month, or a duration"},
		{"unknown time zone", map[string]string{"OTELLIX_BUDGET_TIMEZONE": "Mars/Olympus"}, nil, "isn't a time zone"},
		{"unknown action", map[string]string{"OTELLIX_BUDGET_ACTION": "refuse"}, nil, "isn't block, notify, or downgrade"},
		{"downgrade without a model", map[string]string{"OTELLIX_USER_LIMIT": "1", "OTELLIX_BUDGET_ACTION": "downgrade"}, nil, "set OTELLIX_FALLBACK_MODEL"},
		{"project limit without Project", map[string]string{"OTELLIX_PROJECT_LIMIT": "1"}, nil, "set Config.Project"},
		{"unknown store", map[string]string{"OTELLIX_BUDGET_STORE": "disk"}, nil, "OTELLIX_BUDGET_STORE is set to \"disk\", which isn't memory or redis"},
		{"unknown store set by code", nil, func(cfg *otellixlaravel.Config) { cfg.StoreDriver = "disk" }, "Config.StoreDriver is \"disk\", which isn't memory or redis"},
		{"Redis connection the application lacks", map[string]string{"OTELLIX_BUDGET_STORE": "redis", "OTELLIX_REDIS_CONNECTION": "budgets"}, nil, "no Redis connection named \"budgets\": set OTELLIX_REDIS_CONNECTION to one in config.Redis.Connections, which has cache, default"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var configure []func(cfg *otellixlaravel.Config)
			if tc.configure != nil {
				configure = append(configure, tc.configure)
			}
			_, err := laravel.New(laravel.Options{
				Config:   laraveltest.Config(),
				Env:      config.NewEnv(tc.env),
				Packages: []laravel.Package{otellixlaravel.New(configure...)},
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("New returned %v, want an error containing %q", err, tc.want)
			}
		})
	}
}

func TestACalendarWindowInATimeZoneIsAccepted(t *testing.T) {
	newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{
		"OTELLIX_USER_LIMIT":      limit,
		"OTELLIX_BUDGET_WINDOW":   "month",
		"OTELLIX_BUDGET_TIMEZONE": "Africa/Lagos",
	})).as(1).Get("/user/call").AssertOK().AssertSee("called")
}
