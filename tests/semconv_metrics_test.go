package tests

import (
	"context"
	"errors"
	"io"
	"slices"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/anthropic"
	"github.com/oluwajubelo1/otellix/providers/gemini"
	"github.com/oluwajubelo1/otellix/providers/ollama"
	"github.com/oluwajubelo1/otellix/providers/openai"
)

// Otellix's built-in providers send and receive only text.
var (
	_ providers.ModalityReporter = (*anthropic.Provider)(nil)
	_ providers.ModalityReporter = (*gemini.Provider)(nil)
	_ providers.ModalityReporter = (*ollama.Provider)(nil)
	_ providers.ModalityReporter = (*openai.Provider)(nil)
)

// metricPoint is one data point of a counter or histogram.
type metricPoint struct {
	attrs  attribute.Set
	value  float64 // a counter's value, or a histogram's sum
	count  uint64  // a histogram's count
	bounds []float64
}

// metricPoints returns the data points recorded on the metric name whose
// label key has value, so a test reads only its own calls.
func metricPoints(t *testing.T, name string, key attribute.Key, value string) []metricPoint {
	t.Helper()
	var points []metricPoint
	matches := func(attrs attribute.Set) bool {
		v, ok := attrs.Value(key)
		return ok && v.Emit() == value
	}
	for _, sm := range readMetrics(t).ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != name {
				continue
			}
			switch data := m.Data.(type) {
			case metricdata.Sum[int64]:
				for _, dp := range data.DataPoints {
					if matches(dp.Attributes) {
						points = append(points, metricPoint{attrs: dp.Attributes, value: float64(dp.Value)})
					}
				}
			case metricdata.Sum[float64]:
				for _, dp := range data.DataPoints {
					if matches(dp.Attributes) {
						points = append(points, metricPoint{attrs: dp.Attributes, value: dp.Value})
					}
				}
			case metricdata.Histogram[float64]:
				for _, dp := range data.DataPoints {
					if matches(dp.Attributes) {
						points = append(points, metricPoint{attrs: dp.Attributes, value: dp.Sum, count: dp.Count, bounds: dp.Bounds})
					}
				}
			case metricdata.Histogram[int64]:
				for _, dp := range data.DataPoints {
					if matches(dp.Attributes) {
						points = append(points, metricPoint{attrs: dp.Attributes, value: float64(dp.Sum), count: dp.Count, bounds: dp.Bounds})
					}
				}
			}
		}
	}
	return points
}

// onePoint returns the only data point metricPoints finds.
func onePoint(t *testing.T, name string, key attribute.Key, value string) metricPoint {
	t.Helper()
	points := metricPoints(t, name, key, value)
	if len(points) != 1 {
		t.Fatalf("%s: got %d series with %s=%s, want 1", name, len(points), key, value)
	}
	return points[0]
}

func wantLabels(t *testing.T, name string, attrs attribute.Set, want map[string]string) {
	t.Helper()
	for key, value := range want {
		got, ok := attrs.Value(attribute.Key(key))
		if !ok {
			t.Errorf("%s has no %s label, want %q", name, key, value)
		} else if got.Emit() != value {
			t.Errorf("%s label %s = %q, want %q", name, key, got.Emit(), value)
		}
	}
}

const (
	genaiFeature  = attribute.Key("otellix.feature.id")
	duration      = "gen_ai.client.inference.duration"
	inputTokens   = "gen_ai.client.inference.usage.input_tokens"
	outputTokens  = "gen_ai.client.inference.usage.output_tokens"
	cacheRead     = "gen_ai.client.inference.usage.cache_read.input_tokens"
	cacheWrite    = "gen_ai.client.inference.usage.cache_write.input_tokens"
	callInput     = "gen_ai.client.inference.operation.input_tokens"
	callOutput    = "gen_ai.client.inference.operation.output_tokens"
	genaiCost     = "otellix.client.inference.cost.usd"
	genaiUnpriced = "otellix.client.inference.unpriced"
)

// traceForMetrics makes a cached call for feature, for the metrics tests.
func traceForMetrics(t *testing.T, provider providers.Provider, feature string) {
	t.Helper()
	readMetrics(t) // install the reader before the call is recorded
	if _, err := otellix.Trace(context.Background(), provider, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithProjectID("apollo"), otellix.WithFeatureID(feature)); err != nil {
		t.Fatal(err)
	}
}

