package tests

import (
	"context"
	"errors"
	"testing"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// failStartStreamProvider fails as soon as provider.Stream is called.
type failStartStreamProvider struct{}

func (failStartStreamProvider) Name() string { return "failstart" }

func (failStartStreamProvider) Call(ctx context.Context, params providers.CallParams) (providers.CallResult, error) {
	return providers.CallResult{}, errors.New("boom")
}

func (failStartStreamProvider) Stream(ctx context.Context, params providers.CallParams) (providers.Stream, error) {
	return nil, errors.New("stream failed to start")
}

// midFailStreamProvider starts a stream that fails on the first Recv.
type midFailStreamProvider struct{}

func (midFailStreamProvider) Name() string { return "midfail" }

func (midFailStreamProvider) Call(ctx context.Context, params providers.CallParams) (providers.CallResult, error) {
	return providers.CallResult{}, errors.New("boom")
}

func (midFailStreamProvider) Stream(ctx context.Context, params providers.CallParams) (providers.Stream, error) {
	return &midFailStream{}, nil
}

type midFailStream struct{}

func (*midFailStream) Recv() (providers.StreamEvent, error) {
	return providers.StreamEvent{}, errors.New("connection reset mid-stream")
}

func (*midFailStream) Close() error { return nil }

// errorsTotalByType reads the legacy otellix.llm.errors.total counter and
// returns the total per error_type label.
func errorsTotalByType(t *testing.T) map[string]int64 {
	t.Helper()
	counts := map[string]int64{}
	for _, sm := range readMetrics(t).ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "otellix.llm.errors.total" {
				continue
			}
			sum, ok := m.Data.(metricdata.Sum[int64])
			if !ok {
				continue
			}
			for _, dp := range sum.DataPoints {
				errType := ""
				if v, ok := dp.Attributes.Value("error_type"); ok {
					errType = v.AsString()
				}
				counts[errType] += dp.Value
			}
		}
	}
	return counts
}

// TestTraceStreamCountsErrorsTotal reproduces issue #96: a stream that fails,
// either when provider.Stream returns an error or part way through via
// Stream.Close, must add 1 to otellix.llm.errors.total with an error_type
// label, just like Trace does.
func TestTraceStreamCountsErrorsTotal(t *testing.T) {
	readMetrics(t) // install the reader before any call is recorded
	ctx := context.Background()
	params := providers.CallParams{Model: "test-model"}

	// Case 1: the stream fails to start.
	before := errorsTotalByType(t)
	_, err := otellix.TraceStream(ctx, failStartStreamProvider{}, params)
	if err == nil {
		t.Fatal("expected TraceStream to fail when provider.Stream errors")
	}
	after := errorsTotalByType(t)
	if got := after["unknown"] - before["unknown"]; got != 1 {
		t.Errorf("stream start failure: otellix.llm.errors.total delta = %d, want 1 (before=%v after=%v)", got, before, after)
	}

	// Case 2: the stream fails part way through and is closed.
	before = after
	s, err := otellix.TraceStream(ctx, midFailStreamProvider{}, params)
	if err != nil {
		t.Fatalf("TraceStream: unexpected error: %v", err)
	}
	for {
		_, err = s.Recv()
		if err != nil {
			break
		}
	}
	if err := s.Close(); err != nil {
		t.Fatalf("Close: unexpected error: %v", err)
	}
	after = errorsTotalByType(t)
	if got := after["unknown"] - before["unknown"]; got != 1 {
		t.Errorf("mid-stream failure: otellix.llm.errors.total delta = %d, want 1 (before=%v after=%v)", got, before, after)
	}
}