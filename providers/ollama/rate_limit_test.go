package ollama_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/ollama"
	"github.com/oluwajubelo1/otellix/providers/providertest"
)

// TestOllamaRateLimit checks that an HTTP 429 is returned as a RateLimitError,
// for calls and for streams, and that other statuses return a ProviderError.
func TestOllamaRateLimit(t *testing.T) {
	params := providers.CallParams{Model: "llama3.2", Messages: []providers.Message{{Role: "user", Content: "Hi"}}}
	provider := func(t *testing.T, status int) providers.Provider {
		t.Helper()
		resp := providertest.NewJSONResponse(status, map[string]any{"error": "it broke"})
		resp.Header.Set("Retry-After", "30")
		client := providertest.NewMockClient(resp, nil)
		return ollama.New(ollama.WithHTTPClient(client))
	}
	calls := map[string]func(providers.Provider) error{
		"call": func(p providers.Provider) error {
			_, err := p.Call(context.Background(), params)
			return err
		},
		"stream": func(p providers.Provider) error {
			stream, err := p.Stream(context.Background(), params)
			if err != nil {
				return err
			}
			defer func() { _ = stream.Close() }()
			_, err = stream.Recv()
			return err
		},
	}
	for name, call := range calls {
		t.Run(name, func(t *testing.T) {
			err := call(provider(t, http.StatusTooManyRequests))
			var limit *providers.RateLimitError
			if !errors.As(err, &limit) {
				t.Fatalf("a 429 gave %T: %v, want a RateLimitError", err, err)
			}
			if limit.Provider != "ollama" || limit.Model != "llama3.2" || limit.RetryAfter != "30" {
				t.Errorf("got %+v, want ollama, llama3.2 and a RetryAfter of %q", limit, "30")
			}
			if limit.Err == nil || !strings.Contains(limit.Err.Error(), "429") || !strings.Contains(limit.Err.Error(), "it broke") {
				t.Errorf("got Err=%v, want wrapped HTTP 429 and response body", limit.Err)
			}

			err = call(provider(t, http.StatusBadRequest))
			var failure *providers.ProviderError
			if !errors.As(err, &failure) {
				t.Fatalf("a 400 gave %T: %v, want a ProviderError", err, err)
			}
			if !strings.Contains(failure.Error(), "400") || !strings.Contains(failure.Error(), "it broke") {
				t.Errorf("got error %q, want HTTP 400 and response body", failure.Error())
			}
		})
	}
}
