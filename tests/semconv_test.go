package tests

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
)

// useSemConv records under c for one test, then goes back to the default.
func useSemConv(t *testing.T, c otellix.SemanticConventions) {
	t.Helper()
	otellix.SetSemanticConventions(c)
	t.Cleanup(func() { otellix.SetSemanticConventions(otellix.SemConvDup) })
}

// lastSpan returns the last span recorded, with its attributes by name.
func lastSpan(t *testing.T, recorder *tracetest.SpanRecorder) (sdktrace.ReadOnlySpan, map[string]string) {
	t.Helper()
	ended := recorder.Ended()
	if len(ended) == 0 {
		t.Fatal("no spans recorded")
	}
	span := ended[len(ended)-1]
	attrs := map[string]string{}
	for _, kv := range span.Attributes() {
		attrs[string(kv.Key)] = kv.Value.Emit()
	}
	return span, attrs
}

// cachedCall is a call that read and wrote the prompt cache.
var cachedCall = providers.CallResult{InputTokens: 100, OutputTokens: 20, CacheReadTokens: 50, CacheWriteTokens: 10}

func traceCachedCall(t *testing.T, params providers.CallParams) {
	t.Helper()
	mock := &providers.MockProvider{ProviderName: "openai", Result: cachedCall}
	if _, err := otellix.Trace(context.Background(), mock, params,
		otellix.WithUserID("ada"), otellix.WithProjectID("apollo"), otellix.WithFeatureID("search")); err != nil {
		t.Fatal(err)
	}
}

func wantAttrs(t *testing.T, got, want map[string]string) {
	t.Helper()
	for key, value := range want {
		if got[key] != value {
			t.Errorf("%s = %q, want %q", key, got[key], value)
		}
	}
}

func TestDupConventionsRecordBothNames(t *testing.T) {
	recorder := recordSpans(t)
	traceCachedCall(t, providers.CallParams{Model: "gpt-4o"})

	span, attrs := lastSpan(t, recorder)
	if span.Name() != "llm.call" {
		t.Errorf("span named %q, want llm.call so filters on the name keep working", span.Name())
	}
	wantAttrs(t, attrs, map[string]string{
		"llm.provider":           "openai",
		"llm.model":              "gpt-4o",
		"llm.user_id":            "ada",
		"llm.input_tokens":       "100",
		"llm.cache_read_tokens":  "50",
		"llm.cache_write_tokens": "10",
		"llm.output_tokens":      "20",

		"gen_ai.operation.name":                 "chat",
		"gen_ai.provider.name":                  "openai",
		"gen_ai.request.model":                  "gpt-4o",
		"gen_ai.response.model":                 "gpt-4o",
		"gen_ai.usage.input_tokens":             "160", // the conventions' input tokens include cached ones
		"gen_ai.usage.cache_read.input_tokens":  "50",
		"gen_ai.usage.cache_write.input_tokens": "10",
		"gen_ai.usage.output_tokens":            "20",
		"user.id":                               "ada",
		"otellix.user.id":                       "ada",
		"otellix.project.id":                    "apollo",
		"otellix.feature.id":                    "search",
	})
	if attrs["llm.cost_usd"] == "" || attrs["llm.cost_usd"] != attrs["otellix.cost.usd"] {
		t.Errorf("llm.cost_usd = %q and otellix.cost.usd = %q, want the same cost", attrs["llm.cost_usd"], attrs["otellix.cost.usd"])
	}
	if _, ok := attrs["gen_ai.request.stream"]; ok {
		t.Error("gen_ai.request.stream is set on a call that doesn't stream")
	}
}

func TestGenAIConventionsRecordOnlyTheirNames(t *testing.T) {
	useSemConv(t, otellix.SemConvGenAI)
	recorder := recordSpans(t)
	temperature := 0.2
	traceCachedCall(t, providers.CallParams{Model: "gpt-4o", MaxTokens: 256, Temperature: &temperature})

	span, attrs := lastSpan(t, recorder)
	if span.Name() != "chat gpt-4o" {
		t.Errorf("span named %q, want %q", span.Name(), "chat gpt-4o")
	}
	for key := range attrs {
		if strings.HasPrefix(key, "llm.") {
			t.Errorf("%s recorded, want only the conventions' and otellix.* names", key)
		}
	}
	wantAttrs(t, attrs, map[string]string{
		"gen_ai.operation.name":      "chat",
		"gen_ai.provider.name":       "openai",
		"gen_ai.request.model":       "gpt-4o",
		"gen_ai.request.max_tokens":  "256",
		"gen_ai.request.temperature": "0.2",
		"gen_ai.usage.input_tokens":  "160",
		"gen_ai.usage.output_tokens": "20",
		"user.id":                    "ada",
		"otellix.user.id":            "ada",
		"otellix.user.attributed":    "true",
		"otellix.project.id":         "apollo",
		"otellix.feature.id":         "search",
	})
	if attrs["otellix.cost.usd"] == "" {
		t.Error("otellix.cost.usd not recorded")
	}
}