func TestDupConventionsRecordBothMetricSets(t *testing.T) {
	const feature = "semconv-metrics-dup"
	traceForMetrics(t, &providers.MockProvider{ProviderName: "openai", Result: cachedCall}, feature)

	labels := map[string]string{
		"gen_ai.operation.name":   "chat",
		"gen_ai.provider.name":    "openai",
		"gen_ai.request.model":    "gpt-4o",
		"gen_ai.response.model":   "gpt-4o",
		"otellix.user.attributed": "true",
		"otellix.user.id":         "ada",
		"otellix.project.id":      "apollo",
	}
	for name, want := range map[string]float64{
		inputTokens:  160, // the conventions' input tokens include cached ones
		outputTokens: 20,
		cacheRead:    50,
		cacheWrite:   10,
	} {
		point := onePoint(t, name, genaiFeature, feature)
		if point.value != want {
			t.Errorf("%s = %v, want %v", name, point.value, want)
		}
		wantLabels(t, name, point.attrs, labels)
		// MockProvider doesn't say which modality its tokens are.
		wantLabels(t, name, point.attrs, map[string]string{"gen_ai.token.modality": "unknown"})
	}

	d := onePoint(t, duration, genaiFeature, feature)
	if d.count != 1 {
		t.Errorf("%s count = %d, want 1", duration, d.count)
	}
	if !slices.Equal(d.bounds, []float64{0.01, 0.02, 0.04, 0.08, 0.16, 0.32, 0.64, 1.28, 2.56, 5.12, 10.24, 20.48, 40.96, 81.92}) {
		t.Errorf("%s buckets = %v, want the conventions'", duration, d.bounds)
	}
	wantLabels(t, duration, d.attrs, labels)
	if d.attrs.HasValue("error.type") || d.attrs.HasValue("gen_ai.token.modality") {
		t.Errorf("%s labels %v, want no error.type or gen_ai.token.modality", duration, d.attrs.ToSlice())
	}

	if cost := onePoint(t, genaiCost, genaiFeature, feature); cost.value <= 0 {
		t.Errorf("%s = %v, want the call's cost", genaiCost, cost.value)
	}
	if legacy := onePoint(t, "otellix.llm.tokens.input", "feature_id", feature); legacy.value != 100 {
		t.Errorf("otellix.llm.tokens.input = %v, want 100, without cached tokens", legacy.value)
	}
}

func TestPerCallTokenHistograms(t *testing.T) {
	const feature = "semconv-metrics-per-call"
	traceForMetrics(t, &providers.MockProvider{ProviderName: "openai", Result: cachedCall}, feature)

	for name, want := range map[string]float64{
		callInput:  160, // cached tokens included, as on the input counter
		callOutput: 20,
	} {
		point := onePoint(t, name, genaiFeature, feature)
		if point.count != 1 || point.value != want {
			t.Errorf("%s: %d calls summing to %v, want 1 call of %v", name, point.count, point.value, want)
		}
		if !slices.Equal(point.bounds, []float64{1, 4, 16, 64, 256, 1024, 4096, 16384, 65536, 262144, 1048576, 4194304, 16777216, 67108864}) {
			t.Errorf("%s buckets = %v, want the conventions'", name, point.bounds)
		}
		wantLabels(t, name, point.attrs, map[string]string{
			"gen_ai.operation.name":   "chat",
			"gen_ai.provider.name":    "openai",
			"gen_ai.request.model":    "gpt-4o",
			"gen_ai.response.model":   "gpt-4o",
			"otellix.user.attributed": "true",
		})
		// The conventions leave modality off these histograms, since
		// percentiles across modalities don't add up.
		if point.attrs.HasValue("gen_ai.token.modality") || point.attrs.HasValue("error.type") {
			t.Errorf("%s labels %v, want no gen_ai.token.modality or error.type", name, point.attrs.ToSlice())
		}
	}
}

func TestPerCallTokenHistogramsRecordFailedCalls(t *testing.T) {
	const feature = "semconv-metrics-per-call-error"
	readMetrics(t)
	mock := &providers.MockProvider{ProviderName: "openai", Err: &providers.RateLimitError{Provider: "openai", Err: errors.New("429")}}
	if _, err := otellix.Trace(context.Background(), mock, providers.CallParams{Model: "gpt-4o"}, otellix.WithFeatureID(feature)); err == nil {
		t.Fatal("call succeeded, want its error")
	}

	// A failed call with no usage records 0 tokens, so the histograms count
	// every call, as the duration does.
	for _, name := range []string{callInput, callOutput} {
		point := onePoint(t, name, genaiFeature, feature)
		if point.count != 1 || point.value != 0 {
			t.Errorf("%s: %d calls summing to %v, want 1 call of 0", name, point.count, point.value)
		}
		wantLabels(t, name, point.attrs, map[string]string{"error.type": "rate_limit"})
	}
}

