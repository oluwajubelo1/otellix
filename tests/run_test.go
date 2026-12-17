package tests

import (
	"context"
	"errors"
	"io"
	"math"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"
	"go.opentelemetry.io/otel/trace"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
)

// tenthOfACent is a call that costs $0.001: 100 output tokens of gpt-4o.
// Its prompt is empty and MaxTokens caps its estimated output at 100, so
// it's estimated at $0.001 too.
var tenthOfACent = providers.CallParams{Model: "gpt-4o", MaxTokens: 100}

// tenthOfACentModel answers every call with 100 output tokens of gpt-4o.
func tenthOfACentModel() *providers.MockProvider {
	return &providers.MockProvider{ProviderName: "openai", Result: providers.CallResult{OutputTokens: 100}}
}

// near reports whether got is within a rounding error of want.
func near(got, want float64) bool {
	return math.Abs(got-want) < 1e-12
}

// runLimitError returns err as a *RunLimitError, failing the test if it
// isn't one.
func runLimitError(t *testing.T, err error) *otellix.RunLimitError {
	t.Helper()
	var limited *otellix.RunLimitError
	if !errors.As(err, &limited) {
		t.Fatalf("got %v, want a *otellix.RunLimitError", err)
	}
	return limited
}

func TestRunAddsUpItsCalls(t *testing.T) {
	ctx, run := otellix.StartRun(context.Background(), "researcher")
	defer run.End()
	model := tenthOfACentModel()

	for range 3 {
		if _, err := otellix.Trace(ctx, model, tenthOfACent); err != nil {
			t.Fatal(err)
		}
	}
	// The mock's stream ends with the call's usage, 100 output tokens.
	stream, err := otellix.TraceStream(ctx, model, tenthOfACent)
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := stream.Recv(); err != nil {
			if !errors.Is(err, io.EOF) {
				t.Fatal(err)
			}
			break
		}
	}

	if got := run.Calls(); got != 4 {
		t.Errorf("Calls() = %d, want 4", got)
	}
	if got := run.Spend(); !near(got, 0.004) {
		t.Errorf("Spend() = $%v, want $0.004", got)
	}
	if got := run.Remaining(); !math.IsInf(got, 1) {
		t.Errorf("Remaining() = %v with no limit, want +Inf", got)
	}
	if run.Agent() != "researcher" || run.ID() == "" {
		t.Errorf("Agent() = %q and ID() = %q, want researcher and a random ID", run.Agent(), run.ID())
	}
}

func TestRunLimitRefusesTheCallThatDoesNotFit(t *testing.T) {
	ctx, run := otellix.StartRun(context.Background(), "researcher", otellix.WithRunLimit(0.0025))
	defer run.End()
	model := tenthOfACentModel()

	// No budget config: the run's limit applies on its own.
	for range 2 {
		if _, err := otellix.Trace(ctx, model, tenthOfACent); err != nil {
			t.Fatal(err)
		}
	}
	_, err := otellix.Trace(ctx, model, tenthOfACent)

	limited := runLimitError(t, err)
	if model.CallCount != 2 {
		t.Errorf("the provider was called %d times, want 2: the refused call mustn't be sent", model.CallCount)
	}
	if limited.Agent != "researcher" || limited.RunID != run.ID() || limited.MaxCallsReached ||
		!near(limited.CurrentSpend, 0.002) || limited.Limit != 0.0025 || !near(limited.Estimate, 0.001) ||
		limited.Calls != 2 || limited.MaxCalls != 0 {
		t.Errorf("got %+v, want researcher's run at $0.002 of its $0.0025 limit, refusing a $0.001 call", limited)
	}
	if !strings.Contains(err.Error(), `agent "researcher"`) || !strings.Contains(err.Error(), "$0.0025 limit") {
		t.Errorf("the error says %q, want the agent and its limit", err)
	}
	if run.Calls() != 2 {
		t.Errorf("Calls() = %d, want 2: a refused call doesn't count", run.Calls())
	}
	if !errors.Is(run.Err(), limited) {
		t.Errorf("Err() = %v, want the refusal", run.Err())
	}
	if got := run.Remaining(); !near(got, 0.0005) {
		t.Errorf("Remaining() = $%v, want $0.0005", got)
	}
}

