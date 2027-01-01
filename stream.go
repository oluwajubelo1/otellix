package otellix

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/oluwajubelo1/otellix/internal/semconv"
	"github.com/oluwajubelo1/otellix/internal/tracing"
	"github.com/oluwajubelo1/otellix/providers"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"
)

// Stream wraps a provider stream to add OpenTelemetry tracing, budget constraints,
// and cost aggregations over the streamed responses.
type Stream struct {
	base     providers.Stream
	ctx      context.Context
	span     trace.Span
	cfg      *Config
	enforcer *BudgetEnforcer
	pricing  PricingEntry

	// Budget holds for the stream's cost, and how much cost they cover. For
	// a store that can't hold spend, covered counts cost that passed a check.
	holds   []*Reservation
	covered float64
	// overLimit is set once the stream couldn't cover its cost but carried
	// on, under FallbackNotify or FallbackDowngrade.
	overLimit bool
	// exceeded is set when the stream went over a limit before it started,
	// which OnExceeded has already been told about.
	exceeded bool
	// runHold is the stream's hold on the limits of the run it's part of,
	// if any.
	runHold *runHold

	// Aggregated metrics
	inputTokens      int64
	outputTokens     int64
	cacheReadTokens  int64
	cacheWriteTokens int64
	costUSD          float64
	start            time.Time

	// firstChunk is set once the stream has sent its first chunk: an event
	// with a token.
	firstChunk bool

	// lastChunk is when the previous chunk arrived, used to time the gap
	// before the next one. It is set with the first chunk.
	lastChunk time.Time

	// err is the error the stream ended with, other than io.EOF.
	err    error
	closed bool
}

// TraceStream acts like Trace, but streams the response back token by token.
func TraceStream(ctx context.Context, provider providers.Provider, params providers.CallParams, opts ...Option) (*Stream, error) {
	initMetrics()

	cfg := NewConfig(opts...)

	if cfg.Provider == "" {
		cfg.Provider = provider.Name()
	}
	cfg.tokenModality = tokenModality(provider)
	if cfg.Model == "" {
		cfg.Model = params.Model
	}

	// Automatic identity extraction from context (middleware support).
	cfg.fillAttributionFromContext(ctx)

	var enforcer *BudgetEnforcer
	var reservation *Reservation
	var covered float64
	var exceeded bool
	if cfg.BudgetConfig != nil {
		enforcer = NewBudgetEnforcer(cfg.BudgetConfig)
		if err := cfg.identityError(); err != nil {
			return nil, err
		}
		if err := cfg.unpricedError(); err != nil {
			return nil, err
		}
	}

	// Hold the estimated cost until the stream is closed, against its run's
	// limits and its budgets, as Trace does. Recv still cuts the stream off
	// if it runs past what they can cover.
	run := RunFromContext(ctx)
	var estimate float64
	if run != nil || enforcer != nil {
		estimate = cfg.estimateCost(params)
	}
	hold, err := run.reserve(estimate)
	if err != nil {
		return nil, err
	}

	if enforcer != nil {
		var allowed bool
		reservation, allowed = enforcer.Reserve(ctx, cfg.UserID, cfg.ProjectID, estimate)
		if allowed {
			covered = estimate
		} else {
			if err := cfg.overBudget(ctx, enforcer, &params); err != nil {
				hold.release()
				return nil, err
			}
			exceeded = true
		}
	}
	hold.commit()

	spanName := cfg.SpanName
	if spanName == "" {
		spanName = semconv.SpanName(semconv.Current(), cfg.Provider, cfg.Model, true)
	}

	ctx, span := tracing.Tracer(ctx, tracerName).Start(ctx, spanName, trace.WithSpanKind(trace.SpanKindClient))

	span.SetAttributes(callStartAttributes(cfg, params, true)...)
	cfg.setIdentityAttributes(span)

	for k, v := range cfg.Attributes {
		span.SetAttributes(attribute.String(k, v))
	}

	if cfg.EnablePromptFingerprint && cfg.PromptText != "" {
		fingerprint := promptFingerprint(cfg.PromptText)
		span.SetAttributes(semconv.String("llm.prompt_fingerprint", semconv.PromptFingerprint, fingerprint)...)
	}

	cfg.flagUnpriced(ctx, span)
	pricing, _ := cfg.pricing()

	start := time.Now()
	baseStream, err := provider.Stream(ctx, params)
	if err != nil {
		span.SetStatus(codes.Error, err.Error())
		span.SetAttributes(callErrorAttributes(err)...)
		recordGenAIMetrics(ctx, cfg, providers.CallResult{}, "", time.Since(start), err, 0)
		if semconv.Current().EmitsLegacy() {
			errorsCount.Add(ctx, 1, metric.WithAttributes(
				attribute.String("provider", cfg.Provider),
				attribute.String("model", cfg.Model),
				attribute.String("error_type", legacyErrorType(err)),
			))
		}
		span.End()
		reservation.Release(ctx)
		hold.release()
		return nil, err
	}

	return &Stream{
		base:     baseStream,
		ctx:      ctx,
		span:     span,
		cfg:      cfg,
		enforcer: enforcer,
		pricing:  pricing,
		holds:    holdsOf(reservation),
		covered:  covered,
		exceeded: exceeded,
		runHold:  hold,
		start:    start,
	}, nil
}

