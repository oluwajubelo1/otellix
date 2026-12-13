// Docker Compose demo app — makes mock LLM calls to demonstrate Otellix metrics.
// No API key required — uses a mock provider.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"math/rand"
	"os"
	"time"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/exporters"
	"github.com/oluwajubelo1/otellix/providers"

	"go.opentelemetry.io/otel"
)

func main() {
	// Set up Prometheus exporter.
	promExp, err := exporters.NewPrometheusExporter()
	if err != nil {
		log.Fatalf("failed to create prometheus exporter: %v", err)
	}
	otel.SetMeterProvider(promExp.MeterProvider())

	// Also register the dev printer for visibility.
	otellix.RegisterDevPrinter()

	// Serve metrics.
	port := os.Getenv("METRICS_PORT")
	if port == "" {
		port = "9090"
	}
	go func() {
		log.Printf("Serving metrics on :%s/metrics", port)
		if err := promExp.ListenAndServe(":" + port); err != nil {
			log.Fatalf("metrics server failed: %v", err)
		}
	}()

	// Budget config for the demo.
	budgetCfg := &otellix.BudgetConfig{
		PerUserLimit:    5.00,
		PerProjectLimit: 50.00,
		// Calls with no user share one limit instead of skipping user limits.
		UnattributedLimit: 10.00,
		FallbackAction:    otellix.FallbackNotify,
		ResetInterval:     24 * time.Hour,
	}

	// Simulated features, users, and models.
	features := []string{"chat", "search", "summarize", "translate", "code-review"}
	users := []string{"usr_001", "usr_002", "usr_003", "usr_004", "usr_005"}
	models := []struct {
		provider string
		model    string
	}{
		{"anthropic", "claude-sonnet-4-6"},
		{"anthropic", "claude-haiku-4-5"},
		{"openai", "gpt-4o"},
		{"openai", "gpt-4o-mini"},
		{"gemini", "gemini-2.5-flash"},
	}

	log.Println("Starting Otellix demo — making mock LLM calls every 6 seconds...")

	// Make ~10 calls per minute with randomised parameters.
	ticker := time.NewTicker(6 * time.Second)
	defer ticker.Stop()

	for range ticker.C {
		m := models[rand.Intn(len(models))]
		feature := features[rand.Intn(len(features))]
		user := users[rand.Intn(len(users))]
		// Leave ~1 in 6 calls without a user, like a background job or a
		// handler that forgot to pass one, so the unattributed panels have data.
		if rand.Intn(6) == 0 {
			user = ""
		}

		mock := &providers.MockProvider{
			ProviderName: m.provider,
			Result: providers.CallResult{
				InputTokens:     int64(100 + rand.Intn(2000)),
				OutputTokens:    int64(50 + rand.Intn(1500)),
				CacheReadTokens: int64(rand.Intn(200)),
				Model:           m.model,
			},
		}

		// Randomly simulate errors (~10% of calls).
		if rand.Float64() < 0.10 {
			mock.Err = &providers.ProviderError{
				Provider: m.provider,
				Model:    m.model,
				Err:      fmt.Errorf("simulated API error"),
			}
		}

		params := providers.CallParams{
			Model:    m.model,
			Messages: []providers.Message{{Role: "user", Content: "Demo prompt"}},
		}
		opts := []otellix.Option{
			otellix.WithProvider(m.provider),
			otellix.WithFeatureID(feature),
			otellix.WithUserID(user),
			otellix.WithProjectID("demo-project"),
			otellix.WithBudgetConfig(budgetCfg),
		}
		var err error
		if feature == "chat" {
			// Chat answers stream, as in a chat UI, and take a while to
			// start, so the time to first chunk panel has data.
			wait := time.Duration(200+rand.Intn(1300)) * time.Millisecond
			err = streamCall(slowStart{mock, wait}, params, opts)
		} else {
			_, err = otellix.Trace(context.Background(), mock, params, opts...)
		}
		if err != nil {
			log.Printf("Call error (expected in demo): %v", err)
		}
	}
}

// slowStart is a mock provider whose streams take wait to start, like a
// model working out the first words of its answer.
type slowStart struct {
	*providers.MockProvider
	wait time.Duration
}

func (p slowStart) Stream(ctx context.Context, params providers.CallParams) (providers.Stream, error) {
	time.Sleep(p.wait)
	return p.MockProvider.Stream(ctx, params)
}

// streamCall streams an answer from provider and reads it to the end.
func streamCall(provider providers.Provider, params providers.CallParams, opts []otellix.Option) error {
	stream, err := otellix.TraceStream(context.Background(), provider, params, opts...)
	if err != nil {
		return err
	}
	defer func() { _ = stream.Close() }()
	for {
		if _, err := stream.Recv(); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return err
		}
	}
}
