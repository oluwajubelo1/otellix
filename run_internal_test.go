package otellix

import (
	"strings"
	"testing"
)

func TestRunSummary(t *testing.T) {
	run := &Run{id: "job-42", agent: "support-agent", limit: 0.025, maxCalls: 8}
	stopped := &RunLimitError{Agent: "support-agent", RunID: "job-42", CurrentSpend: 0.0205, Limit: 0.025, Estimate: 0.0051, Calls: 4, MaxCalls: 8}

	var got strings.Builder
	writeRun(&got, run, 0.0205, 4, stopped)

	want := "[otellix] run support-agent ended | calls: 4 of 8 | cost: $0.020500 of $0.0250\n" +
		"          stopped: run job-42 of agent \"support-agent\" has spent $0.0205 of its $0.0250 limit, which leaves too little for $0.0051 more\n\n"
	if got.String() != want {
		t.Errorf("got\n%s\nwant\n%s", got.String(), want)
	}
}

func TestRunLimitErrorShowsSmallAmounts(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  RunLimitError
		want string
	}{{
		name: "amounts of a cent or more keep four places",
		err:  RunLimitError{RunID: "trip-1", Agent: "trip-planner", CurrentSpend: 0.018018, Limit: 0.02, Estimate: 0.0036},
		want: `otellix: run trip-1 of agent "trip-planner" has spent $0.0180 of its $0.0200 limit, which leaves too little for $0.0036 more`,
	}, {
		// A stream cut off near its limit needs one more chunk, a fraction
		// of a cent, which four places showed as $0.0000.
		name: "a stream cut off near its limit",
		err:  RunLimitError{RunID: "essay-1", Agent: "essay-writer", CurrentSpend: 0.005994, Limit: 0.006, Estimate: 0.000013},
		want: `otellix: run essay-1 of agent "essay-writer" has spent $0.005994 of its $0.006000 limit, which leaves too little for $0.000013 more`,
	}, {
		name: "a limit under a tenth of a cent",
		err:  RunLimitError{RunID: "job-7", CurrentSpend: 0.0003, Limit: 0.00035, Estimate: 0.0001},
		want: `otellix: run job-7 has spent $0.00030 of its $0.00035 limit, which leaves too little for $0.00010 more`,
	}, {
		name: "places stop at eight",
		err:  RunLimitError{RunID: "job-8", CurrentSpend: 0.001, Limit: 0.001, Estimate: 1e-12},
		want: `otellix: run job-8 has spent $0.00100000 of its $0.00100000 limit, which leaves too little for $0.00000000 more`,
	}} {
		t.Run(tt.name, func(t *testing.T) {
			if got := tt.err.Error(); got != tt.want {
				t.Errorf("got  %s\nwant %s", got, tt.want)
			}
		})
	}
}

func TestRunSummaryWithoutLimits(t *testing.T) {
	// A run with no agent name is shown by its ID.
	run := &Run{id: "job-42"}

	var got strings.Builder
	writeRun(&got, run, 0.003, 3, nil)

	if want := "[otellix] run job-42 ended | calls: 3 | cost: $0.003000\n\n"; got.String() != want {
		t.Errorf("got\n%s\nwant\n%s", got.String(), want)
	}
}
