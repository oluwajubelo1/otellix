package tests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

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
	_ providers.ModalityReporter      = (*anthropic.Provider)(nil)
	_ providers.ModalityReporter      = (*gemini.Provider)(nil)
	_ providers.ModalityReporter      = (*ollama.Provider)(nil)
	_ providers.ModalityReporter      = (*openai.Provider)(nil)
	_ providers.ServerAddressReporter = (*ollama.Provider)(nil)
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

const timeToFirstChunk = "gen_ai.client.inference.time_to_first_chunk"
const timePerOutputChunk = "gen_ai.client.inference.time_per_output_chunk"

// chunkStream returns its events in turn, pausing before the one at
// pauseAt, then ends with err, or io.EOF if err is nil.
type chunkStream struct {
	events  []providers.StreamEvent
	pauseAt int
	pause   time.Duration
	err     error
	sent    int
}

func (s *chunkStream) Recv() (providers.StreamEvent, error) {
	if s.sent == len(s.events) {
		if s.err != nil {
			return providers.StreamEvent{}, s.err
		}
		return providers.StreamEvent{}, io.EOF
	}
	if s.sent == s.pauseAt {
		time.Sleep(s.pause)
	}
	s.sent++
	return s.events[s.sent-1], nil
}

func (s *chunkStream) Close() error { return nil }

// chunkStreamProvider is an "openai" provider whose streams take connect to
// start, then return stream's events.
type chunkStreamProvider struct {
	providers.MockProvider
	connect time.Duration
	stream  chunkStream
}

func (p *chunkStreamProvider) Name() string { return "openai" }

func (p *chunkStreamProvider) Stream(context.Context, providers.CallParams) (providers.Stream, error) {
	time.Sleep(p.connect)
	stream := p.stream
	return &stream, nil
}

// streamForFeature streams from provider for feature, reads the stream to
// its end and returns the error it ended with, other than io.EOF.
func streamForFeature(t *testing.T, provider providers.Provider, feature string) error {
	t.Helper()
	readMetrics(t) // install the reader before the stream is recorded
	stream, err := otellix.TraceStream(context.Background(), provider, providers.CallParams{Model: "gpt-4o"}, otellix.WithFeatureID(feature))
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	for {
		if _, err := stream.Recv(); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}

func TestStreamRecordsTimeToFirstChunk(t *testing.T) {
	const feature = "semconv-metrics-first-chunk"
	spans := recordSpans(t)
	// The stream takes 20ms to start and 30ms more to send its first token.
	// The event before it has only usage, as Anthropic's message_start does,
	// which the conventions don't count as a chunk.
	provider := &chunkStreamProvider{connect: 20 * time.Millisecond, stream: chunkStream{
		events: []providers.StreamEvent{
			{InputTokens: 12},
			{Token: "Hel"},
			{Token: "lo"},
			{OutputTokens: 2},
		},
		pauseAt: 1,
		pause:   30 * time.Millisecond,
	}}
	if err := streamForFeature(t, provider, feature); err != nil {
		t.Fatal(err)
	}

	point := onePoint(t, timeToFirstChunk, genaiFeature, feature)
	if point.count != 1 || point.value < 0.05 {
		t.Errorf("%s: %d streams taking %vs, want 1 taking at least 0.05s, from the stream's start", timeToFirstChunk, point.count, point.value)
	}
	if d := onePoint(t, duration, genaiFeature, feature); point.value > d.value {
		t.Errorf("%s = %vs, more than the stream's whole duration, %vs", timeToFirstChunk, point.value, d.value)
	}
	if !slices.Equal(point.bounds, []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}) {
		t.Errorf("%s buckets = %v, want the conventions'", timeToFirstChunk, point.bounds)
	}
	wantLabels(t, timeToFirstChunk, point.attrs, map[string]string{
		"gen_ai.operation.name": "chat",
		"gen_ai.provider.name":  "openai",
		"gen_ai.request.model":  "gpt-4o",
	})
	for _, label := range []attribute.Key{"gen_ai.response.model", "error.type", "gen_ai.token.modality"} {
		if point.attrs.HasValue(label) {
			t.Errorf("%s has a %s label, want none", timeToFirstChunk, label)
		}
	}

	onSpan, err := strconv.ParseFloat(spanAttr(t, spans, "gen_ai.response.time_to_first_chunk"), 64)
	if err != nil || onSpan != point.value {
		t.Errorf("span's gen_ai.response.time_to_first_chunk = %v (%v), want the metric's %v", onSpan, err, point.value)
	}
}

