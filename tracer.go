package otellix

import (
	"context"
	"crypto/sha256"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/oluwajubelo1/otellix/internal/semconv"
	"github.com/oluwajubelo1/otellix/internal/tracing"
	"github.com/oluwajubelo1/otellix/providers"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

const tracerName = "github.com/oluwajubelo1/otellix"

// Metrics instruments — initialised once via sync.Once.
var (
	meterOnce         sync.Once
	inputTokensCount  metric.Int64Counter
	outputTokensCount metric.Int64Counter
	costCounter       metric.Float64Counter
	latencyHist       metric.Float64Histogram
	errorsCount       metric.Int64Counter
	cacheReadCount    metric.Int64Counter
	cacheWriteCount   metric.Int64Counter
	unpricedCount     metric.Int64Counter
)

// initMetrics creates OTel metric instruments. Safe to call multiple times.
func initMetrics() {
	meterOnce.Do(func() {
		meter := otel.Meter(tracerName)

		inputTokensCount, _ = meter.Int64Counter("otellix.llm.tokens.input",
			metric.WithDescription("Total input tokens sent to LLM providers"),
			metric.WithUnit("{token}"),
		)
		outputTokensCount, _ = meter.Int64Counter("otellix.llm.tokens.output",
			metric.WithDescription("Total output tokens received from LLM providers"),
			metric.WithUnit("{token}"),
		)
		costCounter, _ = meter.Float64Counter("otellix.llm.cost.usd",
			metric.WithDescription("Total cost of LLM calls in USD"),
			metric.WithUnit("USD"),
		)
		latencyHist, _ = meter.Float64Histogram("otellix.llm.latency.ms",
			metric.WithDescription("Latency of LLM calls in milliseconds"),
			metric.WithUnit("ms"),
			metric.WithExplicitBucketBoundaries(50, 100, 250, 500, 1000, 2500, 5000, 10000, 30000),
		)
		errorsCount, _ = meter.Int64Counter("otellix.llm.errors.total",
			metric.WithDescription("Total number of LLM call errors"),
		)
		cacheReadCount, _ = meter.Int64Counter("otellix.llm.tokens.cache_read",
			metric.WithDescription("Total tokens read from cache (hits)"),
			metric.WithUnit("{token}"),
		)
		cacheWriteCount, _ = meter.Int64Counter("otellix.llm.tokens.cache_write",
			metric.WithDescription("Total tokens used to create/update cache"),
			metric.WithUnit("{token}"),
		)
		unpricedCount, _ = meter.Int64Counter("otellix.llm.calls.unpriced",
			metric.WithDescription("Calls to models with no pricing, whose cost counts as $0 unless BudgetConfig.UnpricedModelPrice is set"),
			metric.WithUnit("{call}"),
		)

		initGenAIMetrics(meter)
	})
}

// Trace executes an LLM call through the given provider, wrapping it with full
// OpenTelemetry tracing, cost attribution, and optional budget enforcement.
//
// Usage:
//
//	result, err := otellix.Trace(ctx, provider, params,
//	    otellix.WithModel("claude-sonnet-4-6"),
//	    otellix.WithFeatureID("chat"),
//	    otellix.WithUserID("usr_123"),
//	)
func Trace(ctx context.Context, provider providers.Provider, params providers.CallParams, opts ...Option) (providers.CallResult, error) {
	initMetrics()

	cfg := NewConfig(opts...)

	// Fill in provider name from the provider if not set via options.
	if cfg.Provider == "" {
		cfg.Provider = provider.Name()
	}
	cfg.tokenModality = tokenModality(provider)
	cfg.serverAddress, cfg.serverPort = serverAddress(provider)
	// Fill in model from params if not set via options.
	if cfg.Model == "" {
		cfg.Model = params.Model
	}

	// Automatic identity extraction from context (middleware support).
	cfg.fillAttributionFromContext(ctx)

	var enforcer *BudgetEnforcer
	var reservation *Reservation
	if cfg.BudgetConfig != nil {
		enforcer = NewBudgetEnforcer(cfg.BudgetConfig)
		if err := cfg.identityError(); err != nil {
			return providers.CallResult{}, err
		}
		if err := cfg.unpricedError(); err != nil {
			return providers.CallResult{}, err
		}
	}

	// Hold the estimated cost while the call runs, against its run's limits
	// and its budgets, so concurrent calls can't all pass the check before
	// any of them records its spend. A run's limits come first: when they
	// stop a call, the run is over, whatever the budgets would do.
	run := RunFromContext(ctx)
	var estimate float64
	if run != nil || enforcer != nil {
		estimate = cfg.estimateCost(params)
	}
	hold, err := run.reserve(estimate)
	if err != nil {
		return providers.CallResult{}, err
	}
	defer hold.release()

	if enforcer != nil {
		var allowed bool
		reservation, allowed = enforcer.Reserve(ctx, cfg.UserID, cfg.ProjectID, estimate)
		defer reservation.Release(ctx)

		if !allowed {
			if err := cfg.overBudget(ctx, enforcer, &params); err != nil {
				return providers.CallResult{}, err
			}
		}
	}
	hold.commit()

	// Dynamic Prompt Optimization: allow custom decorators to modify params based on budget status.
	if cfg.PromptDecorator != nil {
		status := BudgetStatus{Mode: FallbackNotify}
		if enforcer != nil {
			status = enforcer.Status(ctx, cfg.UserID, cfg.ProjectID)
		}
		cfg.PromptDecorator(ctx, status, &params)
	}

	// Hook 1: Dedup — return a cached result if there is one, and collapse
	// identical requests already in flight into a single provider call.
	if cfg.CacheConfig != nil {
		cacheKey := makeCacheKey(cfg, params)
		if cached, ok := cfg.CacheConfig.store().Get(ctx, cacheKey); ok {
			return cached, nil
		}
		// Only the caller whose call runs records spend. The others are
		// charged nothing, and their holds are released when Trace returns.
		return collapse(ctx, cacheKey, func() (providers.CallResult, error) {
			return traceCall(ctx, provider, params, cfg, enforcer, reservation, hold, cacheKey)
		})
	}

	return traceCall(ctx, provider, params, cfg, enforcer, reservation, hold, "")
}

// overBudget applies the budget's FallbackAction to a call whose estimated
// cost doesn't fit, and reports the call to OnExceeded. It returns the error
// the call fails with, if it does.
func (c *Config) overBudget(ctx context.Context, enforcer *BudgetEnforcer, params *providers.CallParams) error {
	switch c.BudgetConfig.FallbackAction {
	case FallbackBlock:
		refusal := enforcer.BudgetErrorContext(ctx, c.UserID, c.ProjectID)
		enforcer.reportExceeded(ctx, c.UserID, c.ProjectID, FallbackBlock, refusal)
		return refusal
	case FallbackDowngrade:
		if c.downgrade(params) {
			enforcer.reportExceeded(ctx, c.UserID, c.ProjectID, FallbackDowngrade, nil)
			return c.unpricedError()
		}
	}

	// FallbackNotify, or a downgrade with no fallback model: the call runs
	// as it is, and Trace adds a warning event after it if no budget is left.
	enforcer.reportExceeded(ctx, c.UserID, c.ProjectID, FallbackNotify, nil)
	return nil
}

// downgrade switches the call to the budget's fallback model, if one is set,
// and reports whether it did.
func (c *Config) downgrade(params *providers.CallParams) bool {
	fallbackModel := c.BudgetConfig.FallbackModel
	if fallbackModel == "" {
		fallbackModel = c.FallbackModel
	}
	if fallbackModel == "" {
		return false
	}
	c.Model = fallbackModel
	params.Model = fallbackModel
	return true
}

// traceCall makes the provider call inside a span and records its metrics,
// budget spend, run spend and analytics. cacheKey is empty when caching is
// off.
func traceCall(ctx context.Context, provider providers.Provider, params providers.CallParams, cfg *Config, enforcer *BudgetEnforcer, reservation *Reservation, hold *runHold, cacheKey string) (providers.CallResult, error) {
	// Hook 2: Pre-call anomaly block check.
	if cfg.AnomalyConfig != nil && cfg.AnomalyConfig.Action == AnomalyBlock {
		estimated := EstimateCost(cfg.Provider, cfg.Model, 500)
		if detection, isAnomaly := checkAnomaly(cfg, estimated); isAnomaly {
			if cfg.AnomalyConfig.OnAnomaly != nil {
				cfg.AnomalyConfig.OnAnomaly(ctx, detection)
			}
			return providers.CallResult{}, &AnomalyBlockedError{Detection: detection}
		}
	}

	spanName := cfg.SpanName
	if spanName == "" {
		spanName = semconv.SpanName(semconv.Current(), cfg.Provider, cfg.Model, false)
	}

	ctx, span := tracing.Tracer(ctx, tracerName).Start(ctx, spanName, trace.WithSpanKind(trace.SpanKindClient))
	defer span.End()

	span.SetAttributes(callStartAttributes(cfg, params, false)...)
	cfg.setIdentityAttributes(span)

	for k, v := range cfg.Attributes {
		span.SetAttributes(attribute.String(k, v))
	}

	if cfg.EnablePromptFingerprint && cfg.PromptText != "" {
		fingerprint := promptFingerprint(cfg.PromptText)
		span.SetAttributes(semconv.String("llm.prompt_fingerprint", semconv.PromptFingerprint, fingerprint)...)
	}

	cfg.flagUnpriced(ctx, span)

	start := time.Now()
	result, err := provider.Call(ctx, params)
	elapsed := time.Since(start)
	latencyMs := float64(elapsed.Milliseconds())
	legacyMetrics := semconv.Current().EmitsLegacy()

	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(callErrorAttributes(err)...)

		if legacyMetrics {
			recordLegacyError(ctx, cfg, err)
			latencyHist.Record(ctx, latencyMs, metricAttributes(cfg))
		}
		recordGenAIMetrics(ctx, cfg, result, result.Model, elapsed, err, 0)
		return result, err
	}

	span.SetStatus(codes.Ok, "")
	pricing, _ := cfg.pricing()
	costUSD := pricing.cost(result)
	span.SetAttributes(callUsageAttributes(result, result.Model, latencyMs, costUSD)...)

	if legacyMetrics {
		metricAttrs := metricAttributes(cfg)
		inputTokensCount.Add(ctx, result.InputTokens, metricAttrs)
		outputTokensCount.Add(ctx, result.OutputTokens, metricAttrs)
		cacheReadCount.Add(ctx, result.CacheReadTokens, metricAttrs)
		cacheWriteCount.Add(ctx, result.CacheWriteTokens, metricAttrs)
		costCounter.Add(ctx, costUSD, metricAttrs)
		latencyHist.Record(ctx, latencyMs, metricAttrs)
	}
	recordGenAIMetrics(ctx, cfg, result, result.Model, elapsed, nil, costUSD)

	// Hook 3: Cache result in dedup store + record to analytics tracker.
	if cacheKey != "" {
		cfg.CacheConfig.store().Set(ctx, cacheKey, result, cfg.CacheConfig.TTL)
	}
	recordCall(CallRecord{
		Timestamp:        time.Now(),
		Provider:         cfg.Provider,
		Model:            cfg.Model,
		FeatureID:        cfg.FeatureID,
		UserID:           cfg.UserID,
		ProjectID:        cfg.ProjectID,
		InputTokens:      result.InputTokens,
		OutputTokens:     result.OutputTokens,
		CacheReadTokens:  result.CacheReadTokens,
		CacheWriteTokens: result.CacheWriteTokens,
		CostUSD:          costUSD,
		LatencyMs:        latencyMs,
	})

	// Record the actual cost before releasing the holds, so the spend is
	// never briefly uncounted.
	hold.charge(result, costUSD)
	hold.release()
	if enforcer != nil {
		enforcer.Record(ctx, cfg.UserID, cfg.ProjectID, costUSD)
		reservation.Release(ctx)

		// If budget was exceeded but action was FallbackNotify, add a warning event.
		remaining := enforcer.RemainingContext(ctx, cfg.UserID, cfg.ProjectID)
		if remaining <= 0 {
			span.AddEvent(eventName("budget.warning", semconv.BudgetWarningEvent), trace.WithAttributes(
				slices.Concat(
					semconv.String("llm.user_id", semconv.UserIDOtellix, cfg.UserID),
					semconv.String("llm.project_id", semconv.ProjectID, cfg.ProjectID),
					semconv.Float64("llm.budget_remaining", semconv.BudgetRemaining, remaining),
				)...,
			))
		}
	}

	// Hook 4: Post-call anomaly logging.
	if cfg.AnomalyConfig != nil && cfg.AnomalyConfig.Action == AnomalyLog {
		if detection, isAnomaly := checkAnomaly(cfg, costUSD); isAnomaly {
			span.AddEvent(eventName("llm.anomaly", semconv.AnomalyEvent), trace.WithAttributes(
				slices.Concat(
					semconv.String("llm.anomaly.key", semconv.AnomalyKey, detection.Key),
					semconv.Float64("llm.anomaly.current_cost", semconv.AnomalyCurrentCost, detection.CurrentCost),
					semconv.Float64("llm.anomaly.average_cost", semconv.AnomalyAverageCost, detection.AverageCost),
					semconv.Float64("llm.anomaly.multiplier", semconv.AnomalyMultiplier, detection.Multiplier),
					semconv.Float64("llm.anomaly.threshold", semconv.AnomalyThreshold, detection.Threshold),
				)...,
			))
			if cfg.AnomalyConfig.OnAnomaly != nil {
				cfg.AnomalyConfig.OnAnomaly(ctx, detection)
			}
		}
	}

	// Stdout dev exporter callback (if registered).
	if devPrinter != nil {
		devPrinter(ctx, cfg, &result, costUSD, latencyMs, enforcer)
	}

	return result, nil
}

// promptFingerprint generates a short hash of the prompt for drift detection.
// Returns the first 8 hex characters of the SHA256 hash.
func promptFingerprint(text string) string {
	h := sha256.Sum256([]byte(text))
	return fmt.Sprintf("%x", h[:4])
}

// legacyErrorType maps err to the error_type label on otellix.llm.errors.total,
// sharing classification with errorType and keeping "unknown" in place of "_OTHER".
func legacyErrorType(err error) string {
	if errType := errorType(err); errType != semconv.ErrorTypeOther {
		return errType
	}
	return "unknown"
}

// recordLegacyError adds 1 to otellix.llm.errors.total with the legacy labels.
func recordLegacyError(ctx context.Context, cfg *Config, err error) {
	errorsCount.Add(ctx, 1, metric.WithAttributes(
		attribute.String("provider", cfg.Provider),
		attribute.String("model", cfg.Model),
		attribute.String("error_type", legacyErrorType(err)),
	))
}
