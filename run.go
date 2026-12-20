package otellix

import (
	"context"
	"fmt"
	"io"
	"math"
	"os"
	"sync"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"

	"github.com/oluwajubelo1/otellix/internal/semconv"
	"github.com/oluwajubelo1/otellix/internal/tracing"
	"github.com/oluwajubelo1/otellix/providers"
)

// Run is one run of an agent: the LLM calls it makes to carry out one task,
// such as answering one question with the help of its tools. Start one with
// StartRun, make the agent's calls with the context it returns, and end it
// with End.
//
// A run puts its calls in one trace, under a span of its own, and adds up
// what they cost. It can also limit them. WithRunLimit caps what its calls
// can cost in all, and WithRunMaxCalls how many calls it can make, so an
// agent stuck in a loop is stopped before it spends more. A call that would
// go over either limit returns a *RunLimitError, and isn't sent.
//
// A run started with the context of another run is a sub-run, such as the
// run of a sub-agent. Its calls count towards its own limits and those of
// every run it is part of.
//
// A Run is safe to use from several goroutines. Its methods can be called on
// a nil *Run, which RunFromContext returns for a context with no run: they
// do nothing, and report no calls, no spend and no limit.
type Run struct {
	id       string
	agent    string
	limit    float64
	maxCalls int
	parent   *Run
	span     trace.Span

	// mu is shared by a run and its sub-runs, so a call is checked and held
	// against all of their limits in one step.
	mu *sync.Mutex

	// The rest is guarded by mu. A run counts its sub-runs' calls too.
	spend float64              // what calls that have finished cost
	held  float64              // the estimates held for calls still running
	holds int                  // calls still running
	calls int                  // calls made, counting those still running
	usage providers.CallResult // the tokens of calls that have finished
	err   *RunLimitError       // the first limit error a call in the run got
	ended bool
}

// RunOption configures a run started with StartRun.
type RunOption func(*Run)

// WithRunID sets the run's ID, such as the ID of the job or the request it
// carries out, so its span can be found by it. Without it, the run gets a
// random ID.
func WithRunID(id string) RunOption {
	return func(r *Run) { r.id = id }
}

// WithRunLimit caps what the run's calls can cost in all, in US dollars,
// its sub-runs' calls included. A call whose estimated cost doesn't fit in
// what's left returns a *RunLimitError and isn't sent, and a stream that
// runs past what's left is cut off. Zero, the default, means no limit.
func WithRunLimit(usd float64) RunOption {
	return func(r *Run) { r.limit = usd }
}

// WithRunMaxCalls caps how many calls the run can make, its sub-runs' calls
// included. The call after the last one allowed returns a *RunLimitError
// and isn't sent. Zero, the default, means no limit.
func WithRunMaxCalls(n int) RunOption {
	return func(r *Run) { r.maxCalls = n }
}

// runKey is the context key of the run that a context's calls are part of.
type runKey struct{}

// StartRun starts a run of the agent named agent, and returns a context
// that carries it. Make the run's calls with that context, or contexts made
// from it, and end the run with End when it's over:
//
//	ctx, run := otellix.StartRun(ctx, "support-agent",
//	    otellix.WithRunLimit(0.50),
//	    otellix.WithRunMaxCalls(20),
//	)
//	defer run.End()
//
// Calls made with Trace, TraceStream or the SDK middleware count towards
// the run. Their spans are children of the run's span, which is named
// "invoke_agent support-agent", as the OpenTelemetry GenAI semantic
// conventions name an agent's run. The run's span records the user and
// project in ctx, if any, and the run's limits, and, when it ends, what its
// calls cost.
//
// If ctx already carries a run, the new run is a sub-run of it.
func StartRun(ctx context.Context, agent string, opts ...RunOption) (context.Context, *Run) {
	r := &Run{agent: agent, parent: RunFromContext(ctx)}
	for _, opt := range opts {
		opt(r)
	}
	if r.id == "" {
		r.id = uuid.NewString()
	}
	if r.parent != nil {
		r.mu = r.parent.mu
	} else {
		r.mu = new(sync.Mutex)
	}

	name := semconv.OperationInvokeAgent
	if agent != "" {
		name += " " + agent
	}
	ctx, r.span = tracing.Tracer(ctx, tracerName).Start(ctx, name,
		trace.WithSpanKind(trace.SpanKindInternal),
		trace.WithAttributes(r.startAttributes(ctx)...),
	)
	return context.WithValue(ctx, runKey{}, r), r
}

