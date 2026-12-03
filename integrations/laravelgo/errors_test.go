package laravelgo_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/web"

	"github.com/oluwajubelo1/otellix"
	otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"
	"github.com/oluwajubelo1/otellix/providers"
)

func TestACallOverBudgetAnswersTooManyRequests(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))

	a.as(1).Get("/user/fail").AssertOK().AssertSee("called")

	// An API client gets Laravel's JSON for a 429, which doesn't give away
	// the user's spend or limit.
	res := a.as(1).GetJSON("/user/fail").
		AssertTooManyRequests().
		AssertExactJSON(map[string]any{"message": "Too Many Requests"})
	// The budget is a rolling day's, so the first call's spend stops
	// counting a day after it.
	if seconds, err := strconv.Atoi(res.Header.Get("Retry-After")); err != nil || seconds < 86400-60 || seconds > 86400 {
		t.Errorf("Retry-After is %q, want the seconds until the first call stops counting, about a day", res.Header.Get("Retry-After"))
	}
	if _, ok := errors.AsType[*otellix.BudgetExceededError](res.Cause); !ok {
		t.Errorf("the response was rendered from %v, which doesn't wrap the *otellix.BudgetExceededError", res.Cause)
	}

	// A browser gets Laravel's error page for a 429.
	a.as(1).Get("/user/fail").
		AssertTooManyRequests().
		AssertHeaderPresent("Retry-After").
		AssertSee("Too Many Requests").
		AssertDontSee("budget exceeded")

	// Another user's budget is their own.
	a.as(2).Get("/user/fail").AssertOK().AssertSee("called")

	// A refusal isn't the application's fault, so it isn't reported.
	a.AssertNothingReported()
}

func TestTraceAndTraceStreamReturnARefusalAsTooManyRequests(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))
	ctx := auth.WithUser(a.Context(), &user{ID: 1})
	params := providers.CallParams{Model: "gpt-4o"}

	if _, err := otellixlaravel.Trace(ctx, a.llm, params); err != nil {
		t.Fatalf("the first call failed: %v", err)
	}

	_, err := otellixlaravel.Trace(ctx, a.llm, params)
	assertTooManyRequests(t, "Trace", err)
	if again := otellixlaravel.HTTPError(err); again != err {
		t.Errorf("HTTPError changed Trace's refusal to %v, want it unchanged", again)
	}

	_, err = otellixlaravel.TraceStream(ctx, a.llm, params)
	assertTooManyRequests(t, "TraceStream", err)
}

// assertTooManyRequests fails the test unless err is user 1's budget refusal
// as Laravel's 429 Too Many Requests error.
func assertTooManyRequests(t *testing.T, call string, err error) {
	t.Helper()

	if status := web.StatusOf(err); status != http.StatusTooManyRequests {
		t.Errorf("%s's error renders with status %d, want 429", call, status)
	}
	if exceeded, ok := errors.AsType[*otellix.BudgetExceededError](err); !ok || exceeded.UserID != "1" {
		t.Errorf("%s returned %v, want it to wrap user 1's *otellix.BudgetExceededError", call, err)
	}
	// Logs, and failed jobs, show the budget's details.
	if err == nil || !strings.Contains(err.Error(), "budget exceeded: user=1 ") {
		t.Errorf("%s's error reads %q, want it to include the budget's details", call, err)
	}
}

// summarize is a queued job that makes an LLM call for a user.
type summarize struct {
	UserID int64
}

// jobLLM is the provider summarize calls.
var jobLLM = &providers.MockProvider{ProviderName: "openai", Result: expensive}

func (j summarize) Handle(ctx context.Context) error {
	_, err := otellixlaravel.Trace(auth.WithUser(ctx, &user{ID: j.UserID}), jobLLM, providers.CallParams{Model: "gpt-4o"})
	return err
}

