package tests

import (
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
)

// requestKey marks the context a call is made with, to check that
// OnExceeded gets it.
type requestKey struct{}

// exceededCalls records what OnExceeded is called with.
type exceededCalls struct {
	mu       sync.Mutex
	calls    []otellix.BudgetExceeded
	requests []any
}

func (r *exceededCalls) record(ctx context.Context, exceeded otellix.BudgetExceeded) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, exceeded)
	r.requests = append(r.requests, ctx.Value(requestKey{}))
}

// only returns the one call OnExceeded got, failing the test if it got
// another number.
func (r *exceededCalls) only(t *testing.T) otellix.BudgetExceeded {
	t.Helper()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.calls) != 1 {
		t.Fatalf("OnExceeded was called %d times, want once: %+v", len(r.calls), r.calls)
	}
	if r.requests[0] != "request-7" {
		t.Errorf("OnExceeded got a context without the call's value, %v", r.requests[0])
	}
	return r.calls[0]
}

// overBudget returns a budget whose user "ada" has spent $1 of a $0.50
// limit, so her calls go over it, and the context to call with.
func overBudget(action otellix.FallbackAction, calls *exceededCalls) (context.Context, *otellix.BudgetConfig) {
	ctx := context.WithValue(context.Background(), requestKey{}, "request-7")
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	store.AddSpend(ctx, "user:ada", 1.00)

	return ctx, &otellix.BudgetConfig{
		PerUserLimit:   0.50,
		FallbackAction: action,
		Store:          store,
		OnExceeded:     calls.record,
	}
}

func TestOnExceededIsCalledForARefusedCall(t *testing.T) {
	calls := &exceededCalls{}
	ctx, budget := overBudget(otellix.FallbackBlock, calls)

	mock := &providers.MockProvider{ProviderName: "openai"}
	_, err := otellix.Trace(ctx, mock, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithProjectID("apollo"), otellix.WithBudgetConfig(budget))

	var refusal *otellix.BudgetExceededError
	if !errors.As(err, &refusal) {
		t.Fatalf("the call returned %v, want a refusal", err)
	}
	got := calls.only(t)
	want := otellix.BudgetExceeded{
		UserID:       "ada",
		ProjectID:    "apollo",
		CurrentSpend: refusal.CurrentSpend,
		Limit:        0.50,
		ResetAt:      refusal.ResetAt,
		Action:       otellix.FallbackBlock,
	}
	if got != want {
		t.Errorf("OnExceeded got %+v, want %+v", got, want)
	}
	if got.CurrentSpend < 1.00 || got.ResetAt.Before(time.Now().Add(23*time.Hour)) {
		t.Errorf("OnExceeded got spend $%.2f resetting at %v, want at least $1.00, about a day from now", got.CurrentSpend, got.ResetAt)
	}
	if mock.CallCount != 0 {
		t.Errorf("the provider was called %d times, want none", mock.CallCount)
	}
}

func TestOnExceededIsCalledForACallThatRunsAnyway(t *testing.T) {
	calls := &exceededCalls{}
	ctx, budget := overBudget(otellix.FallbackNotify, calls)

	mock := &providers.MockProvider{ProviderName: "openai"}
	if _, err := otellix.Trace(ctx, mock, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget)); err != nil {
		t.Fatalf("the call failed: %v", err)
	}

	if got := calls.only(t); got.Action != otellix.FallbackNotify || got.UserID != "ada" || got.Limit != 0.50 {
		t.Errorf("OnExceeded got %+v, want ada's $0.50 limit, with FallbackNotify", got)
	}
	if mock.CallCount != 1 {
		t.Errorf("the provider was called %d times, want once", mock.CallCount)
	}
}

