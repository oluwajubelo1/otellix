package gemini_test

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/gemini"
	"github.com/oluwajubelo1/otellix/providers/providertest"
)

// TestGeminiRateLimit checks that an HTTP 429 is returned as a RateLimitError,
// for calls and for streams, and that other statuses aren't.
func TestGeminiRateLimit(t *testing.T) {
	params := providers.CallParams{Model: "gemini-2.5-flash", Messages: []providers.Message{{Role: "user", Content: "Hi"}}}
	provider := func(t *testing.T, status int) providers.Provider {
		t.Helper()
		resp := providertest.NewJSONResponse(status, map[string]any{"error": map[string]any{"code": status, "message": "it broke"}})
		resp.Header.Set("Retry-After", "30")
		client := providertest.NewMockClient(resp, nil)
		p, err := gemini.New(context.Background(), "test-key", gemini.WithHTTPClient(client))
		if err != nil {
			t.Fatal(err)
		}
		return p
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
			if limit.Provider != "gemini" || limit.Model != "gemini-2.5-flash" || limit.RetryAfter != "" {
				t.Errorf("got %+v, want gemini, gemini-2.5-flash and a RetryAfter of %q", limit, "")
			}

			err = call(provider(t, http.StatusBadRequest))
			var failure *providers.ProviderError
			if !errors.As(err, &failure) {
				t.Errorf("a 400 gave %T: %v, want a ProviderError", err, err)
			}
		})
	}
}
