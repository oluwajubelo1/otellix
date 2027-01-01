package tests

import (
	"context"
	"errors"
	"io"
	"strconv"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
)

// TestTraceStreamCutsOffMidStreamWhenBudgetRunsOut checks the mid-stream
// cutoff: a stream that starts within budget is stopped on the token that
// would take spend over the limit, and the tokens generated are charged.
func TestTraceStreamCutsOffMidStreamWhenBudgetRunsOut(t *testing.T) {
	ctx := context.Background()
	const model = "gpt-4o"
	costOf := func(outputTokens int64) float64 {
		return otellix.CalculateCost("openai", model, providers.CallResult{OutputTokens: outputTokens})
	}

	// Room for exactly 2 output tokens: the 3rd goes over the limit. The
	// stream starts by holding an estimate of 1 output token, so the cutoff
	// comes from the tokens actually streamed rather than the estimate.
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	budget := &otellix.BudgetConfig{
		PerUserLimit:          (costOf(2) + costOf(3)) / 2,
		FallbackAction:        otellix.FallbackBlock,
		Store:                 store,
		EstimatedOutputTokens: 1,
	}

	// MockProvider streams the 5 tokens "mock", " ", "stream", " ", "response".
	mock := &providers.MockProvider{ProviderName: "openai"}
	stream, err := otellix.TraceStream(ctx, mock, providers.CallParams{Model: model},
		otellix.WithUserID("streamer"),
		otellix.WithBudgetConfig(budget),
	)
	if err != nil {
		t.Fatalf("stream should start within budget: %v", err)
	}
	defer func() { _ = stream.Close() }()

	var received []string
	var budgetErr *otellix.BudgetExceededError
	for {
		evt, err := stream.Recv()
		if errors.As(err, &budgetErr) {
			break
		}
		if errors.Is(err, io.EOF) {
			t.Fatalf("stream ran to completion (%q); expected a mid-stream budget cutoff", received)
		}
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		received = append(received, evt.Token)
	}

	if len(received) != 2 {
		t.Errorf("expected 2 tokens before the cutoff, got %d: %q", len(received), received)
	}
	if budgetErr.UserID != "streamer" || budgetErr.Limit != budget.PerUserLimit {
		t.Errorf("unexpected budget error: %+v", budgetErr)
	}

	// The cutoff closes the stream and charges the 3 tokens generated.
	// Closing again (as the deferred Close does) must not charge twice.
	_ = stream.Close()
	if spend := store.GetSpend(ctx, "user:streamer"); spend < costOf(3)*0.999 || spend > costOf(3)*1.001 {
		t.Errorf("expected spend of 3 tokens ($%.8f), got $%.8f", costOf(3), spend)
	}
}

