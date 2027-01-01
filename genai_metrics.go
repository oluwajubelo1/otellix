package otellix

import (
	"context"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"

	"github.com/oluwajubelo1/otellix/internal/semconv"
	"github.com/oluwajubelo1/otellix/providers"
)

// The OpenTelemetry GenAI conventions' metrics, and Otellix's own metrics
// with the conventions' labels. They are recorded when the semantic
// conventions mode records the conventions' names: see
// SetSemanticConventions.
var (
	genaiDuration           metric.Float64Histogram
	genaiInputTokens        metric.Int64Counter
	genaiOutputTokens       metric.Int64Counter
	genaiCacheReadTokens    metric.Int64Counter
	genaiCacheWriteTokens   metric.Int64Counter
	genaiCallInputTokens    metric.Int64Histogram
	genaiCallOutputTokens   metric.Int64Histogram
	genaiTimeToFirstChunk   metric.Float64Histogram
	genaiTimePerOutputChunk metric.Float64Histogram
	genaiCost               metric.Float64Counter
	genaiUnpriced           metric.Int64Counter
)

// initGenAIMetrics creates the instruments above. initMetrics calls it once.
func initGenAIMetrics(meter metric.Meter) {
	genaiDuration, _ = meter.Float64Histogram(semconv.MetricInferenceDuration,
		metric.WithDescription("GenAI client inference operation duration."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(semconv.DurationBuckets...),
	)
	genaiInputTokens, _ = meter.Int64Counter(semconv.MetricUsageInputTokens,
		metric.WithDescription("The number of input (prompt) tokens used, including cached tokens."),
		metric.WithUnit("{token}"),
	)
	genaiOutputTokens, _ = meter.Int64Counter(semconv.MetricUsageOutputTokens,
		metric.WithDescription("The number of output (completion) tokens used, including reasoning tokens."),
		metric.WithUnit("{token}"),
	)
	genaiCacheReadTokens, _ = meter.Int64Counter(semconv.MetricUsageCacheReadTokens,
		metric.WithDescription("The number of input tokens served from a provider-managed cache."),
		metric.WithUnit("{token}"),
	)
	genaiCacheWriteTokens, _ = meter.Int64Counter(semconv.MetricUsageCacheWriteTokens,
		metric.WithDescription("The number of input tokens written to a provider-managed cache."),
		metric.WithUnit("{token}"),
	)
	genaiCallInputTokens, _ = meter.Int64Histogram(semconv.MetricOperationInputTokens,
		metric.WithDescription("The number of input (prompt) tokens used per inference operation, including cached tokens."),
		metric.WithUnit("{token}"),
		metric.WithExplicitBucketBoundaries(semconv.TokenBuckets...),
	)
	genaiCallOutputTokens, _ = meter.Int64Histogram(semconv.MetricOperationOutputTokens,
		metric.WithDescription("The number of output (completion) tokens used per inference operation, including reasoning tokens."),
		metric.WithUnit("{token}"),
		metric.WithExplicitBucketBoundaries(semconv.TokenBuckets...),
	)
	genaiTimeToFirstChunk, _ = meter.Float64Histogram(semconv.MetricTimeToFirstChunk,
		metric.WithDescription("Time from the start of a streaming inference operation to the first chunk in its response."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(semconv.TimeToFirstChunkBuckets...),
	)
	genaiTimePerOutputChunk, _ = meter.Float64Histogram(semconv.MetricTimePerOutputChunk,
		metric.WithDescription("Time between consecutive chunks in a streaming inference response."),
		metric.WithUnit("s"),
		metric.WithExplicitBucketBoundaries(semconv.TimeToFirstChunkBuckets...),
	)
	genaiCost, _ = meter.Float64Counter(semconv.MetricCostUSD,
		metric.WithDescription("Cost of LLM calls in US dollars, from Otellix's pricing table."),
		metric.WithUnit("USD"),
	)
	genaiUnpriced, _ = meter.Int64Counter(semconv.MetricUnpriced,
		metric.WithDescription("Calls to models with no pricing, whose cost counts as $0 unless BudgetConfig.UnpricedModelPrice is set."),
		metric.WithUnit("{call}"),
	)
}

// tokenModality returns the gen_ai.token.modality of the tokens provider
// counts.
func tokenModality(provider providers.Provider) string {
	if r, ok := provider.(providers.ModalityReporter); ok {
		return semconv.ModalityFor(r.TokenModality())
	}
	return semconv.ModalityUnknown
}

// serverAddress returns the server.address and server.port reported by provider.
func serverAddress(provider providers.Provider) (string, int) {
	if r, ok := provider.(providers.ServerAddressReporter); ok {
		return r.ServerAddress()
	}
	return "", 0
}

// genaiMetricAttributes returns the labels shared by a call's GenAI metrics:
// the conventions' labels, and Otellix's attribution labels that
// SetMetricLabels turns on. responseModel is the model the provider says
// answered, if any. Empty values are left out.
func genaiMetricAttributes(cfg *Config, responseModel string) []attribute.KeyValue {
	attrs := []attribute.KeyValue{
		attribute.String(semconv.OperationName, semconv.OperationFor(cfg.Provider)),
		attribute.String(semconv.ProviderName, semconv.ProviderNameFor(cfg.Provider)),
		attribute.Bool(semconv.UserAttributed, cfg.UserID != ""),
	}
	if cfg.Model != "" {
		attrs = append(attrs, attribute.String(semconv.RequestModel, cfg.Model))
	}
	if responseModel != "" {
		attrs = append(attrs, attribute.String(semconv.ResponseModel, responseModel))
	}
	if cfg.serverAddress != "" {
		attrs = append(attrs, attribute.String(semconv.ServerAddress, cfg.serverAddress))
		if cfg.serverPort > 0 {
			attrs = append(attrs, attribute.Int(semconv.ServerPort, cfg.serverPort))
		}
	}
	labels := currentMetricLabels()
	if labels.FeatureID && cfg.FeatureID != "" {
		attrs = append(attrs, attribute.String(semconv.FeatureID, cfg.FeatureID))
	}
	if labels.UserID && cfg.UserID != "" {
		attrs = append(attrs, attribute.String(semconv.UserIDOtellix, cfg.UserID))
	}
	if labels.ProjectID && cfg.ProjectID != "" {
		attrs = append(attrs, attribute.String(semconv.ProjectID, cfg.ProjectID))
	}
	return attrs
}

// recordGenAIMetrics records a finished call on the GenAI metrics, if the
// semantic conventions mode records them. err is the error the call failed
// with, if it did. usage holds the tokens counted, even for a failed call,
// since the conventions count the tokens of failed calls too.
func recordGenAIMetrics(ctx context.Context, cfg *Config, usage providers.CallResult, responseModel string, elapsed time.Duration, err error, costUSD float64) {
	if !semconv.Current().EmitsGenAI() {
		return
	}
	attrs := genaiMetricAttributes(cfg, responseModel)
	// The conventions count cached tokens as input tokens, which Otellix
	// counts apart.
	input := usage.InputTokens + usage.CacheReadTokens + usage.CacheWriteTokens

	// The duration and the per-call token histograms are recorded for every
	// call, failed ones included, with the error's type. A call with no
	// usage records 0 tokens.
	callAttrs := attrs
	if err != nil {
		callAttrs = append(callAttrs[:len(callAttrs):len(callAttrs)],
			attribute.String(semconv.ErrorType, errorType(err)))
	}
	genaiDuration.Record(ctx, elapsed.Seconds(), metric.WithAttributes(callAttrs...))
	genaiCallInputTokens.Record(ctx, input, metric.WithAttributes(callAttrs...))
	genaiCallOutputTokens.Record(ctx, usage.OutputTokens, metric.WithAttributes(callAttrs...))

	// The token counters record only counts above 0, by modality.
	modality := cfg.tokenModality
	if modality == "" {
		modality = semconv.ModalityUnknown
	}
	tokenAttrs := metric.WithAttributes(append(attrs[:len(attrs):len(attrs)],
		attribute.String(semconv.TokenModality, modality))...)
	addTokens := func(counter metric.Int64Counter, tokens int64) {
		if tokens > 0 {
			counter.Add(ctx, tokens, tokenAttrs)
		}
	}
	addTokens(genaiInputTokens, input)
	addTokens(genaiOutputTokens, usage.OutputTokens)
	addTokens(genaiCacheReadTokens, usage.CacheReadTokens)
	addTokens(genaiCacheWriteTokens, usage.CacheWriteTokens)

	if err == nil || costUSD > 0 {
		genaiCost.Add(ctx, costUSD, metric.WithAttributes(attrs...))
	}
}

// recordTimeToFirstChunk records how long a stream took to send its first
// chunk, if the semantic conventions mode records the conventions' names.
// The conventions record it without an error type, since the chunk arrived
// whatever happens to the stream after it, and without a response model,
// which streams don't report.
func recordTimeToFirstChunk(ctx context.Context, cfg *Config, elapsed time.Duration) {
	if !semconv.Current().EmitsGenAI() {
		return
	}
	genaiTimeToFirstChunk.Record(ctx, elapsed.Seconds(), metric.WithAttributes(genaiMetricAttributes(cfg, "")...))
}

// recordTimePerOutputChunk records the time between two chunks of a stream,
// for every chunk after the first, if the semantic conventions mode records
// the conventions' names. Like time to first chunk, it carries no error type
// and no response model, because a chunk arrives whatever happens after it
// and streams don't report a model.
func recordTimePerOutputChunk(ctx context.Context, cfg *Config, elapsed time.Duration) {
	if !semconv.Current().EmitsGenAI() {
		return
	}
	genaiTimePerOutputChunk.Record(ctx, elapsed.Seconds(), metric.WithAttributes(genaiMetricAttributes(cfg, "")...))
}
