// Package semconv holds the names Otellix records telemetry under, and which
// of them it records: its original llm.* names, the names of the
// OpenTelemetry GenAI semantic conventions with Otellix's own otellix.* names
// for what they don't cover, or both.
//
// The mode is global, because the metric instruments it will also name are
// global. Set chooses it; otherwise the OTELLIX_SEMCONV environment variable
// does; otherwise it is Dup.
package semconv

import (
	"fmt"
	"os"
	"strings"
	"sync/atomic"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
)

// Version is the version of the OpenTelemetry GenAI semantic conventions,
// github.com/open-telemetry/semantic-conventions-genai, whose names Otellix
// records.
const Version = "0.1.0"

// EnvVar is the environment variable that chooses the mode when Set hasn't.
const EnvVar = "OTELLIX_SEMCONV"

// Mode selects the names Otellix records.
type Mode string

const (
	// Legacy records only Otellix's original llm.* names.
	Legacy Mode = "legacy"
	// Dup records both the original names and the GenAI conventions'.
	Dup Mode = "dup"
	// GenAI records only the GenAI conventions' names, with otellix.* names
	// for what they don't cover.
	GenAI Mode = "gen_ai"
)

// Valid reports whether m is one of the modes.
func (m Mode) Valid() bool {
	return m == Legacy || m == Dup || m == GenAI
}

// EmitsLegacy reports whether m records the original llm.* names.
func (m Mode) EmitsLegacy() bool { return m == Legacy || m == Dup }

// EmitsGenAI reports whether m records the GenAI conventions' names.
func (m Mode) EmitsGenAI() bool { return m == GenAI || m == Dup }

var current atomic.Pointer[Mode]

// Current returns the mode in force.
func Current() Mode {
	if m := current.Load(); m != nil {
		return *m
	}
	m := fromEnv(os.Getenv(EnvVar))
	current.CompareAndSwap(nil, &m)
	return *current.Load()
}

// Set chooses the mode. An unknown mode is reported through the
// OpenTelemetry error handler and ignored.
func Set(m Mode) {
	if !m.Valid() {
		otel.Handle(fmt.Errorf("otellix: unknown semantic conventions %q; want %q, %q or %q", m, Legacy, Dup, GenAI))
		return
	}
	current.Store(&m)
}

// fromEnv returns the mode an OTELLIX_SEMCONV value names, or Dup if it's
// empty or names none.
func fromEnv(value string) Mode {
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return Dup
	}
	if m := Mode(value); m.Valid() {
		return m
	}
	otel.Handle(fmt.Errorf("otellix: unknown %s value %q; want %q, %q or %q, so using %q", EnvVar, value, Legacy, Dup, GenAI, Dup))
	return Dup
}

// Names from the OpenTelemetry GenAI semantic conventions, and from core
// OpenTelemetry semantic conventions they use.
const (
	OperationName              = "gen_ai.operation.name"
	ProviderName               = "gen_ai.provider.name"
	RequestModel               = "gen_ai.request.model"
	RequestMaxTokens           = "gen_ai.request.max_tokens"
	RequestTemperature         = "gen_ai.request.temperature"
	RequestStream              = "gen_ai.request.stream"
	ResponseModel              = "gen_ai.response.model"
	ResponseTimeToFirstChunk   = "gen_ai.response.time_to_first_chunk"
	UsageInputTokens           = "gen_ai.usage.input_tokens"
	UsageOutputTokens          = "gen_ai.usage.output_tokens"
	UsageCacheReadInputTokens  = "gen_ai.usage.cache_read.input_tokens"
	UsageCacheWriteInputTokens = "gen_ai.usage.cache_write.input_tokens"
	ErrorType                  = "error.type"
	UserID                     = "user.id"
	ServerAddress              = "server.address"
	ServerPort                 = "server.port"
	AgentName                  = "gen_ai.agent.name"
	AgentInvocationRoot        = "gen_ai.agent.invocation.root"

	// OperationChat and OperationGenerateContent are values of OperationName
	// for a call to a model, and OperationInvokeAgent for an agent's run.
	OperationChat            = "chat"
	OperationGenerateContent = "generate_content"
	OperationInvokeAgent     = "invoke_agent"

	// ErrorTypeOther is the conventions' value of ErrorType for errors of no
	// known class.
	ErrorTypeOther = "_OTHER"

	// ErrorTypeRunLimit is Otellix's value of ErrorType for a run that one
	// of its limits stopped.
	ErrorTypeRunLimit = "run_limit"

	// TokenModality labels the token metrics with the modality of the tokens
	// counted. ModalityText and ModalityUnknown are values of it.
	TokenModality   = "gen_ai.token.modality"
	ModalityText    = "text"
	ModalityImage   = "image"
	ModalityAudio   = "audio"
	ModalityUnknown = "unknown"
)

// Metric names from the GenAI conventions, and Otellix's own metrics with the
// conventions' labels, for what the conventions don't cover.
const (
	MetricInferenceDuration     = "gen_ai.client.inference.duration"
	MetricUsageInputTokens      = "gen_ai.client.inference.usage.input_tokens"
	MetricUsageOutputTokens     = "gen_ai.client.inference.usage.output_tokens"
	MetricUsageCacheReadTokens  = "gen_ai.client.inference.usage.cache_read.input_tokens"
	MetricUsageCacheWriteTokens = "gen_ai.client.inference.usage.cache_write.input_tokens"
	MetricOperationInputTokens  = "gen_ai.client.inference.operation.input_tokens"
	MetricOperationOutputTokens = "gen_ai.client.inference.operation.output_tokens"
	MetricTimeToFirstChunk      = "gen_ai.client.inference.time_to_first_chunk"
	MetricTimePerOutputChunk    = "gen_ai.client.inference.time_per_output_chunk"

	// The conventions have no cost metric yet. The currency is in the name
	// because Prometheus leaves the unit out of the names it exports.
	MetricCostUSD  = "otellix.client.inference.cost.usd"
	MetricUnpriced = "otellix.client.inference.unpriced"
)

