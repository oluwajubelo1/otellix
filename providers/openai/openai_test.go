package openai_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/openai"
	"github.com/oluwajubelo1/otellix/providers/providertest"
	"github.com/openai/openai-go/option"
)

func TestOpenAICall(t *testing.T) {
	client := providertest.NewMockClient(providertest.NewJSONResponse(http.StatusOK, map[string]interface{}{
		"usage":   map[string]interface{}{"prompt_tokens": 10, "completion_tokens": 20, "prompt_tokens_details": map[string]int{"cached_tokens": 0}},
		"model":   "gpt-4o",
		"choices": []map[string]interface{}{{"message": map[string]string{"content": "Hello world"}}},
	}), nil)

	p := openai.New(option.WithHTTPClient(client), option.WithAPIKey("test-key"))

	result, err := p.Call(context.Background(), providers.CallParams{
		Model:    "gpt-4o",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	})

	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}

	if result.InputTokens != 10 || result.OutputTokens != 20 {
		t.Errorf("Unexpected tokens: %+v", result)
	}
}

// TestOpenAICallCachedTokens checks that cached prompt tokens, which OpenAI
// includes in prompt_tokens, are reported as cache reads and not also as
// input, so they aren't charged twice.
func TestOpenAICallCachedTokens(t *testing.T) {
	client := providertest.NewMockClient(providertest.NewJSONResponse(http.StatusOK, map[string]interface{}{
		"usage":   map[string]interface{}{"prompt_tokens": 1000, "completion_tokens": 20, "prompt_tokens_details": map[string]int{"cached_tokens": 800}},
		"model":   "gpt-4o",
		"choices": []map[string]interface{}{{"message": map[string]string{"content": "Hello world"}}},
	}), nil)

	p := openai.New(option.WithHTTPClient(client), option.WithAPIKey("test-key"))
	result, err := p.Call(context.Background(), providers.CallParams{
		Model:    "gpt-4o",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	})
	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}

	if result.InputTokens != 200 || result.CacheReadTokens != 800 {
		t.Errorf("expected 200 uncached input and 800 cached tokens, got %+v", result)
	}
}

func TestOpenAIStream(t *testing.T) {
	// Simulate OpenAI SSE stream
	sseData := "data: {\"choices\": [{\"delta\": {\"content\": \"Hello\"}}]}\n\n" +
		"data: {\"choices\": [{\"delta\": {\"content\": \" world\"}}]}\n\n" +
		"data: {\"usage\": {\"prompt_tokens\": 10, \"completion_tokens\": 20}}\n\n" +
		"data: [DONE]\n\n"

	client := providertest.NewMockClient(providertest.NewStreamResponse(http.StatusOK, bytes.NewReader([]byte(sseData))), nil)

	p := openai.New(option.WithHTTPClient(client), option.WithAPIKey("test-key"))

	stream, err := p.Stream(context.Background(), providers.CallParams{
		Model:    "gpt-4o",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	})
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	defer func() { _ = stream.Close() }()

	var tokens []string
	var totalInput, totalOutput int64
	for {
		evt, err := stream.Recv()
		if err != nil {
			if err.Error() == "stream closed" || err == io.EOF {
				break
			}
			t.Fatalf("Recv failed: %v", err)
		}
		if evt.Token != "" {
			tokens = append(tokens, evt.Token)
		}
		if evt.InputTokens > 0 {
			totalInput = evt.InputTokens
		}
		if evt.OutputTokens > 0 {
			totalOutput = evt.OutputTokens
		}
	}

	if totalInput != 10 || totalOutput != 20 {
		t.Errorf("Unexpected final tokens: in=%d, out=%d", totalInput, totalOutput)
	}

	joined := ""
	for _, tok := range tokens {
		joined += tok
	}
	if joined != "Hello world" {
		t.Errorf("Unexpected response: %s", joined)
	}
}