// TestTraceStreamCutOffChargesEstimatedInput checks that a stream whose
// provider reports input usage only at the end is cut off using the prompt's
// estimated input tokens, and charged for them.
func TestTraceStreamCutOffChargesEstimatedInput(t *testing.T) {
	spans := recordSpans(t)
	params := providers.CallParams{
		Model:        "gpt-4o",
		SystemPrompt: "You are a helpful assistant.",
		Messages:     []providers.Message{{Role: "user", Content: "Tell me a long story."}},
	}
	inputTokens := otellix.EstimateTokens(params.SystemPrompt) +
		otellix.EstimateTokensFromMessages([]string{params.Messages[0].Content})
	costOf := func(outputTokens int64) float64 {
		return otellix.CalculateCost("openai", params.Model, providers.CallResult{
			InputTokens: inputTokens, OutputTokens: outputTokens,
		})
	}

	// Room for exactly 2 output tokens with the estimated input: the 3rd
	// goes over. The pre-call estimate assumes 1 output token, so the stream
	// starts within budget.
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	budget := &otellix.BudgetConfig{
		PerUserLimit:          (costOf(2) + costOf(3)) / 2,
		FallbackAction:        otellix.FallbackBlock,
		Store:                 store,
		EstimatedOutputTokens: 1,
	}
	// The usage event is never reached: the budget cuts the stream off at
	// its third token.
	p := &eventStreamProvider{events: []providers.StreamEvent{
		{Token: "Hel"}, {Token: "lo"}, {Token: "!"},
		{InputTokens: 1000, OutputTokens: 3},
	}}

	stream, err := otellix.TraceStream(context.Background(), p, params,
		otellix.WithUserID("estimated-input"), otellix.WithBudgetConfig(budget))
	if err != nil {
		t.Fatalf("stream should start within budget: %v", err)
	}
	defer func() { _ = stream.Close() }()

	var received []string
	var budgetErr *otellix.BudgetExceededError
	for {
		evt, err := stream.Recv()
		if errors.As(err, &budgetErr) {
			break
		}
		if errors.Is(err, io.EOF) {
			t.Fatalf("stream ran to completion (%q); expected a mid-stream budget cutoff", received)
		}
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		received = append(received, evt.Token)
	}
	if len(received) != 2 {
		t.Errorf("expected 2 tokens before the cutoff, got %d: %q", len(received), received)
	}

	// The cutoff charged the estimated input and the 3 tokens generated.
	want := costOf(3)
	if spend := store.GetSpend(context.Background(), "user:estimated-input"); spend < want*0.999 || spend > want*1.001 {
		t.Errorf("expected spend of the estimated input and 3 output tokens ($%.8f), got $%.8f", want, spend)
	}
	checkStreamUsage(t, spans, providers.CallResult{InputTokens: inputTokens, OutputTokens: 3})
}

// TestTraceStreamReportedCacheTokensReplaceEstimatedInput checks that cache
// usage alone replaces the prompt's estimated input tokens, even when the
// provider reports no uncached input tokens.
func TestTraceStreamReportedCacheTokensReplaceEstimatedInput(t *testing.T) {
	spans := recordSpans(t)
	params := providers.CallParams{
		Model:    "gpt-4o",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	}
	usage := providers.CallResult{CacheReadTokens: 800, OutputTokens: 1}
	p := &eventStreamProvider{events: []providers.StreamEvent{
		{Token: "Hi"}, {CacheReadTokens: usage.CacheReadTokens}, {OutputTokens: usage.OutputTokens},
	}}
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	budget := &otellix.BudgetConfig{PerUserLimit: 10, Store: store}

	stream, err := otellix.TraceStream(context.Background(), p, params,
		otellix.WithUserID("cached"), otellix.WithBudgetConfig(budget))
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := stream.Recv(); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			t.Fatal(err)
		}
	}

	checkStreamUsage(t, spans, usage)
	want := otellix.CalculateCost("openai", params.Model, usage)
	if spend := store.GetSpend(context.Background(), "user:cached"); spend < want*0.999 || spend > want*1.001 {
		t.Errorf("expected spend of the reported cache tokens ($%.8f), got $%.8f", want, spend)
	}
}

// TestTraceStreamNotifyDoesNotCutOff checks that FallbackNotify lets a
// stream over budget run to completion.
func TestTraceStreamNotifyDoesNotCutOff(t *testing.T) {
	ctx := context.Background()
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	store.AddSpend(ctx, "user:notified", 1.00)

	stream, err := otellix.TraceStream(ctx, &providers.MockProvider{ProviderName: "openai"},
		providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("notified"),
		otellix.WithBudgetConfig(&otellix.BudgetConfig{
			PerUserLimit:   0.50,
			FallbackAction: otellix.FallbackNotify,
			Store:          store,
		}),
	)
	if err != nil {
		t.Fatalf("notify mode should not block the stream: %v", err)
	}
	defer func() { _ = stream.Close() }()

	tokens := 0
	for {
		_, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("notify mode should not cut the stream off: %v", err)
		}
		tokens++
	}
	if tokens != 5 {
		t.Errorf("expected all 5 tokens, got %d", tokens)
	}
}

// countingStore counts the spend reads and reservations made on an
// in-memory store. With Redis, each is a network round trip.
type countingStore struct {
	*otellix.InMemoryBudgetStore
	mu       sync.Mutex
	gets     int
	reserves int
}