func TestTimeToFirstChunkIsRecordedOnceEvenIfTheStreamFailsAfterIt(t *testing.T) {
	const feature = "semconv-metrics-first-chunk-then-error"
	provider := &chunkStreamProvider{stream: chunkStream{
		events: []providers.StreamEvent{{Token: "Hel"}, {Token: "lo"}},
		err:    errors.New("connection reset"),
	}}
	if err := streamForFeature(t, provider, feature); err == nil {
		t.Fatal("the stream ended with io.EOF, want its error")
	}

	// The chunk arrived, so it's recorded, without the error the stream
	// ended with, which the duration records.
	point := onePoint(t, timeToFirstChunk, genaiFeature, feature)
	if point.count != 1 || point.attrs.HasValue("error.type") {
		t.Errorf("%s: %d streams with labels %v, want 1 with no error.type", timeToFirstChunk, point.count, point.attrs.ToSlice())
	}
	wantLabels(t, duration, onePoint(t, duration, genaiFeature, feature).attrs, map[string]string{"error.type": "_OTHER"})
}

func TestTimeToFirstChunkIsOnlyForStreamsThatSendOne(t *testing.T) {
	for name, call := range map[string]func(t *testing.T, feature string){
		"a call that doesn't stream": func(t *testing.T, feature string) {
			traceForMetrics(t, &providers.MockProvider{ProviderName: "openai", Result: cachedCall}, feature)
		},
		"a stream with only usage": func(t *testing.T, feature string) {
			provider := &chunkStreamProvider{stream: chunkStream{events: []providers.StreamEvent{{InputTokens: 12}}}}
			if err := streamForFeature(t, provider, feature); err != nil {
				t.Fatal(err)
			}
		},
		"a stream that fails before its first chunk": func(t *testing.T, feature string) {
			provider := &chunkStreamProvider{stream: chunkStream{
				events: []providers.StreamEvent{{InputTokens: 12}},
				err:    errors.New("connection reset"),
			}}
			if err := streamForFeature(t, provider, feature); err == nil {
				t.Fatal("the stream ended with io.EOF, want its error")
			}
		},
		"a stream that fails to start": func(t *testing.T, feature string) {
			mock := &providers.MockProvider{ProviderName: "openai", Err: errors.New("connection refused")}
			if err := streamForFeature(t, mock, feature); err == nil {
				t.Fatal("the stream started, want its error")
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			feature := "semconv-metrics-no-first-chunk-" + strings.ReplaceAll(name, " ", "-")
			spans := recordSpans(t)
			call(t, feature)

			onePoint(t, duration, genaiFeature, feature) // the call was recorded
			if points := metricPoints(t, timeToFirstChunk, genaiFeature, feature); len(points) != 0 {
				t.Errorf("%s recorded, want nothing without a chunk", timeToFirstChunk)
			}
			if got := spanAttr(t, spans, "gen_ai.response.time_to_first_chunk"); got != "" {
				t.Errorf("span's gen_ai.response.time_to_first_chunk = %s, want it left out", got)
			}
		})
	}
}

func TestLegacyConventionsRecordNoTimeToFirstChunk(t *testing.T) {
	useSemConv(t, otellix.SemConvLegacy)
	const feature = "semconv-metrics-first-chunk-legacy"
	spans := recordSpans(t)
	provider := &chunkStreamProvider{stream: chunkStream{events: []providers.StreamEvent{{Token: "Hello"}}}}
	if err := streamForFeature(t, provider, feature); err != nil {
		t.Fatal(err)
	}

	if points := metricPoints(t, timeToFirstChunk, genaiFeature, feature); len(points) != 0 {
		t.Errorf("%s recorded, want only Otellix's original metrics", timeToFirstChunk)
	}
	if got := spanAttr(t, spans, "gen_ai.response.time_to_first_chunk"); got != "" {
		t.Errorf("span's gen_ai.response.time_to_first_chunk = %s, want only the original names", got)
	}
}