// holdsOf returns the holds list for a stream's first reservation.
func holdsOf(r *Reservation) []*Reservation {
	if r == nil {
		return nil
	}
	return []*Reservation{r}
}

// Recv returns the stream's next event, and adds its tokens to the stream's
// cost. When an event's token takes the cost past what the stream's run can
// still cover, Recv closes the stream and returns the event with a
// *RunLimitError. When it takes the cost past what the budget can still
// cover, a budget with FallbackBlock closes the stream, and Recv returns the
// event with a *BudgetExceededError. Usage that comes after the last token,
// as OpenAI and Anthropic send it, is charged when the stream ends, without
// those checks.
func (s *Stream) Recv() (providers.StreamEvent, error) {
	evt, err := s.base.Recv()
	if evt.Token != "" && !s.closed {
		if !s.firstChunk {
			s.recordFirstChunk()
			s.lastChunk = time.Now()
		} else {
			recordTimePerOutputChunk(s.ctx, s.cfg, time.Since(s.lastChunk))
			s.lastChunk = time.Now()
		}
	}
	if err != nil {
		// A provider may send the stream's final usage with io.EOF, as an
		// io.Reader returns its last bytes, or with an error. The stream
		// has ended, so there's nothing left to cut off, but its cost must
		// count the usage.
		s.count(evt)
		// Finish the stream here, so its cost is recorded even if the
		// caller stops at io.EOF without calling Close.
		if !errors.Is(err, io.EOF) {
			s.err = err
		}
		_ = s.Close()
		return evt, err
	}

	s.count(evt)

	// Check the budget when an event brings a token, which is what a cutoff
	// stops. An event with none, such as one with only usage, may come
	// after the stream's text is complete, as OpenAI's last chunk and
	// Anthropic's message_delta do. Cutting the stream off there would stop
	// nothing, and refuse an answer that's been paid for. If the stream
	// ends after it, its usage is charged without a check, as usage sent
	// with io.EOF is. If the stream goes on, the check on the next token
	// counts it.
	//
	// The run's limits come first, and always cut the stream off: when
	// they're reached, the run is over.
	if evt.Token != "" {
		if err := s.runHold.cover(s.costUSD); err != nil {
			s.span.AddEvent(eventName("budget.aborted", semconv.BudgetAbortedEvent))
			_ = s.Close() // the run's error is what the caller needs
			return evt, err
		}
	}
	if s.enforcer != nil && evt.Token != "" && !s.overLimit && !s.cover() {
		if s.cfg.BudgetConfig.FallbackAction == FallbackBlock {
			s.span.AddEvent(eventName("budget.aborted", semconv.BudgetAbortedEvent))
			_ = s.Close() // the budget error is what the caller needs
			refusal := s.enforcer.BudgetErrorContext(s.ctx, s.cfg.UserID, s.cfg.ProjectID)
			s.enforcer.reportExceeded(s.ctx, s.cfg.UserID, s.cfg.ProjectID, FallbackBlock, refusal)
			return evt, refusal
		}
		if !s.exceeded {
			// A running stream can't change model, so it carries on.
			s.enforcer.reportExceeded(s.ctx, s.cfg.UserID, s.cfg.ProjectID, FallbackNotify, nil)
		}
		s.overLimit = true
	}

	return evt, nil
}

// recordFirstChunk records the time from the start of the stream to its
// first chunk, as it arrives and before the caller sees it, on the span and
// the conventions' metric. The conventions count an event as a chunk when
// it brings new output, so events with only usage, as some providers send
// first, don't count. Otellix's streams carry text, so the first chunk is
// the first token.
func (s *Stream) recordFirstChunk() {
	s.firstChunk = true
	elapsed := time.Since(s.start)
	if semconv.Current().EmitsGenAI() {
		s.span.SetAttributes(attribute.Float64(semconv.ResponseTimeToFirstChunk, elapsed.Seconds()))
	}
	recordTimeToFirstChunk(s.ctx, s.cfg, elapsed)
}

// count adds evt's tokens to the stream's, and works out the stream's cost
// so far. Providers report usage as running totals, so a count replaces the
// one before it. Until a provider reports output tokens, each token it
// sends counts as one, as an estimate.
func (s *Stream) count(evt providers.StreamEvent) {
	if evt.InputTokens > 0 {
		s.inputTokens = evt.InputTokens
	}
	if evt.CacheReadTokens > 0 {
		s.cacheReadTokens = evt.CacheReadTokens
	}
	if evt.CacheWriteTokens > 0 {
		s.cacheWriteTokens = evt.CacheWriteTokens
	}
	if evt.OutputTokens > 0 {
		s.outputTokens = evt.OutputTokens
	} else if evt.Token != "" {
		s.outputTokens++
	}
	s.costUSD = s.pricing.cost(s.result())
}