func TestRunMaxCallsRefusesTheCallAfterTheLast(t *testing.T) {
	ctx, run := otellix.StartRun(context.Background(), "looper", otellix.WithRunMaxCalls(3))
	defer run.End()
	model := tenthOfACentModel()

	for range 3 {
		if _, err := otellix.Trace(ctx, model, tenthOfACent); err != nil {
			t.Fatal(err)
		}
	}
	_, err := otellix.Trace(ctx, model, tenthOfACent)

	limited := runLimitError(t, err)
	if !limited.MaxCallsReached || limited.Calls != 3 || limited.MaxCalls != 3 {
		t.Errorf("got %+v, want the run's 3 calls, all it's allowed", limited)
	}
	if !strings.Contains(err.Error(), "has made 3 calls") {
		t.Errorf("the error says %q, want the calls it made", err)
	}
	if model.CallCount != 3 {
		t.Errorf("the provider was called %d times, want 3", model.CallCount)
	}

	// A stream is a call too.
	if _, err := otellix.TraceStream(ctx, model, tenthOfACent); !runLimitError(t, err).MaxCallsReached {
		t.Errorf("a stream after the last call got %v, want the call limit", err)
	}
	if model.CallCount != 3 {
		t.Errorf("the provider was called %d times, want 3", model.CallCount)
	}
}

func TestCallsABudgetRefusesDoNotCountTowardsTheRun(t *testing.T) {
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	store.AddSpend(context.Background(), "user:broke", 1.00)
	budget := &otellix.BudgetConfig{PerUserLimit: 0.0015, FallbackAction: otellix.FallbackBlock, Store: store}

	ctx, run := otellix.StartRun(context.Background(), "helper", otellix.WithRunMaxCalls(1))
	defer run.End()
	model := tenthOfACentModel()

	_, err := otellix.Trace(ctx, model, tenthOfACent, otellix.WithUserID("broke"), otellix.WithBudgetConfig(budget))
	var refusal *otellix.BudgetExceededError
	if !errors.As(err, &refusal) {
		t.Fatalf("broke's call got %v, want a budget refusal", err)
	}
	if run.Calls() != 0 {
		t.Errorf("Calls() = %d after a refused call, want 0", run.Calls())
	}

	// The refused call gave its place back, so the run's one call is left.
	if _, err := otellix.Trace(ctx, model, tenthOfACent, otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget)); err != nil {
		t.Fatalf("ada's call failed: %v", err)
	}
	if run.Calls() != 1 || !near(run.Spend(), 0.001) {
		t.Errorf("Calls() = %d and Spend() = $%v, want 1 call and $0.001", run.Calls(), run.Spend())
	}
	// Her spend counts towards her budget as usual.
	if got := store.GetSpend(context.Background(), "user:ada"); !near(got, 0.001) {
		t.Errorf("ada has spent $%v, want $0.001", got)
	}
}

func TestBudgetsStillApplyToCallsInARun(t *testing.T) {
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	store.AddSpend(context.Background(), "user:broke", 1.00)
	budget := &otellix.BudgetConfig{PerUserLimit: 0.0015, FallbackAction: otellix.FallbackBlock, Store: store}

	// The run could pay for the call, but the user's budget can't.
	ctx, run := otellix.StartRun(context.Background(), "helper", otellix.WithRunLimit(10))
	defer run.End()
	model := tenthOfACentModel()

	_, err := otellix.Trace(ctx, model, tenthOfACent, otellix.WithUserID("broke"), otellix.WithBudgetConfig(budget))
	var refusal *otellix.BudgetExceededError
	if !errors.As(err, &refusal) {
		t.Fatalf("got %v, want the user's budget to refuse the call", err)
	}
	if run.Err() != nil {
		t.Errorf("Err() = %v, want nil: the run's own limits weren't reached", run.Err())
	}
	if model.CallCount != 0 {
		t.Errorf("the provider was called %d times, want none", model.CallCount)
	}
}

