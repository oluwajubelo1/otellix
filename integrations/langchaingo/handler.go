package langchaingo

import (
	"context"
	"strings"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/internal/semconv"
	"github.com/oluwajubelo1/otellix/internal/tracing"
	"github.com/oluwajubelo1/otellix/providers"
	"github.com/tmc/langchaingo/callbacks"
	"github.com/tmc/langchaingo/llms"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// tracerName is used for spans created by this integration when the caller's
// context does not already contain a recording span.
const tracerName = "github.com/oluwajubelo1/otellix/integrations/langchaingo"

// OtellixHandler is a LangChainGo callback handler that provides automated
// LLM observability and cost tracking.
type OtellixHandler struct {
	callbacks.SimpleHandler

	provider string
	model    string
}

// Option configures an OtellixHandler.
type Option func(*OtellixHandler)

// WithProvider sets the LLM provider name (e.g. "openai", "anthropic") used for
// cost calculation. LangChainGo does not expose the provider in its callbacks,
// so set this to get accurate cost values.
func WithProvider(provider string) Option {
	return func(h *OtellixHandler) { h.provider = provider }
}

// WithModel sets the model name (e.g. "gpt-4o") used for cost calculation.
// LangChainGo does not reliably expose the model in its callbacks, so set this
// to get accurate cost values.
func WithModel(model string) Option {
	return func(h *OtellixHandler) { h.model = model }
}

// NewOtellixHandler creates a new handler instance. Pass WithProvider and
// WithModel to enable accurate cost tracking.
func NewOtellixHandler(opts ...Option) *OtellixHandler {
	h := &OtellixHandler{}
	for _, opt := range opts {
		opt(h)
	}
	return h
}

// ownSpan reports whether a call made with ctx is recorded on a span of
// the handler's own, rather than on the span in ctx: when ctx has no
// recording span, or when it is the context of an Otellix run. A run's span
// describes the whole run, so each call in it gets a span of its own, a
// child of the run's, as the calls Otellix traces itself do.
func ownSpan(ctx context.Context) bool {
	return !trace.SpanFromContext(ctx).IsRecording() || otellix.RunFromContext(ctx) != nil
}

// startCallSpan starts a span of the handler's own for a call made with ctx.
func startCallSpan(ctx context.Context, provider, model string) trace.Span {
	_, span := tracing.Tracer(ctx, tracerName).Start(ctx, semconv.SpanName(semconv.Current(), provider, model, false))
	return span
}

// HandleLLMStart is called when an LLM starts. It adds an event to the span
// in ctx. A call that gets a span of its own has no span yet, so it gets no
// event.
func (h *OtellixHandler) HandleLLMStart(ctx context.Context, prompts []string) {
	if ownSpan(ctx) {
		return
	}
	trace.SpanFromContext(ctx).AddEvent(startEvent(), trace.WithAttributes(
		countAttributes("llm.prompt_count", semconv.LangChainPromptCount, len(prompts))...,
	))
}

// HandleLLMGenerateContentStart is called when an LLM starts. Like
// HandleLLMStart, it adds an event to the span in ctx.
func (h *OtellixHandler) HandleLLMGenerateContentStart(ctx context.Context, ms []llms.MessageContent) {
	if ownSpan(ctx) {
		return
	}
	trace.SpanFromContext(ctx).AddEvent(startEvent(), trace.WithAttributes(
		countAttributes("llm.message_count", semconv.LangChainMessageCount, len(ms))...,
	))
}

// HandleLLMGenerateContentEnd is called when an LLM finishes.
func (h *OtellixHandler) HandleLLMGenerateContentEnd(ctx context.Context, res *llms.ContentResponse) {
	// 1. Extract usage metrics.
	usage := extractUsage(res)

	// 2. Resolve provider and model: explicit configuration wins, then
	// best-effort detection from the response metadata.
	provider := h.provider
	model := h.model
	if len(res.Choices) > 0 {
		info := res.Choices[0].GenerationInfo
		if m, ok := info["model"].(string); ok && m != "" && model == "" {
			model = m
		}
	}
	if provider == "" {
		provider = providerFromModel(model)
	}
	if provider == "" {
		provider = "unknown"
	}
	// The original names record a model that wasn't found as "unknown"; the
	// conventions' names leave it out.
	legacyModel := model
	if legacyModel == "" {
		legacyModel = "unknown"
	}

	// LangChainGo does not create a span itself and passes the caller's context
	// through unchanged, so if it contains no recording span we create our own
	// to guarantee telemetry is always exported. We do too in an Otellix run,
	// rather than overwrite what the run's span records.
	mode := semconv.Current()
	span := trace.SpanFromContext(ctx)
	if ownSpan(ctx) {
		span = startCallSpan(ctx, provider, model)
		defer span.End()
	}

	// 3. Compute cost.
	costUSD := otellix.CalculateCost(provider, legacyModel, usage)

	// 4. Record attributes.
	userID := otellix.UserFromContext(ctx)
	projectID := otellix.ProjectFromContext(ctx)
	var attrs []attribute.KeyValue
	if mode.EmitsLegacy() {
		attrs = append(attrs,
			attribute.String("llm.provider", provider),
			attribute.String("llm.model", legacyModel),
			attribute.Int64("llm.input_tokens", usage.InputTokens),
			attribute.Int64("llm.output_tokens", usage.OutputTokens),
			attribute.Int64("llm.cache_read_tokens", usage.CacheReadTokens),
			attribute.Int64("llm.cache_write_tokens", usage.CacheWriteTokens),
			attribute.Float64("llm.cost_usd", costUSD),
		)
		if userID != "" {
			attrs = append(attrs, attribute.String("llm.user_id", userID))
		}
		if projectID != "" {
			attrs = append(attrs, attribute.String("llm.project_id", projectID))
		}
	}
	if mode.EmitsGenAI() {
		attrs = append(attrs,
			attribute.String(semconv.OperationName, semconv.OperationFor(provider)),
			attribute.String(semconv.ProviderName, semconv.ProviderNameFor(provider)),
			// The conventions' input tokens include cached tokens.
			attribute.Int64(semconv.UsageInputTokens, usage.InputTokens+usage.CacheReadTokens+usage.CacheWriteTokens),
			attribute.Int64(semconv.UsageOutputTokens, usage.OutputTokens),
			attribute.Float64(semconv.CostUSD, costUSD),
		)
		if model != "" {
			attrs = append(attrs, attribute.String(semconv.RequestModel, model))
		}
		if userID != "" {
			attrs = append(attrs,
				attribute.String(semconv.UserIDOtellix, userID),
				attribute.String(semconv.UserID, userID),
			)
		}
		if projectID != "" {
			attrs = append(attrs, attribute.String(semconv.ProjectID, projectID))
		}
	}
	span.SetAttributes(attrs...)

	span.AddEvent(endEvent())
}

// HandleLLMError is called when an LLM errors. It records the error on the
// span in ctx, or, in an Otellix run, on a span of its own for the call.
func (h *OtellixHandler) HandleLLMError(ctx context.Context, err error) {
	span := trace.SpanFromContext(ctx)
	if otellix.RunFromContext(ctx) != nil {
		span = startCallSpan(ctx, h.provider, h.model)
		span.SetStatus(codes.Error, err.Error())
		defer span.End()
	}
	span.RecordError(err)
	if semconv.Current().EmitsGenAI() {
		span.SetAttributes(attribute.String(semconv.ErrorType, semconv.ErrorTypeOther))
	}
}

// startEvent and endEvent return the names of the events the handler adds:
// the original names, unless only the new names are recorded.
func startEvent() string {
	if semconv.Current() == semconv.GenAI {
		return semconv.LangChainGoStartEvent
	}
	return "llm.start"
}

func endEvent() string {
	if semconv.Current() == semconv.GenAI {
		return semconv.LangChainGoEndEvent
	}
	return "llm.end"
}

// countAttributes returns a count under its original name, its new name, or
// both, as the mode asks.
func countAttributes(legacy, name string, n int) []attribute.KeyValue {
	mode := semconv.Current()
	var attrs []attribute.KeyValue
	if mode.EmitsLegacy() {
		attrs = append(attrs, attribute.Int(legacy, n))
	}
	if mode.EmitsGenAI() {
		attrs = append(attrs, attribute.Int(name, n))
	}
	return attrs
}

// extractUsage attempts to find token usage in the Choice GenerationInfo.
func extractUsage(res *llms.ContentResponse) providers.CallResult {
	result := providers.CallResult{}
	if len(res.Choices) == 0 {
		return result
	}

	info := res.Choices[0].GenerationInfo

	// OpenAI path
	result.InputTokens = toInt64(info["PromptTokens"])
	result.OutputTokens = toInt64(info["CompletionTokens"])

	// Sometimes it's lowercase or uses underscores in different versions
	if result.InputTokens == 0 {
		result.InputTokens = toInt64(info["prompt_tokens"])
	}
	if result.OutputTokens == 0 {
		result.OutputTokens = toInt64(info["completion_tokens"])
	}

	return result
}

func toInt64(v any) int64 {
	switch i := v.(type) {
	case int:
		return int64(i)
	case int64:
		return i
	case float64:
		return int64(i)
	}
	return 0
}

// providerFromModel best-effort infers the provider name from a model string,
// e.g. "gpt-4o" -> "openai", "claude-3-5-sonnet" -> "anthropic".
func providerFromModel(model string) string {
	switch {
	case model == "":
		return ""
	case strings.HasPrefix(model, "gpt-"):
		return "openai"
	case strings.HasPrefix(model, "claude"):
		return "anthropic"
	case strings.HasPrefix(model, "gemini"):
		return "gemini"
	case strings.HasPrefix(model, "llama-3"):
		return "ollama"
	}
	return ""
}