func (s *countingStore) GetSpend(ctx context.Context, key string) float64 {
	s.mu.Lock()
	s.gets++
	s.mu.Unlock()
	return s.InMemoryBudgetStore.GetSpend(ctx, key)
}

func (s *countingStore) Reserve(ctx context.Context, amount float64, limits []otellix.BudgetLimit) (string, bool, error) {
	s.mu.Lock()
	s.reserves++
	s.mu.Unlock()
	return s.InMemoryBudgetStore.Reserve(ctx, amount, limits)
}

// calls returns the store calls made since the last reset.
func (s *countingStore) calls() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gets + s.reserves
}

func (s *countingStore) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.gets, s.reserves = 0, 0
}

// tokenStream streams events, each adding tokensPerEvent output tokens, and
// then ends with err (io.EOF if nil). The event that comes with the end is
// last, which is empty unless set.
type tokenStream struct {
	events, sent   int
	tokensPerEvent int64
	err            error
	last           providers.StreamEvent
}

func (s *tokenStream) Recv() (providers.StreamEvent, error) {
	if s.sent == s.events {
		if s.err != nil {
			return s.last, s.err
		}
		return s.last, io.EOF
	}
	s.sent++
	return providers.StreamEvent{Token: "x", OutputTokens: int64(s.sent) * s.tokensPerEvent}, nil
}

func (s *tokenStream) Close() error { return nil }

// tokenStreamProvider is an "openai" provider whose streams are tokenStreams.
type tokenStreamProvider struct {
	providers.MockProvider
	events         int
	tokensPerEvent int64
	err            error
	last           providers.StreamEvent
}

func (p *tokenStreamProvider) Name() string { return "openai" }

func (p *tokenStreamProvider) Stream(ctx context.Context, params providers.CallParams) (providers.Stream, error) {
	return &tokenStream{events: p.events, tokensPerEvent: p.tokensPerEvent, err: p.err, last: p.last}, nil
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

// eventStreamProvider is an "openai" provider whose streams return events.
type eventStreamProvider struct {
	providers.MockProvider
	events []providers.StreamEvent
}

func (p *eventStreamProvider) Name() string { return "openai" }

func (p *eventStreamProvider) Stream(ctx context.Context, params providers.CallParams) (providers.Stream, error) {
	return &eventStream{events: p.events}, nil
}

// TestTraceStreamChargesUsageSentAfterItsText checks that usage sent after
// a stream's last token doesn't cut it off, even when it takes the stream
// over its limit, since there's no text left to stop. The stream ends with
// io.EOF and is charged for the usage, and OnExceeded isn't called, as for
// a call that costs more than its estimate. The user's next call is
// checked against the usage.
func TestTraceStreamChargesUsageSentAfterItsText(t *testing.T) {
	usage := providers.CallResult{InputTokens: 1000, OutputTokens: 500}
	cost := otellix.CalculateCost("openai", "gpt-4o", usage)
	last := providers.StreamEvent{InputTokens: usage.InputTokens, OutputTokens: usage.OutputTokens}
	for _, tc := range []struct {
		name   string
		action otellix.FallbackAction
		events []providers.StreamEvent
	}{
		// OpenAI sends a stream's usage in a last chunk.
		{"in a last event", otellix.FallbackBlock, []providers.StreamEvent{{Token: "Hel"}, {Token: "lo"}, last}},
		// Anthropic sends it in message_delta, then sends message_stop,
		// which carries nothing.
		{"before an empty event", otellix.FallbackBlock, []providers.StreamEvent{{Token: "Hel"}, {Token: "lo"}, last, {}}},
		{"with FallbackNotify", otellix.FallbackNotify, []providers.StreamEvent{{Token: "Hel"}, {Token: "lo"}, last}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := &exceededCalls{}
			store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
			// The limit covers the stream's estimate, of one output token,
			// and its two tokens, but not its usage.
			budget := &otellix.BudgetConfig{
				PerUserLimit:          cost / 2,
				FallbackAction:        tc.action,
				Store:                 store,
				EstimatedOutputTokens: 1,
				OnExceeded:            calls.record,
			}
			ctx := context.Background()

			stream, err := otellix.TraceStream(ctx, &eventStreamProvider{events: tc.events}, providers.CallParams{Model: "gpt-4o"},
				otellix.WithUserID("ender"), otellix.WithBudgetConfig(budget))
			if err != nil {
				t.Fatal(err)
			}
			var text string
			for {
				evt, err := stream.Recv()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatalf("the stream ended with %v after %q, want io.EOF", err, text)
				}
				text += evt.Token
			}

			if text != "Hello" {
				t.Errorf("the stream gave %q, want Hello", text)
			}
			assertSpend(t, store, "user:ender", cost)
			if len(calls.calls) != 0 {
				t.Errorf("OnExceeded was called for usage sent after the stream's text: %+v", calls.calls)
			}
			if tc.action == otellix.FallbackBlock {
				_, err := otellix.Trace(ctx, &providers.MockProvider{ProviderName: "openai"}, providers.CallParams{Model: "gpt-4o"},
					otellix.WithUserID("ender"), otellix.WithBudgetConfig(budget))
				if !errors.As(err, new(*otellix.BudgetExceededError)) {
					t.Errorf("the user's next call ended with %v, want a BudgetExceededError", err)
				}
			}
		})
	}
}