func TestConcurrentCallsInARunCannotOvershootItsLimit(t *testing.T) {
	// The limit has room for 10 of the $0.001 calls.
	ctx, run := otellix.StartRun(context.Background(), "swarm", otellix.WithRunLimit(0.0105))
	defer run.End()
	model := &delayedProvider{MockProvider: *tenthOfACentModel(), delay: 50 * time.Millisecond}

	const callers = 50
	var wg sync.WaitGroup
	var mu sync.Mutex
	var allowed, refused int
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := otellix.Trace(ctx, model, tenthOfACent)
			var limited *otellix.RunLimitError
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				allowed++
			case errors.As(err, &limited):
				refused++
			default:
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()

	if allowed != 10 || refused != callers-10 {
		t.Errorf("%d calls allowed and %d refused, want 10 and %d", allowed, refused, callers-10)
	}
	if got := run.Spend(); got > 0.0105 {
		t.Errorf("the run spent $%v, over its $0.0105 limit", got)
	}
	if run.Calls() != 10 {
		t.Errorf("Calls() = %d, want 10", run.Calls())
	}
}

func TestSubRunsCountTowardsTheRunsTheyArePartOf(t *testing.T) {
	ctx, planner := otellix.StartRun(context.Background(), "planner", otellix.WithRunLimit(0.0035))
	defer planner.End()
	model := tenthOfACentModel()

	call := func(ctx context.Context) error {
		_, err := otellix.Trace(ctx, model, tenthOfACent)
		return err
	}
	if err := call(ctx); err != nil {
		t.Fatal(err)
	}

	// A sub-run's calls count towards its own limit and the planner's.
	researchCtx, researcher := otellix.StartRun(ctx, "researcher", otellix.WithRunLimit(0.0015))
	if err := call(researchCtx); err != nil {
		t.Fatal(err)
	}
	if got := researcher.Remaining(); !near(got, 0.0005) {
		t.Errorf("the researcher's Remaining() = $%v, want $0.0005, what's left of its own limit", got)
	}
	if got := planner.Remaining(); !near(got, 0.0015) {
		t.Errorf("the planner's Remaining() = $%v, want $0.0015", got)
	}

	// The researcher's own limit stops it, but not the planner.
	limited := runLimitError(t, call(researchCtx))
	if limited.Agent != "researcher" || limited.RunID != researcher.ID() {
		t.Errorf("got %+v, want the researcher's limit", limited)
	}
	researcher.End()
	if researcher.Err() == nil || planner.Err() != nil {
		t.Errorf("Err() = %v for the researcher and %v for the planner, want the refusal and nil", researcher.Err(), planner.Err())
	}
	if err := call(ctx); err != nil {
		t.Fatalf("the planner's own call failed: %v", err)
	}

	// The planner has $0.0005 left, which its sub-runs share.
	writeCtx, writer := otellix.StartRun(ctx, "writer")
	defer writer.End()
	if got := writer.Remaining(); !near(got, 0.0005) {
		t.Errorf("the writer's Remaining() = $%v, want $0.0005, what's left of the planner's limit", got)
	}
	limited = runLimitError(t, call(writeCtx))
	if limited.Agent != "planner" || limited.RunID != planner.ID() {
		t.Errorf("got %+v, want the planner's limit", limited)
	}
	if !errors.Is(writer.Err(), limited) || !errors.Is(planner.Err(), limited) {
		t.Errorf("Err() = %v for the writer and %v for the planner, want the refusal for both", writer.Err(), planner.Err())
	}

	if planner.Calls() != 3 || researcher.Calls() != 1 || writer.Calls() != 0 {
		t.Errorf("Calls() = %d, %d and %d, want 3 for the planner, 1 for the researcher and 0 for the writer",
			planner.Calls(), researcher.Calls(), writer.Calls())
	}
	if !near(planner.Spend(), 0.003) || !near(researcher.Spend(), 0.001) {
		t.Errorf("Spend() = $%v and $%v, want $0.003 for the planner and $0.001 for the researcher", planner.Spend(), researcher.Spend())
	}
}

