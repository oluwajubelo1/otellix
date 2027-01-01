package tests

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// legacyErrorCount returns the otellix.llm.errors.total counter value for the
// given provider, model, and error_type labels.
func legacyErrorCount(t *testing.T, provider, model, errType string) int64 {
	t.Helper()
	var total int64
	for _, sm := range readMetrics(t).ScopeMetrics {
		for _, m := range sm.Metrics {
			sum, ok := m.Data.(metricdata.Sum[int64])
			if m.Name != "otellix.llm.errors.total" || !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				p, _ := dp.Attributes.Value("provider")
				md, _ := dp.Attributes.Value("model")
				et, _ := dp.Attributes.Value("error_type")
				if p.AsString() == provider && md.AsString() == model && (errType == "" || et.AsString() == errType) {
					total += dp.Value
				}
			}
		}
	}
	return total
}

func TestStreamErrorsCountInLegacyMetric(t *testing.T) {
	readMetrics(t) // install the reader before any call is recorded

	cases := []struct {
		name     string
		model    string
		err      error
		wantType string
	}{
		{
			name:     "rate_limit",
			model:    "stream-err-start-rate-limit",
			err:      &providers.RateLimitError{Provider: "openai", Model: "stream-err-start-rate-limit"},
			wantType: "rate_limit",
		},
		{
			name:     "timeout",
			model:    "stream-err-start-timeout",
			err:      &providers.TimeoutError{Provider: "openai", Model: "stream-err-start-timeout"},
			wantType: "timeout",
		},
		{
			name:     "unknown",
			model:    "stream-err-start-unknown",
			err:      errors.New("boom"),
			wantType: "unknown",
		},
		{
			name:     "wrapped_rate_limit",
			model:    "stream-err-start-wrapped-rl",
			err:      fmt.Errorf("wrapped: %w", &providers.RateLimitError{Provider: "openai", Model: "stream-err-start-wrapped-rl"}),
			wantType: "rate_limit",
		},
	}

	t.Run("fails_to_start", func(t *testing.T) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				mock := &providers.MockProvider{ProviderName: "openai", Err: tc.err}
				_, err := otellix.TraceStream(context.Background(), mock, providers.CallParams{Model: tc.model})
				if err == nil {
					t.Fatal("expected error starting stream")
				}
				if got := legacyErrorCount(t, "openai", tc.model, tc.wantType); got != 1 {
					t.Errorf("otellix.llm.errors.total{error_type=%q} = %d, want 1", tc.wantType, got)
				}
			})
		}
	})

	t.Run("fails_mid_stream", func(t *testing.T) {
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				midModel := tc.model + "-mid"
				provider := &chunkStreamProvider{stream: chunkStream{
					events: []providers.StreamEvent{{Token: "Hel"}},
					err:    tc.err,
				}}
				stream, err := otellix.TraceStream(context.Background(), provider, providers.CallParams{Model: midModel})
				if err != nil {
					t.Fatalf("stream should start: %v", err)
				}
				var gotErr error
				for {
					_, err := stream.Recv()
					if err != nil {
						gotErr = err
						break
					}
				}
				if errors.Is(gotErr, io.EOF) || gotErr == nil {
					t.Fatalf("expected mid-stream error, got %v", gotErr)
				}
				// Closing again must not double-count.
				_ = stream.Close()
				if got := legacyErrorCount(t, "openai", midModel, tc.wantType); got != 1 {
					t.Errorf("otellix.llm.errors.total{error_type=%q} = %d, want 1", tc.wantType, got)
				}
			})
		}
	})

	t.Run("genai_mode_skips_legacy_counter", func(t *testing.T) {
		useSemConv(t, otellix.SemConvGenAI)

		const model = "stream-err-genai-only"
		mock := &providers.MockProvider{
			ProviderName: "openai",
			Err:          &providers.RateLimitError{Provider: "openai", Model: model},
		}
		if _, err := otellix.TraceStream(context.Background(), mock, providers.CallParams{Model: model}); err == nil {
			t.Fatal("expected error starting stream")
		}
		if got := legacyErrorCount(t, "openai", model, "rate_limit"); got != 0 {
			t.Errorf("expected legacy counter to stay 0 in SemConvGenAI mode, got %d", got)
		}
	})
}

func TestStreamCutoffsDoNotCountAsLegacyErrors(t *testing.T) {
	readMetrics(t)

	t.Run("budget_cutoff", func(t *testing.T) {
		ctx := context.Background()
		const model = "gpt-4o"
		costOf := func(outputTokens int64) float64 {
			return otellix.CalculateCost("openai", model, providers.CallResult{OutputTokens: outputTokens})
		}
		before := legacyErrorCount(t, "openai", model, "")

		store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
		budget := &otellix.BudgetConfig{
			PerUserLimit:          (costOf(2) + costOf(3)) / 2,
			FallbackAction:        otellix.FallbackBlock,
			Store:                 store,
			EstimatedOutputTokens: 1,
		}
		stream, err := otellix.TraceStream(ctx, &providers.MockProvider{ProviderName: "openai"},
			providers.CallParams{Model: model},
			otellix.WithUserID("stream-cutoff-budget-user"),
			otellix.WithBudgetConfig(budget),
		)
		if err != nil {
			t.Fatalf("stream should start within budget: %v", err)
		}
		var budgetErr *otellix.BudgetExceededError
		for {
			_, err := stream.Recv()
			if errors.As(err, &budgetErr) {
				break
			}
			if err != nil {
				t.Fatalf("expected budget cutoff, got %v", err)
			}
		}
		_ = stream.Close()

		if got := legacyErrorCount(t, "openai", model, ""); got != before {
			t.Errorf("budget cutoff incremented otellix.llm.errors.total from %d to %d", before, got)
		}
	})

	t.Run("run_limit_cutoff", func(t *testing.T) {
		const model = "gpt-4o"
		costOf := func(outputTokens int64) float64 {
			return otellix.CalculateCost("openai", model, providers.CallResult{OutputTokens: outputTokens})
		}
		before := legacyErrorCount(t, "openai", model, "")

		ctx, run := otellix.StartRun(context.Background(), "cutoff-agent", otellix.WithRunLimit((costOf(2)+costOf(3))/2))
		defer run.End()

		stream, err := otellix.TraceStream(ctx, &providers.MockProvider{ProviderName: "openai"},
			providers.CallParams{Model: model, MaxTokens: 1},
		)
		if err != nil {
			t.Fatalf("stream should start within run limit: %v", err)
		}
		var runErr *otellix.RunLimitError
		for {
			_, err := stream.Recv()
			if errors.As(err, &runErr) {
				break
			}
			if err != nil {
				t.Fatalf("expected run limit cutoff, got %v", err)
			}
		}
		_ = stream.Close()

		if got := legacyErrorCount(t, "openai", model, ""); got != before {
			t.Errorf("run limit cutoff incremented otellix.llm.errors.total from %d to %d", before, got)
		}
	})
}