// TestTraceStreamChecksUsageSentPartWayWithTheNextToken checks that usage
// sent part way, on an event of its own, is checked with the stream's next
// token. A stream whose input tokens, sent as it starts, as Anthropic sends
// them, take it over a limit that blocks is cut off at its first token.
func TestTraceStreamChecksUsageSentPartWayWithTheNextToken(t *testing.T) {
	calls := &exceededCalls{}
	ctx := context.WithValue(context.Background(), requestKey{}, "request-7")
	usage := providers.CallResult{InputTokens: 1000, OutputTokens: 1}
	cost := otellix.CalculateCost("openai", "gpt-4o", usage)
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	// The limit covers the stream's estimate, of one output token, but not
	// its input.
	budget := &otellix.BudgetConfig{
		PerUserLimit:          cost / 2,
		FallbackAction:        otellix.FallbackBlock,
		Store:                 store,
		EstimatedOutputTokens: 1,
		OnExceeded:            calls.record,
	}
	p := &eventStreamProvider{events: []providers.StreamEvent{
		{InputTokens: usage.InputTokens}, {}, {Token: "Hello"}, {Token: " world"}, {OutputTokens: 2}, {},
	}}

	stream, err := otellix.TraceStream(ctx, p, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = stream.Close() }()

	// The events before the first token come through, and the token is cut
	// off.
	for i := range 2 {
		if _, err := stream.Recv(); err != nil {
			t.Fatalf("event %d of the stream ended it with %v, want its first token to", i+1, err)
		}
	}
	if evt, err := stream.Recv(); !errors.As(err, new(*otellix.BudgetExceededError)) {
		t.Fatalf("the stream's first token, %q, came with %v, want a BudgetExceededError", evt.Token, err)
	}
	if got := calls.only(t); got.Action != otellix.FallbackBlock {
		t.Errorf("OnExceeded got %v, want FallbackBlock", got.Action)
	}
	// The stream is charged for its input, and for the token cut off.
	assertSpend(t, store, "user:ada", cost)
}

// TestTraceStreamStoreCalls checks that a stream within its estimate makes
// no store calls while it runs, and that a long stream makes few: each time
// it runs past what it holds, it reserves as much again.
func TestTraceStreamStoreCalls(t *testing.T) {
	store := &countingStore{InMemoryBudgetStore: otellix.NewInMemoryBudgetStore(24 * time.Hour)}
	budget := &otellix.BudgetConfig{PerUserLimit: 10, FallbackAction: otellix.FallbackBlock, Store: store, EstimatedOutputTokens: 1}

	run := func(events int) int {
		t.Helper()
		p := &tokenStreamProvider{events: events, tokensPerEvent: 1}
		stream, err := otellix.TraceStream(context.Background(), p, providers.CallParams{Model: "gpt-4o"},
			otellix.WithUserID("reader"), otellix.WithBudgetConfig(budget))
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = stream.Close() }()
		store.reset() // ignore the reservation made before the stream started
		for i := range events {
			if _, err := stream.Recv(); err != nil {
				t.Fatalf("event %d: %v", i+1, err)
			}
		}
		// Count before the stream ends: closing it may read spend to print
		// the budget, when a dev printer is set up.
		return store.calls()
	}

	// The stream starts holding 1 output token, and streams 1.
	if calls := run(1); calls != 0 {
		t.Errorf("a stream within its estimate should make no store calls while it runs, made %d", calls)
	}
	// 1,000 tokens from a 1-token hold: holds of 1, 2, 4, ... tokens, so
	// about 10 reservations, not 1,000.
	if calls := run(1000); calls > 12 {
		t.Errorf("a 1,000-token stream should make about 10 store calls, made %d", calls)
	}
}