func TestRunLimitCutsOffAStream(t *testing.T) {
	spans := recordSpans(t)

	// The stream's estimate, 20 output tokens of gpt-4o, is $0.0002, and
	// the run has $0.00025. Each event brings 10 tokens, $0.0001.
	ctx, run := otellix.StartRun(context.Background(), "writer", otellix.WithRunLimit(0.00025))
	defer run.End()
	model := &tokenStreamProvider{events: 5, tokensPerEvent: 10}

	stream, err := otellix.TraceStream(ctx, model, providers.CallParams{Model: "gpt-4o", MaxTokens: 20})
	if err != nil {
		t.Fatal(err)
	}
	var tokens int
	for {
		_, err = stream.Recv()
		if err != nil {
			break
		}
		tokens++
	}

	limited := runLimitError(t, err)
	if tokens != 2 {
		t.Errorf("the stream sent %d tokens before it was cut off, want 2", tokens)
	}
	if limited.MaxCallsReached || !near(limited.Estimate, 0.0001) {
		t.Errorf("got %+v, want the cost limit, and the $0.0001 the stream needed", limited)
	}
	// The stream is charged for the 30 tokens it received.
	if got := run.Spend(); !near(got, 0.0003) {
		t.Errorf("Spend() = $%v, want $0.0003", got)
	}
	if !errors.Is(run.Err(), limited) {
		t.Errorf("Err() = %v, want the cutoff", run.Err())
	}

	call := spanNamed(t, spans, "llm.call.stream")
	if !hasEvent(call, "budget.aborted") {
		t.Errorf("the stream's span has events %v, want budget.aborted", call.Events())
	}
}

func TestRunSpanHoldsItsCalls(t *testing.T) {
	spans := recordSpans(t)

	ctx := otellix.ContextWithProject(otellix.ContextWithUser(context.Background(), "ada"), "apollo")
	ctx, run := otellix.StartRun(ctx, "support-agent",
		otellix.WithRunID("job-42"), otellix.WithRunLimit(0.0015), otellix.WithRunMaxCalls(5))
	model := tenthOfACentModel()
	if _, err := otellix.Trace(ctx, model, tenthOfACent); err != nil {
		t.Fatal(err)
	}
	_, err := otellix.Trace(ctx, model, tenthOfACent) // over the limit
	if limited := runLimitError(t, err); limited.RunID != "job-42" {
		t.Errorf("got %+v, want run job-42's limit", limited)
	}
	run.End()
	run.End() // a second End does nothing

	runSpan := spanNamed(t, spans, "invoke_agent support-agent")
	call := spanNamed(t, spans, "llm.call")
	if runSpan.SpanKind() != trace.SpanKindInternal {
		t.Errorf("the run's span is a %v span, want internal", runSpan.SpanKind())
	}
	if call.Parent().SpanID() != runSpan.SpanContext().SpanID() || call.SpanContext().TraceID() != runSpan.SpanContext().TraceID() {
		t.Error("the call's span isn't a child of the run's span")
	}
	if n := len(spans.Ended()); n != 2 {
		t.Errorf("%d spans recorded, want 2: the refused call has none", n)
	}

	wantAttrs(t, attrsOf(runSpan), map[string]string{
		"gen_ai.operation.name":        "invoke_agent",
		"gen_ai.agent.name":            "support-agent",
		"gen_ai.agent.invocation.root": "true",
		"otellix.run.id":               "job-42",
		"otellix.run.limit.usd":        "0.0015",
		"otellix.run.max_calls":        "5",
		"otellix.run.calls":            "1",
		"otellix.cost.usd":             "0.001",
		"gen_ai.usage.input_tokens":    "0",
		"gen_ai.usage.output_tokens":   "100",
		"error.type":                   "run_limit",
		"llm.user_id":                  "ada",
		"otellix.user.id":              "ada",
		"user.id":                      "ada",
		"llm.project_id":               "apollo",
		"otellix.project.id":           "apollo",
	})
	if runSpan.Status().Code != codes.Error || !strings.Contains(runSpan.Status().Description, "$0.0015 limit") {
		t.Errorf("the run's span has status %+v, want an error describing the limit", runSpan.Status())
	}
	if !hasEvent(runSpan, "exception") {
		t.Errorf("the run's span has events %v, want the refusal as an exception", runSpan.Events())
	}
}

