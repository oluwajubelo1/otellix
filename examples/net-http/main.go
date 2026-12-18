// examples/net-http/main.go — Attribute LLM calls in a plain net/http server.
// No framework and no Otellix middleware: a handler wrapper puts the user on
// the request context, and otellix.Trace reads it from r.Context().
//
// Run with:
//
//	go run examples/net-http/main.go
//	curl -H 'X-User-ID: alice' http://localhost:8080/joke
//
// If OPENAI_API_KEY is set, calls go to OpenAI. Otherwise a mock provider
// returns fixed token counts, so the example runs without a key.
package main

import (
	"fmt"
	"log"
	"net/http"
	"os"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/openai"
)

// withUser puts the caller's user ID on the request context, where every
// otellix.Trace call made by the handler picks it up.
func withUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A header is set by the caller, so the ID is unverified: calls are
		// attributed to it, but budgets won't apply limits to it. Identity
		// your auth has verified goes in otellix.ContextWithUser instead.
		// See docs/verified-identity.md.
		ctx := otellix.ContextWithUnverifiedUser(r.Context(), r.Header.Get("X-User-ID"))
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func main() {
	// 1. Setup Otellix for local development: each LLM call prints a summary.
	shutdown := otellix.SetupDev()
	defer shutdown()

	provider := newProvider()

	// 2. Define a route that calls an LLM.
	mux := http.NewServeMux()
	mux.HandleFunc("GET /joke", func(w http.ResponseWriter, r *http.Request) {
		// Notice we DON'T pass otellix.WithUserID: Trace reads the user from
		// the request context, where withUser put it.
		_, err := otellix.Trace(r.Context(), provider, providers.CallParams{
			Model:    "gpt-4o",
			Messages: []providers.Message{{Role: "user", Content: "Tell me a joke about SREs."}},
		},
			otellix.WithFeatureID("joke-generator"),
		)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		_, _ = fmt.Fprintln(w, "Check your terminal for the attributed Otellix span!")
	})

	fmt.Println("\n🚀 Otellix net/http Attribution Demo")
	fmt.Println("1. Run: curl -H 'X-User-ID: alice' http://localhost:8080/joke")
	fmt.Println("2. Observe the 'user: alice' tag in the terminal output.")

	log.Fatal(http.ListenAndServe(":8080", withUser(mux)))
}

// newProvider returns the OpenAI provider when a key is set, and a mock with
// some token counts otherwise.
func newProvider() providers.Provider {
	if os.Getenv("OPENAI_API_KEY") == "" {
		fmt.Println("OPENAI_API_KEY not set — using a mock provider")
		// Named "openai" so the summary prices the call like the real one.
		return &providers.MockProvider{
			ProviderName: "openai",
			Result:       providers.CallResult{InputTokens: 420, OutputTokens: 24},
		}
	}
	return openai.New()
}
