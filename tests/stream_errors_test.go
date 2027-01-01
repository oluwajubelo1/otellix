package tests

import (
	"context"
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
)

const legacyErrorsMetric = "otellix.llm.errors.total"

// errorMetricTotal returns the sum of otellix.llm.errors.total data points
// matching provider and model.
func errorMetricTotal(t *testing.T, provider, model string) float64 {
	t.Helper()
	var total float64
	for _, p := range metricPoints(t, legacyErrorsMetric, attribute.Key("model"), model) {
		if prov, ok := p.attrs.Value("provider"); ok && prov.Emit() == provider {
			total += p.value
		}
	}
	return total
}

func TestStreamStartErrorCountsLegacyMetric(t *testing.T) {
	readMetrics(t)

	tests := []struct {
		name      string
		model     string
		err       error
		wantLabel string
	}{
		{
			name:      "rate limit",
			model:     "stream-error-start-rate-limit",
			err:       &providers.RateLimitError{Provider: "openai", Err: errors.New("429")},
			wantLabel: "rate_limit",
		},
		{
			name:      "wrapped rate limit",
			model:     "stream-error-start-wrapped-rate-limit",
			err:       fmt.Errorf("retry failed: %w", &providers.RateLimitError{Provider: "openai", Err: errors.New("429")}),
			wantLabel: "rate_limit",
		},
		{
			name:      "timeout",
			model:     "stream-error-start-timeout",
			err:       &providers.TimeoutError{Provider: "openai", Err: context.DeadlineExceeded},
			wantLabel: "timeout",
		},
		{
			name:      "unknown",
			model:     "stream-error-start-unknown",
			err:       errors.New("connection refused"),
			wantLabel: "unknown",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			mock := &providers.MockProvider{ProviderName: "openai", Err: tc.err}
			if _, err := otellix.TraceStream(context.Background(), mock, providers.CallParams{Model: tc.model}); err == nil {
				t.Fatal("stream started, want error")
			}

			point := onePoint(t, legacyErrorsMetric, attribute.Key("model"), tc.model)
			if point.value != 1 {
				t.Errorf("%s = %v, want 1", legacyErrorsMetric, point.value)
			}
			wantLabels(t, legacyErrorsMetric, point.attrs, map[string]string{
				"provider":   "openai",
				"model":      tc.model,
				"error_type": tc.wantLabel,
			})
		})
	}
}

func TestStreamMidStreamErrorCountsLegacyMetric(t *testing.T) {
	readMetrics(t)

	tests := []struct {
		name      string
		model     string
		err       error
		wantLabel string
	}{
		{
			name:      "rate limit",
			model:     "stream-error-mid-rate-limit",
			err:       &providers.RateLimitError{Provider: "openai", Err: errors.New("429")},
			wantLabel: "rate_limit",
		},
		{
			name:      "timeout",
			model:     "stream-error-mid-timeout",
			err:       &providers.TimeoutError{Provider: "openai", Err: context.DeadlineExceeded},
			wantLabel: "timeout",
		},
		{
			name:      "unknown",
			model:     "stream-error-mid-unknown",
			err:       errors.New("connection reset"),
			wantLabel: "unknown",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			provider := &tokenStreamProvider{events: 2, tokensPerEvent: 1, err: tc.err}
			stream, err := otellix.TraceStream(context.Background(), provider, providers.CallParams{Model: tc.model})
			if err != nil {
				t.Fatalf("stream failed to start: %v", err)
			}

			var gotErr error
			for {
				if _, err := stream.Recv(); err != nil {
					gotErr = err
					break
				}
			}
			if !errors.Is(gotErr, tc.err) {
				t.Fatalf("got stream error %v, want %v", gotErr, tc.err)
			}
			// Closing again after Recv already finalized the stream must not double-count.
			_ = stream.Close()

			point := onePoint(t, legacyErrorsMetric, attribute.Key("model"), tc.model)
			if point.value != 1 {
				t.Errorf("%s = %v, want 1", legacyErrorsMetric, point.value)
			}
			wantLabels(t, legacyErrorsMetric, point.attrs, map[string]string{
				"provider":   "openai",
				"model":      tc.model,
				"error_type": tc.wantLabel,
			})
		})
	}
}

