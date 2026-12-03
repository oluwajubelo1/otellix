package laravelgo

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"go.laravel.com/web"

	"github.com/oluwajubelo1/otellix"
)

// HTTPError returns err as Laravel's 429 Too Many Requests error if a budget
// refused the call, and err unchanged otherwise. Trace and TraceStream already
// return a refusal this way. Use HTTPError for a refusal that comes another
// way: from Recv, when a budget cuts a stream off part way, or from an SDK
// call through Otellix's SDK middleware:
//
//	completion, err := client.Chat.Completions.New(otellixlaravel.Context(r), params)
//	if err != nil {
//		return web.Fail(otellixlaravel.HTTPError(err))
//	}
//
// The result is a *web.Error with status 429 and a Retry-After header with the
// seconds until the budget resets. web.Fail renders it as Laravel renders any
// 429, without reporting it: {"message": "Too Many Requests"} for a request
// that expects JSON, and otherwise the application's errors/429.html view or
// Laravel's error page. Neither shows the user, project, spend or limit.
//
// It wraps err, so errors.As still finds the *otellix.BudgetExceededError,
// and its Error method includes err's, so a failed job still shows the
// budget's details. A queued job that returns it fails, as it would with err,
// rather than waiting on the queue as a rate limit's refusal does, since a
// monthly budget could take weeks to reset. As with any 4xx error, Laravel
// doesn't report the failure.
func HTTPError(err error) error {
	exceeded, ok := errors.AsType[*otellix.BudgetExceededError](err)
	if !ok {
		return err
	}
	if _, ok := errors.AsType[statusError](err); ok {
		return err // something already chose its status, such as Trace
	}

	return &web.Error{Status: http.StatusTooManyRequests, Header: retryAfter(exceeded.ResetAt), Err: err}
}

// statusError is an error that chose its HTTP status, as *web.Error does.
// Laravel answers with the status of the first one in an error's chain.
type statusError interface {
	error
	StatusCode() int
}

// retryAfter returns a Retry-After header with the seconds until resetAt,
// rounded up and at least 1, as Laravel's rate limits give it, or nil if
// resetAt is unknown.
func retryAfter(resetAt time.Time) http.Header {
	if resetAt.IsZero() {
		return nil
	}
	seconds := max((time.Until(resetAt)+time.Second-1)/time.Second, 1)

	return http.Header{"Retry-After": {strconv.FormatInt(int64(seconds), 10)}}
}