func TestOnExceededIsCalledForADowngradedCall(t *testing.T) {
	calls := &exceededCalls{}
	ctx, budget := overBudget(otellix.FallbackDowngrade, calls)
	budget.FallbackModel = "gpt-4o-mini"

	mock := &providers.MockProvider{ProviderName: "openai"}
	if _, err := otellix.Trace(ctx, mock, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget)); err != nil {
		t.Fatalf("the call failed: %v", err)
	}

	if got := calls.only(t); got.Action != otellix.FallbackDowngrade {
		t.Errorf("OnExceeded got %v, want FallbackDowngrade", got.Action)
	}
	if mock.LastParams.Model != "gpt-4o-mini" {
		t.Errorf("the call used %q, want the fallback model", mock.LastParams.Model)
	}
}

func TestOnExceededReportsADowngradeWithNoFallbackModelAsNotify(t *testing.T) {
	calls := &exceededCalls{}
	ctx, budget := overBudget(otellix.FallbackDowngrade, calls)

	mock := &providers.MockProvider{ProviderName: "openai"}
	if _, err := otellix.Trace(ctx, mock, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget)); err != nil {
		t.Fatalf("the call failed: %v", err)
	}

	if got := calls.only(t); got.Action != otellix.FallbackNotify {
		t.Errorf("OnExceeded got %v for a call that ran as it was, want FallbackNotify", got.Action)
	}
}

func TestOnExceededIsNotCalledWithinBudget(t *testing.T) {
	calls := &exceededCalls{}
	_, budget := overBudget(otellix.FallbackBlock, calls)
	budget.PerUserLimit = 100

	ctx := context.WithValue(context.Background(), requestKey{}, "request-7")
	mock := &providers.MockProvider{ProviderName: "openai"}
	if _, err := otellix.Trace(ctx, mock, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget)); err != nil {
		t.Fatalf("the call failed: %v", err)
	}
	stream, err := otellix.TraceStream(ctx, mock, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget))
	if err != nil {
		t.Fatalf("the stream failed: %v", err)
	}
	drain(t, stream)

	if len(calls.calls) != 0 {
		t.Errorf("OnExceeded was called for calls within budget: %+v", calls.calls)
	}
}

func TestOnExceededIsntCalledAgainForCallsItMakes(t *testing.T) {
	calls := &exceededCalls{}
	ctx, budget := overBudget(otellix.FallbackBlock, calls)
	mock := &providers.MockProvider{ProviderName: "openai"}
	call := func(ctx context.Context) error {
		_, err := otellix.Trace(ctx, mock, providers.CallParams{Model: "gpt-4o"},
			otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget))
		return err
	}

	// A call charged to the same budget, as a hook asking an LLM for a
	// friendlier message would make. Without the guard, each refusal would
	// call the hook again, without end, so the hook stops after a few, for
	// the test to fail rather than hang.
	var nested error
	hooks := 0
	record := budget.OnExceeded
	budget.OnExceeded = func(ctx context.Context, exceeded otellix.BudgetExceeded) {
		record(ctx, exceeded)
		if hooks++; hooks <= 3 {
			nested = call(ctx)
		}
	}

	if err := call(ctx); !errors.As(err, new(*otellix.BudgetExceededError)) {
		t.Fatalf("the call returned %v, want a refusal", err)
	}
	calls.only(t)
	if !errors.As(nested, new(*otellix.BudgetExceededError)) {
		t.Errorf("the hook's own call returned %v, want the same refusal", nested)
	}
}

func TestOnExceededIsCalledForAStreamRefusedBeforeItStarts(t *testing.T) {
	calls := &exceededCalls{}
	ctx, budget := overBudget(otellix.FallbackBlock, calls)

	_, err := otellix.TraceStream(ctx, &providers.MockProvider{ProviderName: "openai"}, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget))
	if !errors.As(err, new(*otellix.BudgetExceededError)) {
		t.Fatalf("the stream returned %v, want a refusal", err)
	}
	if got := calls.only(t); got.Action != otellix.FallbackBlock {
		t.Errorf("OnExceeded got %v, want FallbackBlock", got.Action)
	}
}

