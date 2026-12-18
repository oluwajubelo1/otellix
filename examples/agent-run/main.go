// examples/agent-run/main.go — An agent stuck in a loop, stopped by its
// run's limits before it spends more.
//
// The agent plans a trip one step at a time. It asks the model for the next
// step until a reply contains "DONE", but its prompt never asks the model to
// say that. The prompt and the code disagree about how the agent finishes,
// which is a common way for an agent to loop. Each call also costs more
// than the last, because the conversation it sends keeps growing.
//
// The run's limits stop it: $0.02 for the whole run, and 10 calls at most.
// Otellix refuses the call that wouldn't fit, before it's sent.
//
// Run with:
//
//	ANTHROPIC_API_KEY=xxx go run ./examples/agent-run
//
// The calls cost about $0.02 in all. If ANTHROPIC_API_KEY is not set, a fake
// model answers instead, with typical token counts, and nothing is sent.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"strings"
	"sync/atomic"

	anthropicsdk "github.com/anthropics/anthropic-sdk-go"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/anthropic"
)

const model = "claude-sonnet-4-6"

func main() {
	shutdown := otellix.SetupDevConsole()
	defer shutdown()

	provider, sentTo := newProvider()
	counter := &requestCounter{Provider: provider}

	// Start a run for the agent's task. Every call made with ctx counts
	// towards its limits, and is traced under the run's span.
	ctx, run := otellix.StartRun(context.Background(), "trip-planner",
		otellix.WithRunID("trip-1"),
		otellix.WithRunLimit(0.02),
		otellix.WithRunMaxCalls(10),
	)

	fmt.Printf("Run limits: $%.2f and 10 calls\n\n", 0.02)

	messages := []providers.Message{{Role: "user", Content: "Plan a three-day trip to Lagos."}}
	for step := 1; ; step++ {
		result, err := otellix.Trace(ctx, counter, providers.CallParams{
			Model:        model,
			SystemPrompt: "You plan trips. Reply with the next step of the plan, in one or two sentences.",
			Messages:     messages,
			// The run's check assumes the reply uses all of MaxTokens.
			MaxTokens: 200,
		})

		var stopped *otellix.RunLimitError
		if errors.As(err, &stopped) {
			// Either limit can stop the run first: the cost limit when the
			// replies are long, and the call limit when they're short.
			if stopped.MaxCallsReached {
				fmt.Printf("🛑 Step %d refused before sending: the run has made all %d of its calls.\n", step, stopped.MaxCalls)
				fmt.Printf("   The agent stops here.\n\n")
			} else {
				fmt.Printf("🛑 Step %d refused before sending: the run has spent $%.4f of $%.2f,\n", step, stopped.CurrentSpend, stopped.Limit)
				fmt.Printf("   not enough for another call. The agent stops here.\n\n")
			}
			break
		}
		if err != nil {
			log.Fatal(err)
		}

		reply := replyText(result, step)
		fmt.Printf("Step %d: %s\n\n", step, firstLine(reply))
		if strings.Contains(reply, "DONE") {
			break // never happens: the prompt doesn't ask for it
		}
		messages = append(messages,
			providers.Message{Role: "assistant", Content: reply},
			providers.Message{Role: "user", Content: "Next step."},
		)
	}

	// End the run before reading its totals, so its span records them too.
	run.End()
	fmt.Printf("%d calls sent to %s, costing $%.4f. The refused call never left the app.\n",
		counter.sent.Load(), sentTo, run.Spend())
}

// replyText returns the text of the model's reply. The fake model has none,
// so it gets a made-up step.
func replyText(result providers.CallResult, step int) string {
	msg, ok := result.RawResponse.(*anthropicsdk.Message)
	if !ok {
		return fmt.Sprintf("Book what to see on stop %d, and check the drive to the next one.", step)
	}
	var text strings.Builder
	for _, block := range msg.Content {
		text.WriteString(block.Text)
	}
	return text.String()
}

// firstLine shortens a reply to its first line, of at most 90 characters.
func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	if len(s) > 90 {
		s = s[:87] + "..."
	}
	return s
}

// newProvider returns the Anthropic provider when a key is set, and a fake
// model otherwise, with the name to show for where calls were sent.
func newProvider() (providers.Provider, string) {
	if os.Getenv("ANTHROPIC_API_KEY") != "" {
		return anthropic.New(), "Anthropic"
	}
	fmt.Println("ANTHROPIC_API_KEY not set: using a fake model, so nothing is sent")
	return &fakeModel{}, "the fake model"
}

// fakeModel answers every call with 150 output tokens, and as many input
// tokens as the conversation it was sent, so each call of a growing
// conversation costs more, as with a real model.
type fakeModel struct {
	providers.MockProvider
}

func (m *fakeModel) Name() string { return "anthropic" }

func (m *fakeModel) Call(ctx context.Context, params providers.CallParams) (providers.CallResult, error) {
	contents := make([]string, len(params.Messages))
	for i, msg := range params.Messages {
		contents[i] = msg.Content
	}
	input := otellix.EstimateTokens(params.SystemPrompt) + otellix.EstimateTokensFromMessages(contents)
	return providers.CallResult{InputTokens: input, OutputTokens: 150, Model: params.Model}, nil
}

// requestCounter counts the calls that reach the provider, to show that a
// refused call never does. Your app doesn't need it.
type requestCounter struct {
	providers.Provider
	sent atomic.Int64
}

func (c *requestCounter) Call(ctx context.Context, params providers.CallParams) (providers.CallResult, error) {
	c.sent.Add(1)
	return c.Provider.Call(ctx, params)
}
