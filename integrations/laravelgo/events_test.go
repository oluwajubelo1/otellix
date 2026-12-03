package laravelgo_test

import (
	"context"
	"errors"
	"maps"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/eventtest"
	"go.laravel.com/laraveltest"
	"go.laravel.com/web"

	"github.com/oluwajubelo1/otellix"
	otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"
	"github.com/oluwajubelo1/otellix/providers"
)

func TestARefusedCallDispatchesBudgetExceeded(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))
	dispatched := eventtest.New(a, eventtest.Only(otellixlaravel.BudgetExceeded{}))

	a.as(1).Get("/user/fail").AssertOK().AssertSee("called")
	dispatched.AssertNothingDispatched()

	a.as(1).GetJSON("/user/fail").AssertTooManyRequests()

	dispatched.AssertDispatchedTimes[otellixlaravel.BudgetExceeded](1)
	e := dispatched.Dispatched[otellixlaravel.BudgetExceeded]()[0]
	limitUSD, err := strconv.ParseFloat(limit, 64)
	if err != nil {
		t.Fatal(err)
	}
	spent := otellix.CalculateCost("openai", "gpt-4o", expensive)
	if e.UserID != "1" || e.ProjectID != "" || e.Limit != limitUSD || math.Abs(e.CurrentSpend-spent) > 1e-9 || e.Action != otellix.FallbackBlock {
		t.Errorf("BudgetExceeded is %+v, want user 1's refusal, with $%.2f spent of $%.2f", e, spent, limitUSD)
	}
	// The budget is a rolling day's, so it resets a day after the first call.
	if until := time.Until(e.ResetAt); until < 23*time.Hour || until > 24*time.Hour {
		t.Errorf("BudgetExceeded resets at %v, want about a day from now", e.ResetAt)
	}
}

func TestCallsThatRunAnywayDispatchBudgetExceeded(t *testing.T) {
	for _, tc := range []struct {
		name   string
		env    map[string]string
		action otellix.FallbackAction
	}{
		{"notify", map[string]string{"OTELLIX_BUDGET_ACTION": "notify"}, otellix.FallbackNotify},
		{"downgrade", map[string]string{"OTELLIX_BUDGET_ACTION": "downgrade", "OTELLIX_FALLBACK_MODEL": "gpt-4o-mini"}, otellix.FallbackDowngrade},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]string{"OTELLIX_USER_LIMIT": limit}
			maps.Copy(env, tc.env)
			a := newApp(t, laravel.Options{}, nil, laraveltest.Env(env))
			dispatched := eventtest.New(a, eventtest.Only(otellixlaravel.BudgetExceeded{}))

			a.as(1).Get("/user/call").AssertOK().AssertSee("called")
			a.as(1).Get("/user/call").AssertOK().AssertSee("called")

			dispatched.AssertDispatchedTimes[otellixlaravel.BudgetExceeded](1)
			dispatched.AssertDispatched(func(e otellixlaravel.BudgetExceeded) bool {
				return e.UserID == "1" && e.Action == tc.action
			})
		})
	}
}

func TestStreamsAndSDKCallsDispatchBudgetExceeded(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))
	dispatched := eventtest.New(a, eventtest.Only(otellixlaravel.BudgetExceeded{}))

	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
	a.as(1).Get("/user/stream").AssertOK().AssertSee(`over budget for user "1"`)
	a.as(1).Get("/user/sdk").AssertOK().AssertSee(`over budget for user "1"`)

	dispatched.AssertDispatchedTimes[otellixlaravel.BudgetExceeded](2)
}

func TestAListenersErrorIsReportedAndTheCallIsStillRefused(t *testing.T) {
	errMailServer := errors.New("the mail server is down")
	a := newApp(t, laravel.Options{Listeners: []laravel.Listener{
		laravel.Listen(func(ctx context.Context, e otellixlaravel.BudgetExceeded) error {
			return errMailServer
		}),
	}}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))

	a.as(1).Get("/user/fail").AssertOK().AssertSee("called")
	a.as(1).GetJSON("/user/fail").AssertTooManyRequests()

	a.AssertReported(errMailServer)
}

func TestAListenersOwnCallsDontDispatchBudgetExceededAgain(t *testing.T) {
	var heard atomic.Int32
	llm := &providers.MockProvider{ProviderName: "openai", Result: expensive}
	a := newApp(t, laravel.Options{Listeners: []laravel.Listener{
		laravel.Listen(func(ctx context.Context, e otellixlaravel.BudgetExceeded) error {
			// Without the guard, the listener's call would dispatch the
			// event again, without end, so stop after a few, for the test
			// to fail rather than hang.
			if heard.Add(1) > 3 {
				return nil
			}
			// A call charged to the same user, who is over their budget,
			// as a listener asking for a friendlier message would make.
			_, err := otellixlaravel.Trace(ctx, llm, providers.CallParams{Model: "gpt-4o"})
			if web.StatusOf(err) != http.StatusTooManyRequests {
				t.Errorf("the listener's call returned %v, want user 1's refusal", err)
			}
			return nil
		}),
	}}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))

	a.as(1).Get("/user/fail").AssertOK().AssertSee("called")
	a.as(1).GetJSON("/user/fail").AssertTooManyRequests()

	if n := heard.Load(); n != 1 {
		t.Errorf("the listener heard BudgetExceeded %d times, want once", n)
	}
}

func TestACallWithoutTheApplicationCantDispatchBudgetExceeded(t *testing.T) {
	errs := captureErrors(t)
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_UNATTRIBUTED_LIMIT": limit}))
	options := otellixlaravel.From(a.Context()).Options()
	params := providers.CallParams{Model: "gpt-4o"}

	// context.Background() doesn't carry the application, as in a goroutine
	// of its own.
	_, _ = otellix.Trace(context.Background(), a.llm, params, options...)
	_, err := otellix.Trace(context.Background(), a.llm, params, options...)
	if !errors.As(err, new(*otellix.BudgetExceededError)) {
		t.Fatalf("the second call returned %v, want a refusal", err)
	}

	reported := 0
	for _, err := range errs() {
		if strings.Contains(err, "BudgetExceeded wasn't dispatched") {
			reported++
		}
	}
	if reported != 1 {
		t.Errorf("the error handler got %q, want one error saying BudgetExceeded wasn't dispatched", errs())
	}
}