// startAttributes returns the attributes a run's span starts with. A run
// has no original llm.* names, so it records the GenAI conventions' names
// and Otellix's otellix.* names in every mode. Only its user and project
// follow the mode, as on the spans of its calls.
func (r *Run) startAttributes(ctx context.Context) []attribute.KeyValue {
	attrs := []attribute.KeyValue{
		attribute.String(semconv.OperationName, semconv.OperationInvokeAgent),
		attribute.String(semconv.RunID, r.id),
	}
	if r.agent != "" {
		attrs = append(attrs, attribute.String(semconv.AgentName, r.agent))
	}
	if r.parent == nil {
		// The conventions set this only on the outermost run, and leave it
		// unset, rather than false, on the others.
		attrs = append(attrs, attribute.Bool(semconv.AgentInvocationRoot, true))
	}
	if r.limit > 0 {
		attrs = append(attrs, attribute.Float64(semconv.RunLimitUSD, r.limit))
	}
	if r.maxCalls > 0 {
		attrs = append(attrs, attribute.Int(semconv.RunMaxCalls, r.maxCalls))
	}
	if user := UserFromContext(ctx); user != "" {
		attrs = append(attrs, semconv.String("llm.user_id", semconv.UserIDOtellix, user)...)
		if semconv.Current().EmitsGenAI() {
			attrs = append(attrs, attribute.String(semconv.UserID, user))
		}
	}
	if project := ProjectFromContext(ctx); project != "" {
		attrs = append(attrs, semconv.String("llm.project_id", semconv.ProjectID, project)...)
	}
	return attrs
}

// RunFromContext returns the run that ctx carries, or nil if it carries
// none. Its methods are safe to call on nil, so code such as a tool can ask
// about the run it's part of without checking.
func RunFromContext(ctx context.Context) *Run {
	r, _ := ctx.Value(runKey{}).(*Run)
	return r
}

// ID returns the run's ID.
func (r *Run) ID() string {
	if r == nil {
		return ""
	}
	return r.id
}

// Agent returns the name of the agent the run is of.
func (r *Run) Agent() string {
	if r == nil {
		return ""
	}
	return r.agent
}

// Spend returns what the run's calls have cost so far, in US dollars, its
// sub-runs' calls included: calls that have returned, and streams that
// have been closed.
func (r *Run) Spend() float64 {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.spend
}