func TestGenAIConventionsRecordOnlyTheirMetrics(t *testing.T) {
	useSemConv(t, otellix.SemConvGenAI)
	const feature = "semconv-metrics-gen-ai"
	traceForMetrics(t, &providers.MockProvider{ProviderName: "openai", Result: cachedCall}, feature)

	onePoint(t, inputTokens, genaiFeature, feature)
	onePoint(t, duration, genaiFeature, feature)
	onePoint(t, callInput, genaiFeature, feature)
	onePoint(t, callOutput, genaiFeature, feature)
	onePoint(t, genaiCost, genaiFeature, feature)
	for _, name := range []string{"otellix.llm.tokens.input", "otellix.llm.cost.usd", "otellix.llm.latency.ms"} {
		if points := metricPoints(t, name, "feature_id", feature); len(points) != 0 {
			t.Errorf("%s recorded, want only the conventions' metrics", name)
		}
	}
}

func TestLegacyConventionsRecordNoGenAIMetrics(t *testing.T) {
	useSemConv(t, otellix.SemConvLegacy)
	const feature = "semconv-metrics-legacy"
	traceForMetrics(t, &providers.MockProvider{ProviderName: "openai", Result: cachedCall}, feature)

	onePoint(t, "otellix.llm.tokens.input", "feature_id", feature)
	for _, name := range []string{inputTokens, duration, callInput, callOutput, genaiCost} {
		if points := metricPoints(t, name, genaiFeature, feature); len(points) != 0 {
			t.Errorf("%s recorded, want only Otellix's original metrics", name)
		}
	}
}

func TestGenAIMetricsLeaveOutZeroTokens(t *testing.T) {
	const feature = "semconv-metrics-zero"
	traceForMetrics(t, &providers.MockProvider{ProviderName: "openai", Result: providers.CallResult{InputTokens: 10, OutputTokens: 5}}, feature)

	onePoint(t, inputTokens, genaiFeature, feature)
	for _, name := range []string{cacheRead, cacheWrite} {
		if points := metricPoints(t, name, genaiFeature, feature); len(points) != 0 {
			t.Errorf("%s recorded for a call with no cached tokens, want nothing", name)
		}
	}
}

// modalProvider is a provider that reports the modality of its tokens.
type modalProvider struct {
	*providers.MockProvider
	modality string
}

func (p modalProvider) TokenModality() string { return p.modality }

func TestGenAIMetricsRecordTheProvidersModality(t *testing.T) {
	for reported, want := range map[string]string{
		"text":  "text",
		"audio": "audio",
		"video": "unknown", // not a modality the conventions name
	} {
		t.Run(reported, func(t *testing.T) {
			feature := "semconv-metrics-modality-" + reported
			mock := &providers.MockProvider{ProviderName: "openai", Result: providers.CallResult{InputTokens: 10, OutputTokens: 5}}
			traceForMetrics(t, modalProvider{mock, reported}, feature)

			point := onePoint(t, outputTokens, genaiFeature, feature)
			wantLabels(t, outputTokens, point.attrs, map[string]string{"gen_ai.token.modality": want})
		})
	}
}

func TestGenAIDurationRecordsTheErrorType(t *testing.T) {
	const feature = "semconv-metrics-error"
	readMetrics(t)
	mock := &providers.MockProvider{ProviderName: "openai", Err: &providers.RateLimitError{Provider: "openai", Err: errors.New("429")}}
	if _, err := otellix.Trace(context.Background(), mock, providers.CallParams{Model: "gpt-4o"}, otellix.WithFeatureID(feature)); err == nil {
		t.Fatal("call succeeded, want its error")
	}

	d := onePoint(t, duration, genaiFeature, feature)
	wantLabels(t, duration, d.attrs, map[string]string{"error.type": "rate_limit", "otellix.user.attributed": "false"})
	for _, name := range []string{inputTokens, outputTokens, genaiCost} {
		if points := metricPoints(t, name, genaiFeature, feature); len(points) != 0 {
			t.Errorf("%s recorded for a call that failed with no usage, want nothing", name)
		}
	}
}