// TestOpenAIStreamAsksForUsage checks that a stream asks for its usage,
// which OpenAI sends only when stream_options.include_usage asks for it, in
// a last chunk with no choices. The usage takes the cached tokens out of
// the input, as for calls.
func TestOpenAIStreamAsksForUsage(t *testing.T) {
	sse := "data: {\"choices\": [{\"delta\": {\"content\": \"Hello\"}}]}\n\n" +
		"data: {\"choices\": [], \"usage\": {\"prompt_tokens\": 1000, \"completion_tokens\": 20, \"prompt_tokens_details\": {\"cached_tokens\": 800}}}\n\n" +
		"data: [DONE]\n\n"
	client, request := recordingClient(sse)
	p := openai.New(option.WithHTTPClient(client), option.WithAPIKey("test-key"))

	usage := drainStream(t, p)

	var body struct {
		Stream        bool `json:"stream"`
		StreamOptions struct {
			IncludeUsage bool `json:"include_usage"`
		} `json:"stream_options"`
	}
	if err := json.Unmarshal(*request, &body); err != nil {
		t.Fatalf("the request's body, %s: %v", *request, err)
	}
	if !body.Stream || !body.StreamOptions.IncludeUsage {
		t.Errorf("the request, %s, doesn't ask for the stream's usage with stream_options.include_usage", *request)
	}
	if usage.InputTokens != 200 || usage.CacheReadTokens != 800 || usage.OutputTokens != 20 {
		t.Errorf("the stream reported %+v, want 200 uncached input tokens, 800 cached and 20 output", usage)
	}
}

// TestOpenAIStreamWithoutStreamOptions checks that a client option can take
// stream_options out of the request, for an OpenAI-compatible server that
// rejects it.
func TestOpenAIStreamWithoutStreamOptions(t *testing.T) {
	client, request := recordingClient("data: {\"choices\": [{\"delta\": {\"content\": \"Hello\"}}]}\n\ndata: [DONE]\n\n")
	p := openai.New(option.WithHTTPClient(client), option.WithAPIKey("test-key"), option.WithJSONDel("stream_options"))

	drainStream(t, p)

	var body map[string]json.RawMessage
	if err := json.Unmarshal(*request, &body); err != nil {
		t.Fatalf("the request's body, %s: %v", *request, err)
	}
	if _, ok := body["stream_options"]; ok {
		t.Errorf("the request, %s, has stream_options, which the client option deletes", *request)
	}
}

// TestOpenAICallWithoutStreamOptions checks that calls still work with the
// client option that takes stream_options out of streams' requests, since
// a client's options apply to all of its requests.
func TestOpenAICallWithoutStreamOptions(t *testing.T) {
	client := providertest.NewMockClient(providertest.NewJSONResponse(http.StatusOK, map[string]interface{}{
		"usage":   map[string]interface{}{"prompt_tokens": 10, "completion_tokens": 20},
		"model":   "gpt-4o",
		"choices": []map[string]interface{}{{"message": map[string]string{"content": "Hello world"}}},
	}), nil)
	p := openai.New(option.WithHTTPClient(client), option.WithAPIKey("test-key"), option.WithJSONDel("stream_options"))

	result, err := p.Call(context.Background(), providers.CallParams{
		Model:    "gpt-4o",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	})
	if err != nil || result.InputTokens != 10 || result.OutputTokens != 20 {
		t.Errorf("the call gave %+v and %v, want 10 input tokens and 20 output", result, err)
	}
}

// recordingClient returns an HTTP client that answers each request with an
// event stream of sse, and the body of the last request it got.
func recordingClient(sse string) (*http.Client, *[]byte) {
	var request []byte
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		var err error
		if request, err = io.ReadAll(r.Body); err != nil {
			return nil, err
		}
		return providertest.NewStreamResponse(http.StatusOK, strings.NewReader(sse)), nil
	})}, &request
}

// drainStream streams a call from p to its end, and returns the last event
// with usage.
func drainStream(t *testing.T, p *openai.Provider) providers.StreamEvent {
	t.Helper()
	stream, err := p.Stream(context.Background(), providers.CallParams{
		Model:    "gpt-4o",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	})
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	defer func() { _ = stream.Close() }()

	var usage providers.StreamEvent
	for {
		evt, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			return usage
		}
		if err != nil {
			t.Fatalf("Recv failed: %v", err)
		}
		if evt.InputTokens > 0 || evt.OutputTokens > 0 {
			usage = evt
		}
	}
}

// roundTripFunc is an http.RoundTripper made of a function.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
