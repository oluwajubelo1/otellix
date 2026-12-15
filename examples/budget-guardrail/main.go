// examples/budget-guardrail/main.go — A per-user budget that refuses a call
// before it's sent.
//
// alice keeps asking questions until the budget can't cover another answer.
// Otellix then refuses the call without sending it, so it costs nothing.
// bob's call still goes through, because each user has their own budget.
//
// Run with:
//
//	ANTHROPIC_API_KEY=xxx go run ./examples/budget-guardrail
//
// The calls cost about $0.02 in all. If ANTHROPIC_API_KEY is not set, a mock
// provider returns typical token counts instead, and nothing is sent.
package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"sync/atomic"
	"time"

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

	// Create the budget once and share it, so spend adds up across calls.
	// The limit is tiny so the demo reaches it in a few calls. In production
	// it might be a few dollars a day.
	budget := &otellix.BudgetConfig{
		PerUserLimit:   0.015,
		FallbackAction: otellix.FallbackBlock,
		ResetInterval:  24 * time.Hour,
	}

	fmt.Printf("Budget: $%.3f a day for each user\n\n", budget.PerUserLimit)

	ctx := context.Background()
	calls := 0
	for _, topic := range []string{"goroutines", "channels", "interfaces", "generics", "contexts", "slices"} {
		fmt.Printf("alice asks about %s\n", topic)
		calls++
		err := ask(ctx, counter, budget, "alice", topic)

		var exceeded *otellix.BudgetExceededError
		if errors.As(err, &exceeded) {
			fmt.Printf("🚫 Refused before sending: alice has spent $%.4f of $%.4f,\n", exceeded.CurrentSpend, exceeded.Limit)
			fmt.Printf("   not enough for another answer.\n\n")
			break
		}
		if err != nil {
			log.Fatal(err)
		}
	}

	fmt.Println("bob asks about goroutines")
	calls++
	if err := ask(ctx, counter, budget, "bob", "goroutines"); err != nil {
		log.Fatal(err)
	}

	fmt.Printf("%d calls made, %d sent to %s. The refused call never left the app.\n", calls, counter.sent.Load(), sentTo)
}

// ask asks the model to explain a Go topic, for user, within the budget.
func ask(ctx context.Context, p providers.Provider, budget *otellix.BudgetConfig, user, topic string) error {
	_, err := otellix.Trace(ctx, p, providers.CallParams{
		Model: model,
		// The budget check assumes the answer uses all of MaxTokens, so
		// spend can't go over the limit.
		MaxTokens: 300,
		Messages: []providers.Message{
			{Role: "user", Content: "Explain Go " + topic + " in about 200 words."},
		},
	},
		otellix.WithFeatureID("go-tutor"),
		otellix.WithUserID(user),
		otellix.WithBudgetConfig(budget),
	)
	return err
}

// newProvider returns the Anthropic provider when a key is set, and a mock
// otherwise, with the name to show for where calls were sent.
func newProvider() (providers.Provider, string) {
	if os.Getenv("ANTHROPIC_API_KEY") != "" {
		return anthropic.New(), "Anthropic"
	}
	fmt.Println("ANTHROPIC_API_KEY not set: using a mock provider, so nothing is sent")
	return &providers.MockProvider{
		ProviderName: "anthropic",
		Result:       providers.CallResult{InputTokens: 18, OutputTokens: 280, Model: model},
	}, "the mock provider"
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
