package otellix

import (
	"errors"

	"go.opentelemetry.io/otel/attribute"

	"github.com/oluwajubelo1/otellix/internal/semconv"
	"github.com/oluwajubelo1/otellix/providers"
)

// SemanticConventions selects the names Otellix records on spans and
// metrics. See SetSemanticConventions.
type SemanticConventions string

const (
	// SemConvLegacy records only Otellix's original llm.* attribute names and
	// otellix.llm.* metrics, as Otellix did before v1.12.0.
	SemConvLegacy SemanticConventions = SemanticConventions(semconv.Legacy)

	// SemConvDup records both the original names and the names of the
	// OpenTelemetry GenAI semantic conventions, on spans and as two sets of
	// metrics. It is the default, so dashboards and queries built on the
	// original names keep working while you move to the new ones.
	SemConvDup SemanticConventions = SemanticConventions(semconv.Dup)

	// SemConvGenAI records only the GenAI semantic conventions' names, such
	// as gen_ai.provider.name and gen_ai.usage.input_tokens, with otellix.*
	// names for what the conventions don't cover, such as cost and budgets.
	// Spans are named as the conventions name them, such as "chat gpt-4o",
	// and the metrics are the conventions' gen_ai.client.inference.*
	// metrics, with Otellix's otellix.client.inference.* metrics for cost
	// and unpriced calls.
	SemConvGenAI SemanticConventions = SemanticConventions(semconv.GenAI)
)

// GenAISemConvVersion is the version of the OpenTelemetry GenAI semantic
// conventions (github.com/open-telemetry/semantic-conventions-genai) whose
// names Otellix records. The conventions are still in development, so their
// names can change between versions.
const GenAISemConvVersion = semconv.Version

// SetSemanticConventions chooses the names Otellix records on spans and
// metrics, for every call from then on. Without it, the OTELLIX_SEMCONV environment
// variable chooses ("legacy", "dup" or "gen_ai"), and without that, Otellix
// records both sets of names (SemConvDup).
//
// Call it once, when your application starts. An unknown value is reported
// through the OpenTelemetry error handler and ignored.
func SetSemanticConventions(c SemanticConventions) {
	semconv.Set(semconv.Mode(c))
}

// callStartAttributes returns the attributes a call's span starts with.
func callStartAttributes(cfg *Config, params providers.CallParams, stream bool) []attribute.KeyValue {
	mode := semconv.Current()
	var attrs []attribute.KeyValue
	if mode.EmitsLegacy() {
		attrs = append(attrs,
			attribute.String("llm.provider", cfg.Provider),
			attribute.String("llm.model", cfg.Model),
			attribute.String("llm.feature_id", cfg.FeatureID),
			attribute.String("llm.user_id", cfg.UserID),
			attribute.String("llm.project_id", cfg.ProjectID),
			attribute.Bool("llm.user_attributed", cfg.UserID != ""),
		)
	}
	if !mode.EmitsGenAI() {
		return attrs
	}

	attrs = append(attrs,
		attribute.String(semconv.OperationName, semconv.OperationFor(cfg.Provider)),
		attribute.String(semconv.ProviderName, semconv.ProviderNameFor(cfg.Provider)),
		attribute.Bool(semconv.UserAttributed, cfg.UserID != ""),
	)
	if cfg.Model != "" {
		attrs = append(attrs, attribute.String(semconv.RequestModel, cfg.Model))
	}
	if params.MaxTokens > 0 {
		attrs = append(attrs, attribute.Int(semconv.RequestMaxTokens, params.MaxTokens))
	}
	if params.Temperature != nil {
		attrs = append(attrs, attribute.Float64(semconv.RequestTemperature, *params.Temperature))
	}
	if stream {
		// The conventions leave this unset on calls that don't stream.
		attrs = append(attrs, attribute.Bool(semconv.RequestStream, true))
	}
	if cfg.FeatureID != "" {
		attrs = append(attrs, attribute.String(semconv.FeatureID, cfg.FeatureID))
	}
	if cfg.UserID != "" {
		attrs = append(attrs,
			attribute.String(semconv.UserIDOtellix, cfg.UserID),
			attribute.String(semconv.UserID, cfg.UserID),
		)
	}
	if cfg.ProjectID != "" {
		attrs = append(attrs, attribute.String(semconv.ProjectID, cfg.ProjectID))
	}
	return attrs
}