// TestConcurrentStreamsCannotOvershootLimit is the stream version of the
// concurrent-calls race: streams that run past their estimate used to spend
// beyond what they held without other calls seeing it, so streams running
// at the same time could together spend several times the limit.
func TestConcurrentStreamsCannotOvershootLimit(t *testing.T) {
	ctx := context.Background()
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	const limit = 0.05
	budget := &otellix.BudgetConfig{PerUserLimit: limit, FallbackAction: otellix.FallbackBlock, Store: store}

	// Each stream would produce 5,000 output tokens of gpt-4o, $0.05, in
	// events of 100 tokens, $0.001.
	p := &tokenStreamProvider{events: 50, tokensPerEvent: 100}
	eventCost := otellix.CalculateCost("openai", "gpt-4o", providers.CallResult{OutputTokens: 100})

	var streams []*otellix.Stream
	for range 5 {
		s, err := otellix.TraceStream(ctx, p, providers.CallParams{Model: "gpt-4o"},
			otellix.WithUserID("streamer"), otellix.WithBudgetConfig(budget))
		if err != nil {
			t.Fatal(err)
		}
		streams = append(streams, s)
	}

	// Read the streams in turn, so they all run at once.
	live := len(streams)
	done := make([]bool, len(streams))
	for live > 0 {
		for i, s := range streams {
			if done[i] {
				continue
			}
			if _, err := s.Recv(); err != nil {
				done[i] = true
				live--
			}
		}
	}

	// Each stream can overshoot by at most the one event that crossed the limit.
	if spend := store.GetSpend(ctx, "user:streamer"); spend > limit+5*eventCost+1e-9 {
		t.Errorf("5 concurrent streams spent $%.4f against a $%.4f limit", spend, limit)
	}
}

// TestTraceStreamChargedWithoutClose checks that a stream read to the end
// is charged even if the caller never calls Close.
func TestTraceStreamChargedWithoutClose(t *testing.T) {
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	budget := &otellix.BudgetConfig{PerUserLimit: 10, Store: store}
	p := &tokenStreamProvider{events: 5, tokensPerEvent: 1000}

	stream, err := otellix.TraceStream(context.Background(), p, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("no-close"), otellix.WithBudgetConfig(budget))
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := stream.Recv(); err != nil {
			break
		}
	}
	// No Close.

	want := otellix.CalculateCost("openai", "gpt-4o", providers.CallResult{OutputTokens: 5000})
	if spend := store.GetSpend(context.Background(), "user:no-close"); spend < want*0.999 || spend > want*1.001 {
		t.Errorf("expected the stream's $%.4f to be charged at io.EOF, got $%.4f", want, spend)
	}
}