// DurationBuckets are the bucket boundaries, in seconds, the conventions give
// for gen_ai.client.inference.duration.
var DurationBuckets = []float64{0.01, 0.02, 0.04, 0.08, 0.16, 0.32, 0.64, 1.28, 2.56, 5.12, 10.24, 20.48, 40.96, 81.92}

// TokenBuckets are the bucket boundaries, in tokens, the conventions give for
// gen_ai.client.inference.operation.input_tokens and output_tokens.
var TokenBuckets = []float64{1, 4, 16, 64, 256, 1024, 4096, 16384, 65536, 262144, 1048576, 4194304, 16777216, 67108864}

// TimeToFirstChunkBuckets are the bucket boundaries, in seconds, the
// conventions give for gen_ai.client.inference.time_to_first_chunk.
var TimeToFirstChunkBuckets = []float64{0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60}

// ModalityFor returns the gen_ai.token.modality value for a modality a
// provider reports, or ModalityUnknown if it isn't one the conventions name.
func ModalityFor(reported string) string {
	switch reported {
	case ModalityText, ModalityImage, ModalityAudio:
		return reported
	}
	return ModalityUnknown
}

// Otellix's own names, for what the GenAI conventions don't cover.
const (
	CostUSD           = "otellix.cost.usd"
	UserIDOtellix     = "otellix.user.id"
	UserVerified      = "otellix.user.verified"
	UserAttributed    = "otellix.user.attributed"
	ProjectID         = "otellix.project.id"
	ProjectVerified   = "otellix.project.verified"
	FeatureID         = "otellix.feature.id"
	PromptFingerprint = "otellix.prompt.fingerprint"
	PricingMissing    = "otellix.pricing.missing"
	UsageEstimated    = "otellix.usage.estimated"
	BudgetRemaining   = "otellix.budget.remaining"
	RunID             = "otellix.run.id"
	RunLimitUSD       = "otellix.run.limit.usd"
	RunMaxCalls       = "otellix.run.max_calls"
	RunCalls          = "otellix.run.calls"

	BudgetWarningEvent     = "otellix.budget.warning"
	BudgetAbortedEvent     = "otellix.budget.aborted"
	AnomalyEvent           = "otellix.anomaly"
	AnomalyKey             = "otellix.anomaly.key"
	AnomalyCurrentCost     = "otellix.anomaly.current_cost"
	AnomalyAverageCost     = "otellix.anomaly.average_cost"
	AnomalyMultiplier      = "otellix.anomaly.multiplier"
	AnomalyThreshold       = "otellix.anomaly.threshold"
	LangChainGoStartEvent  = "otellix.langchaingo.start"
	LangChainGoEndEvent    = "otellix.langchaingo.end"
	LangChainPromptCount   = "otellix.prompt_count"
	LangChainMessageCount  = "otellix.message_count"
	legacySpanName         = "llm.call"
	legacyStreamSpanSuffix = ".stream"
)

// ProviderNameFor returns the gen_ai.provider.name value for one of
// Otellix's provider names. The conventions name some providers differently;
// providers they don't list keep Otellix's name, as the conventions allow.
func ProviderNameFor(provider string) string {
	switch provider {
	case "gemini":
		// Otellix's Gemini provider calls the Gemini API.
		return "gcp.gemini"
	case "kimi":
		return "moonshot_ai"
	case "grok":
		return "x_ai"
	}
	return provider
}

// OperationFor returns the gen_ai.operation.name value for a call through
// provider. The conventions name Gemini's API generate_content, and every
// other provider's call with messages chat.
func OperationFor(provider string) string {
	if provider == "gemini" {
		return OperationGenerateContent
	}
	return OperationChat
}

// SpanName returns the default name for a call's span in mode m: the
// conventions' "{operation} {model}" in GenAI mode, and Otellix's original
// name otherwise, so filters on it keep working.
func SpanName(m Mode, provider, model string, stream bool) string {
	if m != GenAI {
		if stream {
			return legacySpanName + legacyStreamSpanSuffix
		}
		return legacySpanName
	}
	if model == "" {
		return OperationFor(provider)
	}
	return OperationFor(provider) + " " + model
}

// String returns an attribute under its original name, its new name, or both,
// as the current mode asks.
func String(legacy, name, value string) []attribute.KeyValue {
	return pick(attribute.String(legacy, value), attribute.String(name, value))
}

// Bool is String for a boolean attribute.
func Bool(legacy, name string, value bool) []attribute.KeyValue {
	return pick(attribute.Bool(legacy, value), attribute.Bool(name, value))
}

// Float64 is String for a float attribute.
func Float64(legacy, name string, value float64) []attribute.KeyValue {
	return pick(attribute.Float64(legacy, value), attribute.Float64(name, value))
}

// pick returns legacy, current, or both, as the current mode asks.
func pick(legacy, current attribute.KeyValue) []attribute.KeyValue {
	m := Current()
	attrs := make([]attribute.KeyValue, 0, 2)
	if m.EmitsLegacy() {
		attrs = append(attrs, legacy)
	}
	if m.EmitsGenAI() {
		attrs = append(attrs, current)
	}
	return attrs
}
