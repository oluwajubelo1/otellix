package laravelgo

import (
	"context"
	"errors"

	laravel "go.laravel.com"
	"go.laravel.com/event"
	"go.opentelemetry.io/otel"

	"github.com/oluwajubelo1/otellix"
)

// BudgetExceeded is the event that the package dispatches, with Laravel's
// event.Dispatch, each time a call goes over a budget. That's when a call
// is refused, when it runs anyway with OTELLIX_BUDGET_ACTION=notify, when it
// switches to the fallback model with downgrade, and when a budget cuts a
// stream off part way. Calls through Otellix's SDK middleware dispatch it
// too. Action says which of these happened.
//
// Listen for it as for any event, such as in listeners.All:
//
//	func WarnAboutBudget(ctx context.Context, e otellixlaravel.BudgetExceeded) error {
//		// Tell user e.UserID that their budget resets at e.ResetAt...
//	}
//
//	var All = []laravel.Listener{
//		laravel.Listen(WarnAboutBudget),
//	}
//
// The package dispatches it with the call's context, before the call
// returns, so a listener that does slow work, such as sending an email,
// belongs on the queue, with laravel.ListenQueued. A listener's error is
// reported, and doesn't change the call's outcome. Calls that a listener
// makes with its context don't dispatch the event again, so a listener
// can't set off an endless chain of events by making an LLM call charged to
// the same budget.
//
// It's otellix.BudgetExceeded, which Otellix passes to
// BudgetConfig.OnExceeded.
type BudgetExceeded = otellix.BudgetExceeded

// errEventWithoutApplication is the error of a call over a budget whose
// context doesn't carry the application, so the package couldn't dispatch
// BudgetExceeded.
var errEventWithoutApplication = errors.New("otellix: a call went over a budget, but its context doesn't carry the Laravel application, so BudgetExceeded wasn't dispatched; make the call with a request, or a job's or command's context, such as one from otellixlaravel.Context")

// dispatchExceeded dispatches BudgetExceeded for a call that went over a
// budget, with the call's context. It's the budget's OnExceeded, so Otellix
// doesn't call it for calls that its listeners make.
func dispatchExceeded(ctx context.Context, exceeded otellix.BudgetExceeded) {
	if !hasApplication(ctx) {
		otel.Handle(errEventWithoutApplication)
		return
	}

	if err := event.Dispatch(ctx, exceeded); err != nil {
		laravel.Report(ctx, err)
	}
}

// hasApplication reports whether ctx carries the application, which
// event.Dispatch needs, rather than panicking as event.Dispatch would.
func hasApplication(ctx context.Context) (ok bool) {
	defer func() {
		if recover() != nil {
			ok = false
		}
	}()
	From(ctx)

	return true
}