func TestAJobOverBudgetFailsRatherThanWaitingInTheQueue(t *testing.T) {
	a := newApp(t, laravel.Options{Jobs: []any{summarize{}}}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))

	a.Attempt(summarize{UserID: 1}).AssertSucceeded()

	// A rate limit's 429 releases a job until the limit frees up, but a
	// budget could take a month to, so the job fails as it would have.
	res := a.Attempt(summarize{UserID: 1}).AssertFailed()
	if _, ok := errors.AsType[*otellix.BudgetExceededError](res.Err); !ok {
		t.Errorf("the job failed with %v, want the budget's refusal", res.Err)
	}
}

// summarizeLater is summarize, but waits for the user's budget to reset
// rather than failing, as the guide's job does.
type summarizeLater struct {
	UserID int64
}

func (summarizeLater) JobOptions() queue.Options {
	return queue.Options{RetryFor: 48 * time.Hour}
}

func (j summarizeLater) Handle(ctx context.Context) error {
	_, err := otellixlaravel.Trace(auth.WithUser(ctx, &user{ID: j.UserID}), jobLLM, providers.CallParams{Model: "gpt-4o"})
	if exceeded, ok := errors.AsType[*otellix.BudgetExceededError](err); ok {
		return queue.Release(time.Until(exceeded.ResetAt))
	}
	return err
}

func TestAJobCanWaitForItsBudgetToReset(t *testing.T) {
	a := newApp(t, laravel.Options{Jobs: []any{summarizeLater{}}}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": limit}))

	a.Attempt(summarizeLater{UserID: 1}).AssertSucceeded()

	// The budget is a rolling day's, so it resets a day after the first call.
	res := a.Attempt(summarizeLater{UserID: 1}).AssertReleased()
	if res.Delay < 24*time.Hour-time.Minute || res.Delay > 24*time.Hour {
		t.Errorf("the job was released for %s, want until user 1's budget resets, about a day", res.Delay)
	}
}

func TestHTTPErrorTurnsOnlyABudgetsRefusalIntoTooManyRequests(t *testing.T) {
	exceeded := &otellix.BudgetExceededError{UserID: "1", ResetAt: time.Now().Add(time.Hour)}
	chosen := &web.Error{Status: http.StatusPaymentRequired, Err: exceeded}
	other := errors.New("connection refused")

	if err := otellixlaravel.HTTPError(nil); err != nil {
		t.Errorf("HTTPError(nil) = %v, want nil", err)
	}
	if err := otellixlaravel.HTTPError(other); err != other {
		t.Errorf("HTTPError changed an error that isn't a budget's to %v", err)
	}
	if err := otellixlaravel.HTTPError(chosen); err != chosen {
		t.Errorf("HTTPError changed a refusal the code gave a status to %v, want it unchanged", err)
	}

	wrapped := fmt.Errorf("summarizing: %w", exceeded)
	err := otellixlaravel.HTTPError(wrapped)
	httpErr, ok := errors.AsType[*web.Error](err)
	if !ok || httpErr.Status != http.StatusTooManyRequests || !errors.Is(err, wrapped) {
		t.Fatalf("HTTPError returned %#v, want a 429 *web.Error wrapping the refusal", err)
	}
	if httpErr.Message != "" {
		t.Errorf("the 429's message is %q, want none, so visitors see Laravel's", httpErr.Message)
	}
}

func TestRetryAfterIsTheSecondsUntilTheBudgetResets(t *testing.T) {
	for _, tc := range []struct {
		name    string
		resetAt time.Duration
		unknown bool
		want    string
	}{
		{name: "in a minute and a half", resetAt: 90 * time.Second, want: "90"},
		{name: "in part of a second, rounded up", resetAt: 500 * time.Millisecond, want: "1"},
		{name: "already past", resetAt: -time.Minute, want: "1"},
		{name: "unknown", unknown: true, want: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			exceeded := &otellix.BudgetExceededError{UserID: "1"}
			if !tc.unknown {
				exceeded.ResetAt = time.Now().Add(tc.resetAt)
			}

			httpErr, ok := errors.AsType[*web.Error](otellixlaravel.HTTPError(exceeded))
			if !ok {
				t.Fatal("HTTPError didn't return a *web.Error")
			}
			if got := httpErr.Header.Get("Retry-After"); got != tc.want {
				t.Errorf("Retry-After is %q, want %q", got, tc.want)
			}
		})
	}
}
