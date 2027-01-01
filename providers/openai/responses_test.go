package openai_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/responses"

	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/openai"
)

// responsesProvider returns a provider whose requests are answered with
// status and body, and the last request it sent.
func responsesProvider(status int, contentType, body string) (*openai.ResponsesProvider, *sentRequest) {
	sent := &sentRequest{}
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			return nil, err
		}
		sent.method, sent.path, sent.body = r.Method, r.URL.Path, nil
		if err := json.Unmarshal(data, &sent.body); err != nil {
			return nil, err
		}
		return &http.Response{
			StatusCode: status,
			Header:     http.Header{"Content-Type": {contentType}},
			Body:       io.NopCloser(strings.NewReader(body)),
			Request:    r,
		}, nil
	})}
	return openai.NewResponses(option.WithHTTPClient(client), option.WithAPIKey("test-key"), option.WithMaxRetries(0)), sent
}

type sentRequest struct {
	method, path string
	body         map[string]any
}

const responseBody = `{
	"id": "resp_1", "object": "response", "status": "completed", "model": "gpt-5.4-pro-2026-03-05",
	"output": [{"type": "message", "role": "assistant", "content": [{"type": "output_text", "text": "Hello world"}]}],
	"usage": {"input_tokens": 1000, "output_tokens": 20, "input_tokens_details": {"cached_tokens": 800}}
}`

func TestResponsesCall(t *testing.T) {
	p, sent := responsesProvider(http.StatusOK, "application/json", responseBody)
	temperature := 0.5
	result, err := p.Call(context.Background(), providers.CallParams{
		Model:        "gpt-5.4-pro",
		SystemPrompt: "Be brief.",
		Messages: []providers.Message{
			{Role: "user", Content: "Hi"},
			{Role: "assistant", Content: "Hello"},
			{Role: "user", Content: "Again"},
		},
		MaxTokens:   200,
		Temperature: &temperature,
	})
	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}

	if sent.method != http.MethodPost || !strings.HasSuffix(sent.path, "/responses") {
		t.Errorf("the call was %s %s, want POST /responses", sent.method, sent.path)
	}
	want := map[string]any{
		"model":        "gpt-5.4-pro",
		"instructions": "Be brief.",
		"input": []any{
			map[string]any{"role": "user", "content": "Hi"},
			map[string]any{"role": "assistant", "content": "Hello"},
			map[string]any{"role": "user", "content": "Again"},
		},
		"max_output_tokens": 200.0,
		"temperature":       0.5,
	}
	if !reflect.DeepEqual(sent.body, want) {
		t.Errorf("the call sent %v, want %v", sent.body, want)
	}

	// Cached tokens are in input_tokens too, and mustn't be charged twice.
	if result.InputTokens != 200 || result.CacheReadTokens != 800 || result.OutputTokens != 20 {
		t.Errorf("got %+v, want 200 uncached input tokens, 800 cached and 20 output", result)
	}
	if result.Model != "gpt-5.4-pro-2026-03-05" {
		t.Errorf("got the model %q, want the one in the response", result.Model)
	}
	raw, ok := result.RawResponse.(*responses.Response)
	if !ok || raw.OutputText() != "Hello world" {
		t.Errorf("got the raw response %v, want one with the text Hello world", result.RawResponse)
	}
}

// TestResponsesCallDefaults checks that parameters that aren't set are left
// out of the request, except for the model, which has New's default.
func TestResponsesCallDefaults(t *testing.T) {
	p, sent := responsesProvider(http.StatusOK, "application/json", responseBody)
	if _, err := p.Call(context.Background(), providers.CallParams{Messages: []providers.Message{{Role: "user", Content: "Hi"}}}); err != nil {
		t.Fatalf("Call failed: %v", err)
	}
	want := map[string]any{"model": "gpt-4o", "input": []any{map[string]any{"role": "user", "content": "Hi"}}}
	if !reflect.DeepEqual(sent.body, want) {
		t.Errorf("the call sent %v, want %v", sent.body, want)
	}
}

func TestResponsesCallErrors(t *testing.T) {
	failed := func(code string) string {
		return `{"id": "resp_1", "status": "failed", "error": {"code": "` + code + `", "message": "it broke"}, "usage": {"input_tokens": 10, "output_tokens": 5}}`
	}
	tests := []struct {
		name      string
		status    int
		body      string
		rateLimit bool
		output    int64
	}{
		{"HTTP error", http.StatusNotFound, `{"error": {"message": "it broke"}}`, false, 0},
		{"failed response", http.StatusOK, failed("server_error"), false, 5},
		{"failed response, rate limit", http.StatusOK, failed("rate_limit_exceeded"), true, 5},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _ := responsesProvider(tt.status, "application/json", tt.body)
			result, err := p.Call(context.Background(), providers.CallParams{Model: "gpt-5.4-pro"})
			checkError(t, err, tt.rateLimit)
			if result.OutputTokens != tt.output {
				t.Errorf("got %d output tokens, want %d", result.OutputTokens, tt.output)
			}
		})
	}
}