func TestGenAIConventionsLeaveOutZeroAndUnsetValues(t *testing.T) {
	useSemConv(t, otellix.SemConvGenAI)
	recorder := recordSpans(t)
	mock := &providers.MockProvider{ProviderName: "openai", Result: providers.CallResult{InputTokens: 10, OutputTokens: 5}}
	if _, err := otellix.Trace(context.Background(), mock, providers.CallParams{Model: "gpt-4o"}); err != nil {
		t.Fatal(err)
	}

	_, attrs := lastSpan(t, recorder)
	for _, key := range []string{
		"gen_ai.usage.cache_read.input_tokens",
		"gen_ai.usage.cache_write.input_tokens",
		"gen_ai.request.max_tokens",
		"gen_ai.request.temperature",
		"user.id",
		"otellix.user.id",
		"otellix.project.id",
		"otellix.feature.id",
	} {
		if value, ok := attrs[key]; ok {
			t.Errorf("%s = %q recorded, want it left out", key, value)
		}
	}
	wantAttrs(t, attrs, map[string]string{
		"gen_ai.usage.input_tokens": "10",
		"otellix.user.attributed":   "false",
	})
}

func TestLegacyConventionsRecordOnlyTheOriginalNames(t *testing.T) {
	useSemConv(t, otellix.SemConvLegacy)
	recorder := recordSpans(t)
	traceCachedCall(t, providers.CallParams{Model: "gpt-4o"})

	span, attrs := lastSpan(t, recorder)
	if span.Name() != "llm.call" {
		t.Errorf("span named %q, want llm.call", span.Name())
	}
	for key := range attrs {
		if strings.HasPrefix(key, "gen_ai.") || strings.HasPrefix(key, "otellix.") || key == "user.id" {
			t.Errorf("%s recorded, want only the original llm.* names", key)
		}
	}
	wantAttrs(t, attrs, map[string]string{"llm.input_tokens": "100", "llm.user_id": "ada"})
}

func TestGenAIConventionsNameGemini(t *testing.T) {
	useSemConv(t, otellix.SemConvGenAI)
	recorder := recordSpans(t)
	mock := &providers.MockProvider{ProviderName: "gemini"}
	if _, err := otellix.Trace(context.Background(), mock, providers.CallParams{Model: "gemini-2.5-flash"}); err != nil {
		t.Fatal(err)
	}

	span, attrs := lastSpan(t, recorder)
	if span.Name() != "generate_content gemini-2.5-flash" {
		t.Errorf("span named %q, want %q", span.Name(), "generate_content gemini-2.5-flash")
	}
	wantAttrs(t, attrs, map[string]string{
		"gen_ai.provider.name":  "gcp.gemini",
		"gen_ai.operation.name": "generate_content",
	})
}

func TestErrorTypeRecordsTheErrorsClass(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{"rate limit", &providers.RateLimitError{Provider: "openai", Err: errors.New("429")}, "rate_limit"},
		{"timeout", &providers.TimeoutError{Provider: "openai", Err: context.DeadlineExceeded}, "timeout"},
		{"anything else", errors.New("boom"), "_OTHER"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := recordSpans(t)
			mock := &providers.MockProvider{ProviderName: "openai", Err: tc.err}
			if _, err := otellix.Trace(context.Background(), mock, providers.CallParams{Model: "gpt-4o"}); err == nil {
				t.Fatal("call succeeded, want its error")
			}

			_, attrs := lastSpan(t, recorder)
			wantAttrs(t, attrs, map[string]string{"error.type": tc.want, "llm.error": "true"})
		})
	}
}