func TestStreamRecordsTimePerOutputChunk(t *testing.T) {
	const feature = "semconv-metrics-per-output-chunk"
	provider := &chunkStreamProvider{stream: chunkStream{
		events: []providers.StreamEvent{
			{InputTokens: 12}, // usage only, not a chunk
			{Token: "Hel"},
			{Token: "lo"},
			{Token: "!"},
			{OutputTokens: 3},
		},
		pauseAt: 2,
		pause:   30 * time.Millisecond,
	}}
	if err := streamForFeature(t, provider, feature); err != nil {
		t.Fatal(err)
	}

	point := onePoint(t, timePerOutputChunk, genaiFeature, feature)
	if point.count != 2 {
		t.Errorf("%s: count = %d, want 2 chunks after the first", timePerOutputChunk, point.count)
	}
	if point.value < 0.03 {
		t.Errorf("%s sum = %v, want at least the 30ms gap between chunks", timePerOutputChunk, point.value)
	}
	if d := onePoint(t, duration, genaiFeature, feature); point.value > d.value {
		t.Errorf("%s sum = %v, more than the stream's whole duration %v", timePerOutputChunk, point.value, d.value)
	}
	if !slices.Equal(point.bounds, []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}) {
		t.Errorf("%s buckets = %v, want the conventions'", timePerOutputChunk, point.bounds)
	}
	wantLabels(t, timePerOutputChunk, point.attrs, map[string]string{
		"gen_ai.operation.name": "chat",
		"gen_ai.provider.name":  "openai",
		"gen_ai.request.model":  "gpt-4o",
	})
	for _, label := range []attribute.Key{"gen_ai.response.model", "error.type", "gen_ai.token.modality"} {
		if point.attrs.HasValue(label) {
			t.Errorf("%s has a %s label, want none", timePerOutputChunk, label)
		}
	}
}

type serverAddressProvider struct {
	providers.MockProvider
	address string
	port    int
}

func (p *serverAddressProvider) ServerAddress() (string, int) {
	return p.address, p.port
}

func TestOllamaRecordsServerAddressAndPort(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"model":             "llama3",
			"message":           map[string]string{"role": "assistant", "content": "Hello"},
			"prompt_eval_count": 10,
			"eval_count":        20,
		})
	}))
	defer server.Close()

	host, portStr, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	wantLabelsMap := map[string]string{
		"server.address": host,
		"server.port":    portStr,
	}

	const feature = "semconv-metrics-ollama-server-addr"
	readMetrics(t)
	spans := recordSpans(t)
	p := ollama.New(ollama.WithBaseURL(server.URL))
	if _, err := otellix.Trace(context.Background(), p, providers.CallParams{Model: "llama3"}, otellix.WithFeatureID(feature)); err != nil {
		t.Fatal(err)
	}

	_, attrs := lastSpan(t, spans)
	wantAttrs(t, attrs, wantLabelsMap)
	span, _ := lastSpan(t, spans)
	var sawIntPort bool
	for _, kv := range span.Attributes() {
		if string(kv.Key) == "server.port" {
			sawIntPort = kv.Value.Type() == attribute.INT64
		}
	}
	if !sawIntPort {
		t.Errorf("span server.port is not an int64 attribute")
	}

	for _, name := range []string{duration, inputTokens, outputTokens, callInput, callOutput, genaiCost} {
		point := onePoint(t, name, genaiFeature, feature)
		wantLabels(t, name, point.attrs, wantLabelsMap)
		if v, ok := point.attrs.Value("server.port"); !ok || v.Type() != attribute.INT64 {
			t.Errorf("%s server.port label type = %v (present=%v), want INT64", name, v.Type(), ok)
		}
	}
}

func TestOllamaStreamRecordsServerAddressAndPort(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		_, _ = fmt.Fprintln(w, `{"message": {"content": "Hel"}, "done": false}`)
		_, _ = fmt.Fprintln(w, `{"message": {"content": "lo"}, "done": false}`)
		_, _ = fmt.Fprintln(w, `{"message": {"content": ""}, "done": true, "prompt_eval_count": 10, "eval_count": 20}`)
	}))
	defer server.Close()

	host, portStr, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	wantLabelsMap := map[string]string{
		"server.address": host,
		"server.port":    portStr,
	}

	const feature = "semconv-metrics-ollama-stream-server-addr"
	readMetrics(t)
	spans := recordSpans(t)
	p := ollama.New(ollama.WithBaseURL(server.URL))
	stream, err := otellix.TraceStream(context.Background(), p, providers.CallParams{Model: "llama3"}, otellix.WithFeatureID(feature))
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

	_, attrs := lastSpan(t, spans)
	wantAttrs(t, attrs, wantLabelsMap)
	for _, name := range []string{duration, inputTokens, outputTokens, timeToFirstChunk, timePerOutputChunk} {
		point := onePoint(t, name, genaiFeature, feature)
		wantLabels(t, name, point.attrs, wantLabelsMap)
	}
}