func TestStreamRecordsGenAIMetrics(t *testing.T) {
	const feature = "semconv-metrics-stream"
	readMetrics(t)
	mock := &providers.MockProvider{ProviderName: "anthropic", Result: providers.CallResult{InputTokens: 12, OutputTokens: 5, CacheReadTokens: 8}}
	stream, err := otellix.TraceStream(context.Background(), mock, providers.CallParams{Model: "claude-sonnet-4-5"}, otellix.WithFeatureID(feature))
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
	_ = stream.Close()

	d := onePoint(t, duration, genaiFeature, feature)
	wantLabels(t, duration, d.attrs, map[string]string{"gen_ai.provider.name": "anthropic", "gen_ai.request.model": "claude-sonnet-4-5"})
	if d.attrs.HasValue("gen_ai.response.model") {
		t.Error("a stream recorded gen_ai.response.model, but streams don't report it")
	}
	if in := onePoint(t, inputTokens, genaiFeature, feature); in.value != 20 {
		t.Errorf("%s = %v, want 20", inputTokens, in.value)
	}
	if in := onePoint(t, callInput, genaiFeature, feature); in.count != 1 || in.value != 20 {
		t.Errorf("%s: %d calls summing to %v, want 1 call of 20", callInput, in.count, in.value)
	}
	if out := onePoint(t, callOutput, genaiFeature, feature); out.count != 1 || out.value != 5 {
		t.Errorf("%s: %d calls summing to %v, want 1 call of 5", callOutput, out.count, out.value)
	}
}

func TestStreamThatFailsToStartRecordsItsDuration(t *testing.T) {
	const feature = "semconv-metrics-stream-error"
	readMetrics(t)
	mock := &providers.MockProvider{ProviderName: "openai", Err: errors.New("connection refused")}
	if _, err := otellix.TraceStream(context.Background(), mock, providers.CallParams{Model: "gpt-4o"}, otellix.WithFeatureID(feature)); err == nil {
		t.Fatal("stream started, want its error")
	}

	d := onePoint(t, duration, genaiFeature, feature)
	wantLabels(t, duration, d.attrs, map[string]string{"error.type": "_OTHER"})
	for _, name := range []string{callInput, callOutput} {
		if point := onePoint(t, name, genaiFeature, feature); point.count != 1 || point.value != 0 {
			t.Errorf("%s: %d calls summing to %v, want 1 call of 0", name, point.count, point.value)
		}
	}
}

func TestGenAIMetricsFollowSetMetricLabels(t *testing.T) {
	const feature = "semconv-metrics-labels"
	otellix.SetMetricLabels(otellix.MetricLabels{FeatureID: true})
	t.Cleanup(func() {
		otellix.SetMetricLabels(otellix.MetricLabels{UserID: true, ProjectID: true, FeatureID: true})
	})
	traceForMetrics(t, &providers.MockProvider{ProviderName: "openai", Result: cachedCall}, feature)

	point := onePoint(t, inputTokens, genaiFeature, feature)
	if point.attrs.HasValue("otellix.user.id") || point.attrs.HasValue("otellix.project.id") {
		t.Errorf("labels %v, want no user or project ID with those labels turned off", point.attrs.ToSlice())
	}
	wantLabels(t, inputTokens, point.attrs, map[string]string{"otellix.user.attributed": "true"})
}

func TestUnpricedCallsOnTheGenAIMetric(t *testing.T) {
	const model = "semconv-metrics-unpriced-model"
	readMetrics(t)
	mock := &providers.MockProvider{ProviderName: "gemini"}
	if _, err := otellix.Trace(context.Background(), mock, providers.CallParams{Model: model}); err != nil {
		t.Fatal(err)
	}

	point := onePoint(t, genaiUnpriced, "gen_ai.request.model", model)
	if point.value != 1 {
		t.Errorf("%s = %v, want 1", genaiUnpriced, point.value)
	}
	wantLabels(t, genaiUnpriced, point.attrs, map[string]string{
		"gen_ai.provider.name":  "gcp.gemini",
		"gen_ai.operation.name": "generate_content",
	})
	onePoint(t, "otellix.llm.calls.unpriced", "model", model) // dup mode keeps the original
}
