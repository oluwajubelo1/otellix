package tests

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/openai/openai-go/option"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
	otellixopenai "github.com/oluwajubelo1/otellix/providers/openai"
)

// TestOpenAIStreamsAreChargedForTheirUsage checks that a stream through the
// OpenAI provider is charged for the usage OpenAI reports, rather than for
// an estimate of one output token for each chunk and no input.
func TestOpenAIStreamsAreChargedForTheirUsage(t *testing.T) {
	spans := recordSpans(t)
	budget, store := newBudget()

	text, err := streamFromOpenAI(t, budget)
	if !errors.Is(err, io.EOF) || text != "Hello" {
		t.Fatalf("the stream gave %q and ended with %v, want Hello and io.EOF", text, err)
	}

	checkStreamUsage(t, spans, openAIUsage)
	assertSpend(t, store, "user:streamer", otellix.CalculateCost("openai", "gpt-4o", openAIUsage))
}

// TestOpenAIStreamOverBudgetIsChargedForItsUsage checks what a budget that
// blocks calls does with an OpenAI stream whose usage takes it over the
// limit. OpenAI sends the usage after the text, on a chunk of its own, when
// there's nothing left to stop, so the stream ends as usual, and is charged
// for the usage. The user's next call is refused.
func TestOpenAIStreamOverBudgetIsChargedForItsUsage(t *testing.T) {
	cost := otellix.CalculateCost("openai", "gpt-4o", openAIUsage)
	store := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	// The limit covers the stream's estimate, of the prompt and one output
	// token, but not its usage.
	budget := &otellix.BudgetConfig{
		PerUserLimit:          cost / 2,
		FallbackAction:        otellix.FallbackBlock,
		Store:                 store,
		EstimatedOutputTokens: 1,
	}

	text, err := streamFromOpenAI(t, budget)
	if !errors.Is(err, io.EOF) || text != "Hello" {
		t.Fatalf("the stream gave %q and ended with %v, want Hello and io.EOF", text, err)
	}
	assertSpend(t, store, "user:streamer", cost)

	_, err = otellix.Trace(context.Background(), &providers.MockProvider{ProviderName: "openai"}, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("streamer"), otellix.WithBudgetConfig(budget))
	if !errors.As(err, new(*otellix.BudgetExceededError)) {
		t.Errorf("the user's next call ended with %v, want a BudgetExceededError", err)
	}
}

// openAIUsage is the usage of the streams from streamFromOpenAI's fake API:
// 1,000 prompt tokens, 800 of them cached, and 20 completion tokens.
var openAIUsage = providers.CallResult{InputTokens: 200, CacheReadTokens: 800, OutputTokens: 20}

// streamFromOpenAI streams a call by user "streamer" through the OpenAI
// provider, with budget, from a fake API that streams "Hello". Like OpenAI,
// the API sends the stream's usage, in a last chunk, only if the request
// asks for it with stream_options.include_usage. It returns the text
// streamed and the error that ended the stream.
func streamFromOpenAI(t *testing.T, budget *otellix.BudgetConfig) (string, error) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			StreamOptions struct {
				IncludeUsage bool `json:"include_usage"`
			} `json:"stream_options"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		events := []string{`data: {"choices": [{"delta": {"content": "Hello"}}]}`}
		if body.StreamOptions.IncludeUsage {
			events = append(events, `data: {"choices": [], "usage": {"prompt_tokens": 1000, "completion_tokens": 20, "prompt_tokens_details": {"cached_tokens": 800}}}`)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, sse(append(events, "data: [DONE]")...))
	}))
	t.Cleanup(srv.Close)
	provider := otellixopenai.New(option.WithBaseURL(srv.URL), option.WithAPIKey("test-key"))

	stream, err := otellix.TraceStream(context.Background(), provider, providers.CallParams{
		Model:    "gpt-4o",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	}, otellix.WithUserID("streamer"), otellix.WithBudgetConfig(budget))
	if err != nil {
		t.Fatalf("the stream didn't start: %v", err)
	}
	defer func() { _ = stream.Close() }()

	var text string
	for {
		evt, err := stream.Recv()
		if err != nil {
			return text, err
		}
		text += evt.Token
	}
}