func TestServerAddressOmittedWhenUnreportedOrLegacy(t *testing.T) {
	t.Run("provider without ServerAddressReporter", func(t *testing.T) {
		const feature = "semconv-metrics-no-server-addr"
		spans := recordSpans(t)
		traceForMetrics(t, &providers.MockProvider{ProviderName: "openai", Result: cachedCall}, feature)

		_, attrs := lastSpan(t, spans)
		for _, key := range []string{"server.address", "server.port"} {
			if _, ok := attrs[key]; ok {
				t.Errorf("span has %s, want it left out", key)
			}
		}
		for _, name := range []string{duration, inputTokens, outputTokens, callInput, callOutput, genaiCost} {
			point := onePoint(t, name, genaiFeature, feature)
			if point.attrs.HasValue("server.address") || point.attrs.HasValue("server.port") {
				t.Errorf("%s has server attributes %v, want none", name, point.attrs.ToSlice())
			}
		}
	})

	t.Run("empty address suppresses port", func(t *testing.T) {
		const feature = "semconv-metrics-empty-server-addr"
		spans := recordSpans(t)
		p := &serverAddressProvider{
			MockProvider: providers.MockProvider{ProviderName: "custom", Result: cachedCall},
			address:      "",
			port:         8080,
		}
		traceForMetrics(t, p, feature)

		_, attrs := lastSpan(t, spans)
		if _, ok := attrs["server.address"]; ok {
			t.Errorf("span has server.address, want it left out")
		}
		if _, ok := attrs["server.port"]; ok {
			t.Errorf("span has server.port, want it left out when address is empty")
		}
		point := onePoint(t, duration, genaiFeature, feature)
		if point.attrs.HasValue("server.address") || point.attrs.HasValue("server.port") {
			t.Errorf("%s has server attributes %v, want none", duration, point.attrs.ToSlice())
		}
	})

	t.Run("address without port omits port", func(t *testing.T) {
		const feature = "semconv-metrics-server-addr-no-port"
		spans := recordSpans(t)
		p := &serverAddressProvider{
			MockProvider: providers.MockProvider{ProviderName: "custom", Result: cachedCall},
			address:      "ollama.internal",
			port:         0,
		}
		traceForMetrics(t, p, feature)

		_, attrs := lastSpan(t, spans)
		wantAttrs(t, attrs, map[string]string{"server.address": "ollama.internal"})
		if _, ok := attrs["server.port"]; ok {
			t.Errorf("span has server.port, want it left out when port is 0")
		}
		point := onePoint(t, duration, genaiFeature, feature)
		wantLabels(t, duration, point.attrs, map[string]string{"server.address": "ollama.internal"})
		if point.attrs.HasValue("server.port") {
			t.Errorf("%s has server.port, want it left out when port is 0", duration)
		}
	})

	t.Run("legacy mode omits both", func(t *testing.T) {
		useSemConv(t, otellix.SemConvLegacy)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"model":             "llama3",
				"message":           map[string]string{"role": "assistant", "content": "Hello"},
				"prompt_eval_count": 10,
				"eval_count":        20,
			})
		}))
		defer server.Close()

		const feature = "semconv-metrics-server-addr-legacy"
		readMetrics(t)
		spans := recordSpans(t)
		p := ollama.New(ollama.WithBaseURL(server.URL))
		if _, err := otellix.Trace(context.Background(), p, providers.CallParams{Model: "llama3"}, otellix.WithFeatureID(feature)); err != nil {
			t.Fatal(err)
		}

		_, attrs := lastSpan(t, spans)
		for _, key := range []string{"server.address", "server.port"} {
			if _, ok := attrs[key]; ok {
				t.Errorf("legacy span has %s, want it left out", key)
			}
		}
		if points := metricPoints(t, duration, genaiFeature, feature); len(points) != 0 {
			t.Errorf("legacy mode recorded %s, want none", duration)
		}
	})
}