func TestRunSpanWithinAnotherRun(t *testing.T) {
	spans := recordSpans(t)

	ctx, planner := otellix.StartRun(context.Background(), "planner")
	_, researcher := otellix.StartRun(ctx, "researcher")
	researcher.End()
	planner.End()

	parent := spanNamed(t, spans, "invoke_agent planner")
	child := spanNamed(t, spans, "invoke_agent researcher")
	if child.Parent().SpanID() != parent.SpanContext().SpanID() {
		t.Error("the sub-run's span isn't a child of its run's span")
	}
	if _, ok := attrsOf(child)["gen_ai.agent.invocation.root"]; ok {
		t.Error("a sub-run's span has gen_ai.agent.invocation.root, which the conventions leave unset on nested runs")
	}
	if child.Status().Code != codes.Unset {
		t.Errorf("a run no limit stopped has status %+v, want it unset", child.Status())
	}
}

func TestRunSpanNamesInEachMode(t *testing.T) {
	for _, tc := range []struct {
		mode    otellix.SemanticConventions
		want    []string
		notWant []string
	}{
		{otellix.SemConvLegacy, []string{"llm.user_id", "gen_ai.agent.name", "otellix.cost.usd"}, []string{"otellix.user.id", "user.id"}},
		{otellix.SemConvGenAI, []string{"otellix.user.id", "user.id", "gen_ai.agent.name", "otellix.cost.usd"}, []string{"llm.user_id"}},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			useSemConv(t, tc.mode)
			spans := recordSpans(t)

			_, run := otellix.StartRun(otellix.ContextWithUser(context.Background(), "ada"), "support-agent")
			run.End()

			// A run's span has no original name, so it has the conventions'
			// in every mode.
			attrs := attrsOf(spanNamed(t, spans, "invoke_agent support-agent"))
			for _, key := range tc.want {
				if _, ok := attrs[key]; !ok {
					t.Errorf("the run's span has no %s", key)
				}
			}
			for _, key := range tc.notWant {
				if _, ok := attrs[key]; ok {
					t.Errorf("the run's span has %s", key)
				}
			}
		})
	}
}

func TestCachedAnswersCountAsRunCalls(t *testing.T) {
	ctx, run := otellix.StartRun(context.Background(), "repeater", otellix.WithRunMaxCalls(2))
	defer run.End()
	model := tenthOfACentModel()
	cache := otellix.WithRequestCache(&otellix.CacheConfig{TTL: time.Minute})

	for range 2 {
		if _, err := otellix.Trace(ctx, model, tenthOfACent, cache); err != nil {
			t.Fatal(err)
		}
	}
	if model.CallCount != 1 {
		t.Fatalf("the provider was called %d times, want once: the second answer comes from the cache", model.CallCount)
	}
	if run.Calls() != 2 || !near(run.Spend(), 0.001) {
		t.Errorf("Calls() = %d and Spend() = $%v, want 2 calls and $0.001: a cached answer costs nothing", run.Calls(), run.Spend())
	}

	// A loop answered from the cache still reaches the run's call limit.
	_, err := otellix.Trace(ctx, model, tenthOfACent, cache)
	if !runLimitError(t, err).MaxCallsReached {
		t.Errorf("got %v, want the call limit", err)
	}
}

func TestRunLimitsStillApplyAfterEnd(t *testing.T) {
	ctx, run := otellix.StartRun(context.Background(), "leaky", otellix.WithRunMaxCalls(1))
	model := tenthOfACentModel()
	if _, err := otellix.Trace(ctx, model, tenthOfACent); err != nil {
		t.Fatal(err)
	}
	run.End()

	// A goroutine still using the run's context can't go past its limits.
	_, err := otellix.Trace(ctx, model, tenthOfACent)
	if !runLimitError(t, err).MaxCallsReached {
		t.Errorf("got %v, want the call limit", err)
	}
	if model.CallCount != 1 {
		t.Errorf("the provider was called %d times, want once", model.CallCount)
	}
}

func TestNoRun(t *testing.T) {
	run := otellix.RunFromContext(context.Background())
	if run != nil {
		t.Fatalf("RunFromContext found %v in an empty context", run)
	}
	// Every method is safe on a nil run.
	run.End()
	if run.ID() != "" || run.Agent() != "" || run.Spend() != 0 || run.Calls() != 0 ||
		!math.IsInf(run.Remaining(), 1) || run.Err() != nil {
		t.Error("a nil run reported calls, spend, a limit or an error")
	}

	ctx, started := otellix.StartRun(context.Background(), "")
	defer started.End()
	if otellix.RunFromContext(ctx) != started {
		t.Error("RunFromContext didn't find the run in its context")
	}
}