func checkError(t *testing.T, err error, rateLimit bool) {
	t.Helper()
	var limit *providers.RateLimitError
	var failure *providers.ProviderError
	if rateLimit && !errors.As(err, &limit) {
		t.Errorf("got the error %v, want a RateLimitError", err)
	}
	if !rateLimit && (!errors.As(err, &failure) || !strings.Contains(err.Error(), "it broke")) {
		t.Errorf("got the error %v, want a ProviderError with OpenAI's message", err)
	}
}

// sse formats events as OpenAI sends them, each named after its type.
func sse(events ...string) string {
	var b strings.Builder
	for _, data := range events {
		var evt struct {
			Type string `json:"type"`
		}
		_ = json.Unmarshal([]byte(data), &evt)
		b.WriteString("event: " + evt.Type + "\ndata: " + data + "\n\n")
	}
	return b.String()
}

// readStream reads a stream to its end, and returns its text, the last event
// with usage and the error that ended it, or nil for io.EOF.
func readStream(t *testing.T, p providers.Provider) (string, providers.StreamEvent, error) {
	t.Helper()
	stream, err := p.Stream(context.Background(), providers.CallParams{
		Model:    "gpt-5.4-pro",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	})
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	defer func() { _ = stream.Close() }()

	var text string
	var usage providers.StreamEvent
	for {
		evt, err := stream.Recv()
		text += evt.Token
		if evt.InputTokens > 0 || evt.OutputTokens > 0 {
			usage = evt
		}
		if errors.Is(err, io.EOF) {
			return text, usage, nil
		}
		if err != nil {
			return text, usage, err
		}
		if evt == (providers.StreamEvent{}) {
			t.Error("got an event with no text and no usage")
		}
	}
}

func TestResponsesStream(t *testing.T) {
	for _, last := range []string{"completed", "incomplete"} {
		t.Run(last, func(t *testing.T) {
			p, sent := responsesProvider(http.StatusOK, "text/event-stream", sse(
				`{"type": "response.created", "response": {"id": "resp_1", "usage": null}}`,
				`{"type": "response.output_text.delta", "delta": "Hello"}`,
				`{"type": "response.output_text.delta", "delta": " world"}`,
				`{"type": "response.output_text.done", "text": "Hello world"}`,
				`{"type": "response.`+last+`", "response": {"id": "resp_1", "usage": {"input_tokens": 1000, "output_tokens": 20, "input_tokens_details": {"cached_tokens": 800}}}}`,
			))
			text, usage, err := readStream(t, p)
			if err != nil {
				t.Fatalf("Recv failed: %v", err)
			}
			if !strings.HasSuffix(sent.path, "/responses") || sent.body["stream"] != true {
				t.Errorf("the stream's request was %s with %v, want /responses with stream set", sent.path, sent.body)
			}
			if text != "Hello world" {
				t.Errorf("got the text %q, want Hello world", text)
			}
			if usage.InputTokens != 200 || usage.CacheReadTokens != 800 || usage.OutputTokens != 20 {
				t.Errorf("got %+v, want 200 uncached input tokens, 800 cached and 20 output", usage)
			}
		})
	}
}

func TestResponsesStreamErrors(t *testing.T) {
	const delta = `{"type": "response.output_text.delta", "delta": "Hel"}`
	failed := func(code string) string {
		return sse(delta, `{"type": "response.failed", "response": {"error": {"code": "`+code+`", "message": "it broke"}, "usage": {"input_tokens": 10, "output_tokens": 5}}}`)
	}
	tests := []struct {
		name      string
		status    int
		body      string
		rateLimit bool
		text      string
		output    int64
	}{
		{"HTTP error", http.StatusNotFound, `{"error": {"message": "it broke"}}`, false, "", 0},
		{"response.failed", http.StatusOK, failed("server_error"), false, "Hel", 5},
		{"response.failed, rate limit", http.StatusOK, failed("rate_limit_exceeded"), true, "Hel", 5},
		{"error event", http.StatusOK, sse(delta, `{"type": "error", "code": "server_error", "message": "it broke", "param": null}`), false, "Hel", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p, _ := responsesProvider(tt.status, "text/event-stream", tt.body)
			text, usage, err := readStream(t, p)
			checkError(t, err, tt.rateLimit)
			if text != tt.text || usage.OutputTokens != tt.output {
				t.Errorf("got the text %q and %d output tokens, want %q and %d", text, usage.OutputTokens, tt.text, tt.output)
			}
		})
	}
}