// TestBudgetCutoffEventName checks the event on a stream stopped partway
// for its budget.
func TestBudgetCutoffEventName(t *testing.T) {
	for conventions, want := range map[otellix.SemanticConventions]string{
		otellix.SemConvDup:   "budget.aborted",
		otellix.SemConvGenAI: "otellix.budget.aborted",
	} {
		t.Run(string(conventions), func(t *testing.T) {
			useSemConv(t, conventions)
			recorder := recordSpans(t)
			costOf := func(outputTokens int64) float64 {
				return otellix.CalculateCost("openai", "gpt-4o", providers.CallResult{OutputTokens: outputTokens})
			}
			budget := &otellix.BudgetConfig{
				PerUserLimit:          (costOf(2) + costOf(3)) / 2, // room for 2 of the mock's 5 tokens
				FallbackAction:        otellix.FallbackBlock,
				Store:                 otellix.NewInMemoryBudgetStore(time.Hour),
				EstimatedOutputTokens: 1,
			}
			stream, err := otellix.TraceStream(context.Background(), &providers.MockProvider{ProviderName: "openai"},
				providers.CallParams{Model: "gpt-4o"}, otellix.WithUserID("streamer"), otellix.WithBudgetConfig(budget))
			if err != nil {
				t.Fatal(err)
			}
			var exceeded *otellix.BudgetExceededError
			for {
				_, err := stream.Recv()
				if errors.As(err, &exceeded) {
					break
				}
				if err != nil {
					t.Fatalf("got %v, want a BudgetExceededError", err)
				}
			}
			_ = stream.Close()

			span, _ := lastSpan(t, recorder)
			for _, event := range span.Events() {
				if event.Name == want {
					return
				}
			}
			t.Errorf("no %s event on the span, got %v", want, span.Events())
		})
	}
}

func TestBudgetWarningEventName(t *testing.T) {
	for _, tc := range []struct {
		conventions otellix.SemanticConventions
		event       string
		attrs       []string
	}{
		{otellix.SemConvDup, "budget.warning", []string{
			"llm.user_id", "llm.project_id", "llm.budget_remaining",
			"otellix.user.id", "otellix.project.id", "otellix.budget.remaining",
		}},
		{otellix.SemConvGenAI, "otellix.budget.warning", []string{"otellix.user.id", "otellix.project.id", "otellix.budget.remaining"}},
	} {
		t.Run(string(tc.conventions), func(t *testing.T) {
			useSemConv(t, tc.conventions)
			recorder := recordSpans(t)
			ctx, budget := overBudget(otellix.FallbackNotify, &exceededCalls{})
			if _, err := otellix.Trace(ctx, &providers.MockProvider{ProviderName: "openai"}, providers.CallParams{Model: "gpt-4o"},
				otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget)); err != nil {
				t.Fatal(err)
			}

			span, _ := lastSpan(t, recorder)
			var found bool
			for _, event := range span.Events() {
				if event.Name != tc.event {
					continue
				}
				found = true
				got := map[string]bool{}
				for _, kv := range event.Attributes {
					got[string(kv.Key)] = true
				}
				if len(got) != len(tc.attrs) {
					t.Errorf("event has attributes %v, want %v", got, tc.attrs)
				}
				for _, key := range tc.attrs {
					if !got[key] {
						t.Errorf("event has no %s", key)
					}
				}
			}
			if !found {
				t.Errorf("no %s event on the span", tc.event)
			}
		})
	}
}

func TestStreamRecordsTheConventionsNames(t *testing.T) {
	useSemConv(t, otellix.SemConvGenAI)
	recorder := recordSpans(t)
	mock := &providers.MockProvider{ProviderName: "anthropic", Result: providers.CallResult{InputTokens: 12, OutputTokens: 5, CacheReadTokens: 8}}
	stream, err := otellix.TraceStream(context.Background(), mock, providers.CallParams{Model: "claude-sonnet-4-5"})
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
	if err := stream.Close(); err != nil {
		t.Fatal(err)
	}

	span, attrs := lastSpan(t, recorder)
	if span.Name() != "chat claude-sonnet-4-5" {
		t.Errorf("span named %q, want %q", span.Name(), "chat claude-sonnet-4-5")
	}
	wantAttrs(t, attrs, map[string]string{
		"gen_ai.provider.name":                 "anthropic",
		"gen_ai.request.stream":                "true",
		"gen_ai.usage.input_tokens":            "20",
		"gen_ai.usage.cache_read.input_tokens": "8",
		"gen_ai.usage.output_tokens":           "5",
	})
}

func TestSetSemanticConventionsIgnoresUnknownValues(t *testing.T) {
	useSemConv(t, otellix.SemConvGenAI)
	var reported []error
	previous := otel.GetErrorHandler()
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { reported = append(reported, err) }))
	t.Cleanup(func() { otel.SetErrorHandler(previous) })

	otellix.SetSemanticConventions("genai")
	if len(reported) != 1 {
		t.Errorf("an unknown value reported %d errors, want 1", len(reported))
	}

	recorder := recordSpans(t)
	if _, err := otellix.Trace(context.Background(), &providers.MockProvider{ProviderName: "openai"}, providers.CallParams{Model: "gpt-4o"}); err != nil {
		t.Fatal(err)
	}
	if span, _ := lastSpan(t, recorder); span.Name() != "chat gpt-4o" {
		t.Errorf("span named %q, want the GenAI conventions still in force", span.Name())
	}
}