// result returns the tokens streamed so far.
func (s *Stream) result() providers.CallResult {
	return providers.CallResult{
		InputTokens:      s.inputTokens,
		OutputTokens:     s.outputTokens,
		CacheReadTokens:  s.cacheReadTokens,
		CacheWriteTokens: s.cacheWriteTokens,
	}
}

// cover makes sure the stream's cost so far is held against its budgets.
// When the stream runs past what it holds, it reserves more: as much again
// as it already covers, so a long stream makes few store calls, or just
// what it needs when that won't fit. Every cost is held before the stream
// goes on, so streams running at the same time can't together overshoot a
// limit. It returns false when even the cost so far doesn't fit.
func (s *Stream) cover() bool {
	need := s.costUSD - s.covered
	if need <= 0 {
		return true
	}
	amounts := []float64{need}
	if s.covered > need {
		amounts = []float64{s.covered, need}
	}
	for _, amount := range amounts {
		if res, ok := s.enforcer.Reserve(s.ctx, s.cfg.UserID, s.cfg.ProjectID, amount); ok {
			if res != nil {
				s.holds = append(s.holds, res)
			}
			s.covered += amount
			return true
		}
	}
	return false
}

// Close finalizes the stream, computes total metrics, and ends the trace span.
func (s *Stream) Close() error {
	if s.closed {
		return nil
	}
	s.closed = true

	err := s.base.Close()
	elapsed := time.Since(s.start)
	latencyMs := float64(elapsed.Milliseconds())

	// Finalize OTel Span
	if s.err != nil {
		s.span.SetStatus(codes.Error, s.err.Error())
		s.span.SetAttributes(callErrorAttributes(s.err)...)
	} else {
		s.span.SetStatus(codes.Ok, "")
	}
	// Streams don't report which model answered.
	usage := providers.CallResult{
		InputTokens:      s.inputTokens,
		OutputTokens:     s.outputTokens,
		CacheReadTokens:  s.cacheReadTokens,
		CacheWriteTokens: s.cacheWriteTokens,
	}
	s.span.SetAttributes(callUsageAttributes(usage, "", latencyMs, s.costUSD)...)

	if semconv.Current().EmitsLegacy() {
		metricAttrs := metricAttributes(s.cfg)
		inputTokensCount.Add(s.ctx, s.inputTokens, metricAttrs)
		outputTokensCount.Add(s.ctx, s.outputTokens, metricAttrs)
		cacheReadCount.Add(s.ctx, s.cacheReadTokens, metricAttrs)
		cacheWriteCount.Add(s.ctx, s.cacheWriteTokens, metricAttrs)
		costCounter.Add(s.ctx, s.costUSD, metricAttrs)
		latencyHist.Record(s.ctx, latencyMs, metricAttrs)
		// A stream cut off by a budget or a run limit isn't a failure: it
		// ends with status OK and doesn't set s.err, so it isn't counted.
		if s.err != nil {
			errorsCount.Add(s.ctx, 1, metric.WithAttributes(
				attribute.String("provider", s.cfg.Provider),
				attribute.String("model", s.cfg.Model),
				attribute.String("error_type", legacyErrorType(s.err)),
			))
		}
	}
	recordGenAIMetrics(s.ctx, s.cfg, usage, "", elapsed, s.err, s.costUSD)

	// Record the call for GetBreakdown and GetForecast, as Trace does, so
	// streamed spend isn't missing from them.
	recordCall(CallRecord{
		Timestamp:        time.Now(),
		Provider:         s.cfg.Provider,
		Model:            s.cfg.Model,
		FeatureID:        s.cfg.FeatureID,
		UserID:           s.cfg.UserID,
		ProjectID:        s.cfg.ProjectID,
		InputTokens:      s.inputTokens,
		OutputTokens:     s.outputTokens,
		CacheReadTokens:  s.cacheReadTokens,
		CacheWriteTokens: s.cacheWriteTokens,
		CostUSD:          s.costUSD,
		LatencyMs:        latencyMs,
	})

	s.runHold.charge(usage, s.costUSD)
	s.runHold.release()
	if s.enforcer != nil {
		s.enforcer.Record(s.ctx, s.cfg.UserID, s.cfg.ProjectID, s.costUSD)
		for _, h := range s.holds {
			h.Release(s.ctx)
		}
	}

	if devPrinter != nil {
		res := s.result()
		devPrinter(s.ctx, s.cfg, &res, s.costUSD, latencyMs, s.enforcer)
	}

	s.span.End()
	return err
}