// partWayBudget returns a budget that a 5-token stream starts within, with
// room for 2 output tokens: the 3rd goes over, as in
// TestTraceStreamCutsOffMidStreamWhenBudgetRunsOut.
func partWayBudget(action otellix.FallbackAction, calls *exceededCalls) *otellix.BudgetConfig {
	costOf := func(outputTokens int64) float64 {
		return otellix.CalculateCost("openai", "gpt-4o", providers.CallResult{OutputTokens: outputTokens})
	}

	return &otellix.BudgetConfig{
		PerUserLimit:          (costOf(2) + costOf(3)) / 2,
		FallbackAction:        action,
		FallbackModel:         "gpt-4o-mini",
		Store:                 otellix.NewInMemoryBudgetStore(24 * time.Hour),
		EstimatedOutputTokens: 1,
		OnExceeded:            calls.record,
	}
}

func TestOnExceededIsCalledForAStreamCutOffPartWay(t *testing.T) {
	calls := &exceededCalls{}
	ctx := context.WithValue(context.Background(), requestKey{}, "request-7")

	stream, err := otellix.TraceStream(ctx, &providers.MockProvider{ProviderName: "openai"}, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithBudgetConfig(partWayBudget(otellix.FallbackBlock, calls)))
	if err != nil {
		t.Fatalf("the stream should start within budget: %v", err)
	}
	defer func() { _ = stream.Close() }()

	tokens := 0
	for {
		_, err := stream.Recv()
		if errors.As(err, new(*otellix.BudgetExceededError)) {
			break
		}
		if err != nil {
			t.Fatalf("the stream ended with %v, want a cutoff", err)
		}
		tokens++
	}
	if tokens != 2 {
		t.Errorf("the stream gave %d tokens before the cutoff, want 2", tokens)
	}
	if got := calls.only(t); got.Action != otellix.FallbackBlock {
		t.Errorf("OnExceeded got %v, want FallbackBlock", got.Action)
	}
}

func TestOnExceededIsCalledOnceForAStreamThatRunsAnyway(t *testing.T) {
	for _, tc := range []struct {
		name   string
		budget func(calls *exceededCalls) (context.Context, *otellix.BudgetConfig)
	}{
		{"over before it starts", func(calls *exceededCalls) (context.Context, *otellix.BudgetConfig) {
			return overBudget(otellix.FallbackNotify, calls)
		}},
		{"over part way", func(calls *exceededCalls) (context.Context, *otellix.BudgetConfig) {
			return context.WithValue(context.Background(), requestKey{}, "request-7"), partWayBudget(otellix.FallbackNotify, calls)
		}},
		{"over part way, with a fallback model it can't switch to", func(calls *exceededCalls) (context.Context, *otellix.BudgetConfig) {
			return context.WithValue(context.Background(), requestKey{}, "request-7"), partWayBudget(otellix.FallbackDowngrade, calls)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := &exceededCalls{}
			ctx, budget := tc.budget(calls)

			stream, err := otellix.TraceStream(ctx, &providers.MockProvider{ProviderName: "openai"}, providers.CallParams{Model: "gpt-4o"},
				otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget))
			if err != nil {
				t.Fatalf("the stream failed: %v", err)
			}
			if tokens := drain(t, stream); tokens != 5 {
				t.Errorf("the stream gave %d tokens, want all 5", tokens)
			}
			if got := calls.only(t); got.Action != otellix.FallbackNotify {
				t.Errorf("OnExceeded got %v, want FallbackNotify", got.Action)
			}
		})
	}
}

func TestFallbackActionsHaveNames(t *testing.T) {
	for action, want := range map[otellix.FallbackAction]string{
		otellix.FallbackBlock:     "block",
		otellix.FallbackNotify:    "notify",
		otellix.FallbackDowngrade: "downgrade",
		7:                         "FallbackAction(7)",
	} {
		if got := action.String(); got != want {
			t.Errorf("FallbackAction(%d).String() = %q, want %q", int(action), got, want)
		}
	}
}

// drain reads stream to its end, failing the test on any error but io.EOF,
// and returns how many tokens it gave.
func drain(t *testing.T, stream *otellix.Stream) int {
	t.Helper()
	defer func() { _ = stream.Close() }()

	tokens := 0
	for {
		_, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return tokens
		}
		if err != nil {
			t.Fatalf("the stream failed: %v", err)
		}
		tokens++
	}
}