func TestRunLimitsCallsMadeThroughTheSDKMiddleware(t *testing.T) {
	srv, hits := fakeAPI(t, http.StatusOK, "application/json", `{}`)
	client := openAIClient(srv)

	// The call is estimated at about $0.005, more than the run's limit.
	ctx, run := otellix.StartRun(context.Background(), "sdk-agent", otellix.WithRunLimit(0.001))
	defer run.End()

	start := time.Now()
	_, err := client.Chat.Completions.New(ctx, chatParams)
	if limited := runLimitError(t, err); limited.Agent != "sdk-agent" {
		t.Errorf("got %+v, want sdk-agent's limit", limited)
	}
	if hits.Load() != 0 {
		t.Errorf("a refused call was sent: %d requests", hits.Load())
	}
	if elapsed := time.Since(start); elapsed > 300*time.Millisecond {
		t.Errorf("a refused call shouldn't be retried, took %v", elapsed)
	}
}

// TestRunLimitCutsOffAStreamMadeThroughTheSDKMiddleware checks that a run's
// limit cuts off a stream made with an SDK as a budget does: the SDK stream
// stops part way, and its Err returns the run's error.
func TestRunLimitCutsOffAStreamMadeThroughTheSDKMiddleware(t *testing.T) {
	chunk := `data: {"id":"c1","object":"chat.completion.chunk","model":"gpt-4o","choices":[{"index":0,"delta":{"content":"` + strings.Repeat("a", 40) + `"}}]}`
	events := make([]string, 0, 21)
	for range 20 {
		events = append(events, chunk)
	}
	srv, _ := fakeAPI(t, http.StatusOK, "text/event-stream", sse(append(events, `data: [DONE]`)...))

	// The budget has room for the whole stream, and only makes the stream's
	// estimate small. Each chunk is about 10 output tokens, $0.0001 on
	// gpt-4o, and the run's limit has room for about 3.
	budget, _ := newBudget()
	budget.EstimatedOutputTokens = 1
	client := openAIClient(srv, otellix.WithBudgetConfig(budget))

	ctx, run := otellix.StartRun(otellix.ContextWithUser(context.Background(), "sdk-streamer"), "sdk-agent",
		otellix.WithRunLimit(0.00035))
	defer run.End()

	stream := client.Chat.Completions.NewStreaming(ctx, chatParams)
	received := 0
	for stream.Next() {
		received++
	}
	_ = stream.Close()

	if limited := runLimitError(t, stream.Err()); limited.Agent != "sdk-agent" || limited.MaxCallsReached {
		t.Errorf("got %+v, want sdk-agent's cost limit", limited)
	}
	if received == 0 || received >= 20 {
		t.Errorf("expected the stream to be cut off part way, got %d of 20 chunks", received)
	}
	if run.Err() == nil {
		t.Error("the run should keep the error that stopped its stream")
	}
	if run.Calls() != 1 || run.Spend() <= 0 {
		t.Errorf("got %d calls costing $%f, want the stream counted and what it sent charged", run.Calls(), run.Spend())
	}
}

// spanNamed returns the span recorded with name, failing the test if there's
// none.
func spanNamed(t *testing.T, spans *tracetest.SpanRecorder, name string) sdktrace.ReadOnlySpan {
	t.Helper()
	for _, span := range spans.Ended() {
		if span.Name() == name {
			return span
		}
	}
	t.Fatalf("no span named %q", name)
	return nil
}

// attrsOf returns a span's attributes by name.
func attrsOf(span sdktrace.ReadOnlySpan) map[string]string {
	attrs := map[string]string{}
	for _, kv := range span.Attributes() {
		attrs[string(kv.Key)] = kv.Value.Emit()
	}
	return attrs
}

// hasEvent reports whether span has an event named name.
func hasEvent(span sdktrace.ReadOnlySpan, name string) bool {
	for _, e := range span.Events() {
		if e.Name == name {
			return true
		}
	}
	return false
}