// TestTraceStreamErrorIsRecorded checks that a stream that fails part way
// is charged for what it streamed, and its span marked as an error.
func TestTraceStreamErrorIsRecorded(t *testing.T) {
	spans := recordSpans(t)
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	budget := &otellix.BudgetConfig{PerUserLimit: 10, Store: store}
	p := &tokenStreamProvider{events: 3, tokensPerEvent: 100, err: errors.New("connection reset")}

	stream, err := otellix.TraceStream(context.Background(), p, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("broken"), otellix.WithBudgetConfig(budget))
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := stream.Recv(); err != nil {
			if err.Error() != "connection reset" {
				t.Fatalf("expected the provider's error, got %v", err)
			}
			break
		}
	}

	want := otellix.CalculateCost("openai", "gpt-4o", providers.CallResult{OutputTokens: 300})
	if spend := store.GetSpend(context.Background(), "user:broken"); spend < want*0.999 || spend > want*1.001 {
		t.Errorf("expected the $%.6f streamed before the error to be charged, got $%.6f", want, spend)
	}
	if got := spanAttr(t, spans, "llm.error"); got != "true" {
		t.Errorf("expected llm.error=true on the span, got %q", got)
	}
}

// TestTraceStreamCountsUsageSentWithItsEnd checks that the usage a provider
// sends with the end of a stream, with io.EOF or with an error, is counted,
// as io.Reader's callers use the bytes that come with io.EOF.
func TestTraceStreamCountsUsageSentWithItsEnd(t *testing.T) {
	usage := providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200, CacheWriteTokens: 100}
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"with io.EOF", nil},
		{"with an error", errors.New("connection reset")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			spans := recordSpans(t)
			store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
			budget := &otellix.BudgetConfig{PerUserLimit: 10, Store: store}
			p := &tokenStreamProvider{events: 3, tokensPerEvent: 100, err: tc.err, last: providers.StreamEvent{
				InputTokens:      usage.InputTokens,
				OutputTokens:     usage.OutputTokens,
				CacheReadTokens:  usage.CacheReadTokens,
				CacheWriteTokens: usage.CacheWriteTokens,
			}}

			stream, err := otellix.TraceStream(context.Background(), p, providers.CallParams{Model: "gpt-4o"},
				otellix.WithUserID("ender"), otellix.WithBudgetConfig(budget))
			if err != nil {
				t.Fatal(err)
			}
			for {
				if _, err := stream.Recv(); err != nil {
					break
				}
			}

			checkStreamUsage(t, spans, usage)
			want := otellix.CalculateCost("openai", "gpt-4o", usage)
			if spend := store.GetSpend(context.Background(), "user:ender"); spend < want*0.999 || spend > want*1.001 {
				t.Errorf("the stream was charged $%.6f, want the $%.6f of the usage sent with its end", spend, want)
			}
		})
	}
}

// TestMockProviderStreamsItsResult checks that a stream from MockProvider
// reports its Result's usage, cache tokens included.
func TestMockProviderStreamsItsResult(t *testing.T) {
	spans := recordSpans(t)
	usage := providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200, CacheWriteTokens: 100}
	mock := &providers.MockProvider{ProviderName: "openai", Result: usage}

	stream, err := otellix.TraceStream(context.Background(), mock, providers.CallParams{Model: "gpt-4o"})
	if err != nil {
		t.Fatal(err)
	}
	tokens := 0
	for {
		evt, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if evt.Token != "" {
			tokens++
		}
	}

	if tokens != 5 {
		t.Errorf("the stream gave %d tokens, want 5", tokens)
	}
	checkStreamUsage(t, spans, usage)
}

// checkStreamUsage fails the test unless the last span recorded has usage's
// tokens and their cost.
func checkStreamUsage(t *testing.T, spans *tracetest.SpanRecorder, usage providers.CallResult) {
	t.Helper()
	for key, want := range map[string]int64{
		"llm.input_tokens":       usage.InputTokens,
		"llm.output_tokens":      usage.OutputTokens,
		"llm.cache_read_tokens":  usage.CacheReadTokens,
		"llm.cache_write_tokens": usage.CacheWriteTokens,
	} {
		if got := spanAttr(t, spans, key); got != strconv.FormatInt(want, 10) {
			t.Errorf("the span's %s is %s, want %d", key, got, want)
		}
	}
	cost := otellix.CalculateCost("openai", "gpt-4o", usage)
	if got, err := strconv.ParseFloat(spanAttr(t, spans, "llm.cost_usd"), 64); err != nil || got < cost*0.999 || got > cost*1.001 {
		t.Errorf("the span's llm.cost_usd is %v (%v), want %.6f", got, err, cost)
	}
}
