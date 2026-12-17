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

func TestRunSummaryWithoutLimits(t *testing.T) {
	// A run with no agent name is shown by its ID.
	run := &Run{id: "job-42"}

	var got strings.Builder
	writeRun(&got, run, 0.003, 3, nil)

	if want := "[otellix] run job-42 ended | calls: 3 | cost: $0.003000\n\n"; got.String() != want {
		t.Errorf("got\n%s\nwant\n%s", got.String(), want)
	}
}