// callUsageAttributes returns the attributes recording what a call used
// and cost. responseModel is the model the provider says answered, if any.
func callUsageAttributes(usage providers.CallResult, responseModel string, latencyMs, costUSD float64) []attribute.KeyValue {
	mode := semconv.Current()
	var attrs []attribute.KeyValue
	if mode.EmitsLegacy() {
		attrs = append(attrs,
			attribute.Int64("llm.input_tokens", usage.InputTokens),
			attribute.Int64("llm.output_tokens", usage.OutputTokens),
			attribute.Int64("llm.cache_read_tokens", usage.CacheReadTokens),
			attribute.Int64("llm.cache_write_tokens", usage.CacheWriteTokens),
			attribute.Float64("llm.latency_ms", latencyMs),
			attribute.Float64("llm.cost_usd", costUSD),
		)
	}
	if !mode.EmitsGenAI() {
		return attrs
	}

	// Otellix counts cached tokens apart from input tokens, because they're
	// priced apart. The conventions' input tokens include them.
	attrs = append(attrs,
		attribute.Int64(semconv.UsageInputTokens, usage.InputTokens+usage.CacheReadTokens+usage.CacheWriteTokens),
		attribute.Int64(semconv.UsageOutputTokens, usage.OutputTokens),
		attribute.Float64(semconv.CostUSD, costUSD),
	)
	if usage.CacheReadTokens > 0 {
		attrs = append(attrs, attribute.Int64(semconv.UsageCacheReadInputTokens, usage.CacheReadTokens))
	}
	if usage.CacheWriteTokens > 0 {
		attrs = append(attrs, attribute.Int64(semconv.UsageCacheWriteInputTokens, usage.CacheWriteTokens))
	}
	if responseModel != "" {
		attrs = append(attrs, attribute.String(semconv.ResponseModel, responseModel))
	}
	return attrs
}

// callErrorAttributes returns the attributes recording that a call failed
// with err. Its message goes in the span's status.
func callErrorAttributes(err error) []attribute.KeyValue {
	mode := semconv.Current()
	var attrs []attribute.KeyValue
	if mode.EmitsLegacy() {
		attrs = append(attrs,
			attribute.Bool("llm.error", true),
			attribute.String("llm.error_message", err.Error()),
		)
	}
	if mode.EmitsGenAI() {
		attrs = append(attrs, attribute.String(semconv.ErrorType, errorType(err)))
	}
	return attrs
}

// eventName returns the name for a span event: its original name, unless the
// mode records only the new names. An event has one name, so in Dup mode it
// keeps the original, with both sets of attributes.
func eventName(legacy, name string) string {
	if semconv.Current() == semconv.GenAI {
		return name
	}
	return legacy
}

// errorType returns the class of err that error.type records. The
// conventions want few distinct values, so errors of no class Otellix knows
// are recorded as _OTHER.
func errorType(err error) string {
	var rateLimit *providers.RateLimitError
	var timeout *providers.TimeoutError
	switch {
	case errors.As(err, &rateLimit):
		return "rate_limit"
	case errors.As(err, &timeout):
		return "timeout"
	}
	return semconv.ErrorTypeOther
}

// legacyErrorType returns the class of err that the legacy
// otellix.llm.errors.total counter's error_type label records. Unlike the
// conventions' error.type, errors of no class Otellix knows are recorded as
// "unknown".
func legacyErrorType(err error) string {
	switch errorType(err) {
	case "rate_limit", "timeout":
		return errorType(err)
	}
	return "unknown"
}