// Calls returns how many calls the run has made, its sub-runs' calls
// included, counting calls still running. A call counts once its limits
// have let it go ahead, whether the provider answers it, the call fails, or
// the request cache answers it. A call that a limit refused doesn't count.
func (r *Run) Calls() int {
	if r == nil {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

// Remaining returns what the run can still spend, in US dollars: what's left
// of its limit after what its calls have cost and the estimates held for
// its calls still running. For a sub-run, it's what's left of its own limit
// or of the limit of a run it is part of, whichever is less. It returns +Inf
// if no limit applies, and can be negative if calls cost more than their
// estimates.
//
// An agent can use it to wrap up before a limit stops it, such as by asking
// the model for its final answer when little is left.
func (r *Run) Remaining() float64 {
	remaining := math.Inf(1)
	if r == nil {
		return remaining
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for run := r; run != nil; run = run.parent {
		if run.limit > 0 {
			remaining = min(remaining, run.limit-run.spend-run.held)
		}
	}
	return remaining
}

// Err returns the *RunLimitError of the first call in the run that a limit
// stopped: the run's own limit, or the limit of a run it is part of. It
// returns nil if no call was stopped.
//
// The call that was stopped returns the error too. Err lets the code that
// started the run find out why it ended, even if the error was lost on the
// way, such as inside an agent framework.
func (r *Run) Err() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err == nil {
		return nil
	}
	return r.err
}

// End ends the run's span, recording on it how many calls the run made,
// what they cost, and the tokens they used, its sub-runs' calls included.
// If a limit stopped one of its calls, the span's status is Error.
//
// Calls made with the run's context after End still count towards its
// limits, so an agent left running can't spend past them, but its span
// doesn't show them. End the run once its calls are done. End can be
// called more than once.
func (r *Run) End() {
	if r == nil {
		return
	}
	r.mu.Lock()
	if r.ended {
		r.mu.Unlock()
		return
	}
	r.ended = true
	spend, calls, usage, err := r.spend, r.calls, r.usage, r.err
	r.mu.Unlock()

	// The conventions' input tokens include cached tokens, as on the spans
	// of the run's calls.
	r.span.SetAttributes(
		attribute.Int(semconv.RunCalls, calls),
		attribute.Float64(semconv.CostUSD, spend),
		attribute.Int64(semconv.UsageInputTokens, usage.InputTokens+usage.CacheReadTokens+usage.CacheWriteTokens),
		attribute.Int64(semconv.UsageOutputTokens, usage.OutputTokens),
	)
	if err != nil {
		r.span.SetAttributes(attribute.String(semconv.ErrorType, semconv.ErrorTypeRunLimit))
		r.span.SetStatus(codes.Error, err.Error())
	}
	r.span.End()

	if devRunPrinter != nil {
		devRunPrinter(r, spend, calls, err)
	}
}

// RunLimitError is returned by a call that would take its run over one of
// the run's limits, or over a limit of a run it is part of. A refused call
// isn't sent. Recv returns it when a stream runs past what its run can
// cover: the stream is cut off, and the event that went over is returned
// with the error.
type RunLimitError struct {
	// Agent and RunID name the run whose limit was reached. For a call in a
	// sub-run, it can be a run the sub-run is part of.
	Agent string
	RunID string

	// MaxCallsReached is true if the run had made all the calls it's
	// allowed. Otherwise, the call needed more than what was left of the
	// run's cost limit.
	MaxCallsReached bool

	// CurrentSpend is what the run's calls had cost, in US dollars,
	// including the estimates held for its calls still running, and Limit
	// is its cost limit, or 0 if it has none.
	CurrentSpend float64
	Limit        float64

	// Estimate is what the call needed to hold against the run's limit: its
	// estimated cost or, for a stream cut off part way, what the stream had
	// cost beyond what it held.
	Estimate float64

	// Calls is how many calls the run had made, and MaxCalls is its limit
	// on calls, or 0 if it has none.
	Calls    int
	MaxCalls int
}

func (e *RunLimitError) Error() string {
	return "otellix: " + e.reason()
}

// reason describes the limit that was reached.
func (e *RunLimitError) reason() string {
	run := "run " + e.RunID
	if e.Agent != "" {
		run = fmt.Sprintf("run %s of agent %q", e.RunID, e.Agent)
	}
	if e.MaxCallsReached {
		return fmt.Sprintf("%s has made %d calls, all it's allowed", run, e.Calls)
	}
	d := usdDecimals(e.CurrentSpend, e.Limit, e.Estimate)
	return fmt.Sprintf("%s has spent $%.*f of its $%.*f limit, which leaves too little for $%.*f more",
		run, d, e.CurrentSpend, d, e.Limit, d, e.Estimate)
}

// usdDecimals returns how many decimal places to show amounts in US dollars
// with, so that each one above zero has at least two significant digits:
// four, or more for amounts under a tenth of a cent, up to eight. A stream
// cut off near its limit needs only a fraction of a cent more, which four
// places would show as $0.0000. The amounts of one message share a number
// of places, so they can be compared.
func usdDecimals(amounts ...float64) int {
	decimals := 4
	for _, amount := range amounts {
		// Rounded to decimals places, amount must come to at least 10 of
		// the last place, such as $0.0036 at four.
		for amount > 0 && decimals < 8 && math.Round(amount*math.Pow10(decimals)) < 10 {
			decimals++
		}
	}
	return decimals
}

// check returns the error for a call that needs amount more held, and is a
// new call if newCall, if it doesn't fit within the run's limits. Callers
// must hold r.mu.
func (r *Run) check(amount float64, newCall bool) *RunLimitError {
	callsOver := newCall && r.maxCalls > 0 && r.calls >= r.maxCalls
	if !callsOver && (r.limit <= 0 || r.spend+r.held+amount <= r.limit) {
		return nil
	}
	return &RunLimitError{
		Agent:           r.agent,
		RunID:           r.id,
		MaxCallsReached: callsOver,
		CurrentSpend:    r.spend + r.held,
		Limit:           r.limit,
		Estimate:        amount,
		Calls:           r.calls,
		MaxCalls:        r.maxCalls,
	}
}

// stop records err, which limited's limit stopped a call of r with, on r
// and every run from r up to limited, and returns their spans. Callers must
// hold r.mu.
func (r *Run) stop(limited *Run, err *RunLimitError) []trace.Span {
	var spans []trace.Span
	for run := r; run != nil; run = run.parent {
		if run.err == nil {
			run.err = err
		}
		spans = append(spans, run.span)
		if run == limited {
			break
		}
	}
	return spans
}

// recordStop adds err to the spans of the runs it stopped.
func recordStop(spans []trace.Span, err *RunLimitError) {
	for _, span := range spans {
		span.RecordError(err)
	}
}

// runHold is a call's hold on the limits of its run, and of every run that
// run is part of: the call itself, and its estimated cost until it's known.
// It works as a Reservation does for budgets, so calls made at the same
// time can't all fit within a limit that has room for only some of them.
// Its fields are guarded by its run's mu.
type runHold struct {
	run      *Run
	amount   float64 // the cost held against each run
	made     bool    // the call went ahead, so it stays counted
	released bool
}

// reserve holds a call with an estimated cost of estimate against r's
// limits and those of every run r is part of, if it fits within all of
// them. Otherwise it holds nothing, and returns the error for the run whose
// limit it doesn't fit. On a nil run, it holds nothing and returns nil.
func (r *Run) reserve(estimate float64) (*runHold, error) {
	if r == nil {
		return nil, nil
	}
	r.mu.Lock()
	for run := r; run != nil; run = run.parent {
		if err := run.check(estimate, true); err != nil {
			spans := r.stop(run, err)
			r.mu.Unlock()
			recordStop(spans, err)
			return nil, err
		}
	}
	for run := r; run != nil; run = run.parent {
		run.calls++
		run.holds++
		run.held += estimate
	}
	r.mu.Unlock()
	return &runHold{run: r, amount: estimate}, nil
}

// commit marks the call as made: it passed every check, so it counts as one
// of its runs' calls, whatever happens to it next.
func (h *runHold) commit() {
	if h == nil {
		return
	}
	h.run.mu.Lock()
	h.made = true
	h.run.mu.Unlock()
}

// cover makes sure cost, what a stream has cost so far, is held against its
// runs, holding the rest when it has grown past what's held. It returns the
// error for the run whose limit can't cover it.
func (h *runHold) cover(cost float64) error {
	if h == nil {
		return nil
	}
	r := h.run
	r.mu.Lock()
	need := cost - h.amount
	if need <= 0 || h.released {
		r.mu.Unlock()
		return nil
	}
	for run := r; run != nil; run = run.parent {
		if err := run.check(need, false); err != nil {
			spans := r.stop(run, err)
			r.mu.Unlock()
			recordStop(spans, err)
			return err
		}
	}
	for run := r; run != nil; run = run.parent {
		run.held += need
	}
	h.amount += need
	r.mu.Unlock()
	return nil
}

// charge adds what a call used and cost to its runs.
func (h *runHold) charge(usage providers.CallResult, cost float64) {
	if h == nil {
		return
	}
	h.run.mu.Lock()
	defer h.run.mu.Unlock()
	for run := h.run; run != nil; run = run.parent {
		run.spend += cost
		run.usage.InputTokens += usage.InputTokens
		run.usage.OutputTokens += usage.OutputTokens
		run.usage.CacheReadTokens += usage.CacheReadTokens
		run.usage.CacheWriteTokens += usage.CacheWriteTokens
	}
}

// release drops the call's hold on its runs. A call that didn't go ahead,
// such as one a budget refused, gives its place among the runs' calls back.
// Charge a call's cost before releasing its hold, so the cost is never
// briefly uncounted. It is safe to call more than once.
func (h *runHold) release() {
	if h == nil {
		return
	}
	h.run.mu.Lock()
	defer h.run.mu.Unlock()
	if h.released {
		return
	}
	h.released = true
	for run := h.run; run != nil; run = run.parent {
		run.holds--
		run.held -= h.amount
		if run.holds == 0 {
			run.held = 0 // drop what rounding left over
		}
		if !h.made {
			run.calls--
		}
	}
}

// devRunPrinter is the dev printer's callback for a run that has ended. Set
// by RegisterDevPrinter.
var devRunPrinter func(r *Run, spend float64, calls int, err *RunLimitError)

// label returns the name the dev printer gives the run: its agent's name,
// or its ID if it has none.
func (r *Run) label() string {
	if r.agent != "" {
		return r.agent
	}
	return r.id
}

// printRun prints a summary of a run that has ended to stdout.
func printRun(r *Run, spend float64, calls int, err *RunLimitError) {
	writeRun(os.Stdout, r, spend, calls, err)
}

// writeRun writes a summary of a run that has ended to w.
func writeRun(w io.Writer, r *Run, spend float64, calls int, err *RunLimitError) {
	_, _ = fmt.Fprintf(w, "[otellix] run %s ended | calls: %d", r.label(), calls)
	if r.maxCalls > 0 {
		_, _ = fmt.Fprintf(w, " of %d", r.maxCalls)
	}
	_, _ = fmt.Fprintf(w, " | cost: $%.6f", spend)
	if r.limit > 0 {
		_, _ = fmt.Fprintf(w, " of $%.4f", r.limit)
	}
	_, _ = fmt.Fprintln(w)
	if err != nil {
		_, _ = fmt.Fprintf(w, "          stopped: %s\n", err.reason())
	}
	_, _ = fmt.Fprintln(w)
}