func TestStreamCutoffDoesNotCountLegacyError(t *testing.T) {
	readMetrics(t)
	const model = "gpt-4o"
	costOf := func(outputTokens int64) float64 {
		return otellix.CalculateCost("openai", model, providers.CallResult{OutputTokens: outputTokens})
	}

	t.Run("budget cutoff", func(t *testing.T) {
		before := errorMetricTotal(t, "openai", model)

		store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
		budget := &otellix.BudgetConfig{
			PerUserLimit:          (costOf(2) + costOf(3)) / 2,
			FallbackAction:        otellix.FallbackBlock,
			Store:                 store,
			EstimatedOutputTokens: 1,
		}
		stream, err := otellix.TraceStream(context.Background(), &providers.MockProvider{ProviderName: "openai"},
			providers.CallParams{Model: model},
			otellix.WithUserID("cutoff-budget-user"),
			otellix.WithBudgetConfig(budget),
		)
		if err != nil {
			t.Fatalf("stream should start within budget: %v", err)
		}
		defer func() { _ = stream.Close() }()

		var budgetErr *otellix.BudgetExceededError
		for {
			_, err := stream.Recv()
			if errors.As(err, &budgetErr) {
				break
			}
			if errors.Is(err, io.EOF) || err != nil {
				t.Fatalf("expected budget cutoff error, got %v", err)
			}
		}
		_ = stream.Close()

		if after := errorMetricTotal(t, "openai", model); after != before {
			t.Errorf("%s changed from %v to %v on budget cutoff, want no increment", legacyErrorsMetric, before, after)
		}
	})

	t.Run("run limit cutoff", func(t *testing.T) {
		before := errorMetricTotal(t, "openai", model)

		ctx, run := otellix.StartRun(context.Background(), "cutoff-run", otellix.WithRunLimit((costOf(2)+costOf(3))/2))
		defer run.End()

		stream, err := otellix.TraceStream(ctx, &providers.MockProvider{ProviderName: "openai"},
			providers.CallParams{Model: model},
			otellix.WithBudgetConfig(&otellix.BudgetConfig{
				PerUserLimit:          10,
				FallbackAction:        otellix.FallbackBlock,
				Store:                 otellix.NewInMemoryBudgetStore(24 * time.Hour),
				EstimatedOutputTokens: 1,
			}),
			otellix.WithUserID("cutoff-run-user"),
		)
		if err != nil {
			t.Fatalf("stream should start within run limit: %v", err)
		}
		defer func() { _ = stream.Close() }()

		var limitErr *otellix.RunLimitError
		for {
			_, err := stream.Recv()
			if errors.As(err, &limitErr) {
				break
			}
			if errors.Is(err, io.EOF) || err != nil {
				t.Fatalf("expected run limit cutoff error, got %v", err)
			}
		}
		_ = stream.Close()

		if after := errorMetricTotal(t, "openai", model); after != before {
			t.Errorf("%s changed from %v to %v on run limit cutoff, want no increment", legacyErrorsMetric, before, after)
		}
	})
}

func TestStreamErrorSkipsLegacyMetricInGenAIMode(t *testing.T) {
	useSemConv(t, otellix.SemConvGenAI)
	readMetrics(t)

	const startModel = "stream-error-genai-only-start"
	mock := &providers.MockProvider{ProviderName: "openai", Err: errors.New("connection refused")}
	if _, err := otellix.TraceStream(context.Background(), mock, providers.CallParams{Model: startModel}); err == nil {
		t.Fatal("stream started, want error")
	}
	if points := metricPoints(t, legacyErrorsMetric, attribute.Key("model"), startModel); len(points) != 0 {
		t.Errorf("%s recorded in SemConvGenAI mode for start error, want none", legacyErrorsMetric)
	}

	const midModel = "stream-error-genai-only-mid"
	provider := &tokenStreamProvider{events: 1, tokensPerEvent: 1, err: errors.New("connection reset")}
	stream, err := otellix.TraceStream(context.Background(), provider, providers.CallParams{Model: midModel})
	if err != nil {
		t.Fatalf("stream failed to start: %v", err)
	}
	for {
		if _, err := stream.Recv(); err != nil {
			break
		}
	}
	_ = stream.Close()
	if points := metricPoints(t, legacyErrorsMetric, attribute.Key("model"), midModel); len(points) != 0 {
		t.Errorf("%s recorded in SemConvGenAI mode for mid-stream error, want none", legacyErrorsMetric)
	}
}
