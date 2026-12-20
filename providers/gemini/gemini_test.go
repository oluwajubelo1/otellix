package gemini_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/gemini"
	"github.com/oluwajubelo1/otellix/providers/providertest"
)

func TestGeminiCall(t *testing.T) {
	client := providertest.NewMockClient(providertest.NewJSONResponse(http.StatusOK, map[string]interface{}{
		"modelVersion":  "gemini-2.0-flash-001",
		"usageMetadata": map[string]int{"promptTokenCount": 10, "candidatesTokenCount": 20},
		"candidates":    []map[string]interface{}{{"content": map[string]interface{}{"parts": []map[string]string{{"text": "Hello world"}}}}},
	}), nil)

	ctx := context.Background()
	p, err := gemini.New(ctx, "test-key", gemini.WithHTTPClient(client))
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	result, err := p.Call(ctx, providers.CallParams{
		Model:    "gemini-2.0-flash",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	})

	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}

	if result.Model != "gemini-2.0-flash-001" {
		t.Errorf("Model = %q, want response version gemini-2.0-flash-001", result.Model)
	}
	if result.InputTokens != 10 || result.OutputTokens != 20 {
		t.Errorf("Unexpected tokens: %+v", result)
	}
}

// Gemini's prompt count includes cached content, and it counts thinking and
// tool results apart from the candidates and the prompt. Otellix prices
// uncached input, cache reads and output separately, so each token must be
// in exactly one of its counts.
func TestGeminiCallCountsCachedThinkingAndToolTokens(t *testing.T) {
	client := providertest.NewMockClient(providertest.NewJSONResponse(http.StatusOK, map[string]interface{}{
		"usageMetadata": map[string]int{
			"promptTokenCount":        1000,
			"cachedContentTokenCount": 800,
			"toolUsePromptTokenCount": 30,
			"candidatesTokenCount":    50,
			"thoughtsTokenCount":      200,
			"totalTokenCount":         1280,
		},
		"candidates": []map[string]interface{}{{"content": map[string]interface{}{"parts": []map[string]string{{"text": "Hello world"}}}}},
	}), nil)

	ctx := context.Background()
	p, err := gemini.New(ctx, "test-key", gemini.WithHTTPClient(client))
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	result, err := p.Call(ctx, providers.CallParams{
		Model:    "gemini-2.5-flash",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	})
	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}

	if result.Model != "gemini-2.5-flash" {
		t.Errorf("Model = %q, want requested model when modelVersion is missing", result.Model)
	}

	// 1000 prompt tokens, 800 of them cached, plus 30 from tool results.
	if result.InputTokens != 230 {
		t.Errorf("InputTokens = %d, want 230 (uncached prompt plus tool results)", result.InputTokens)
	}
	if result.CacheReadTokens != 800 {
		t.Errorf("CacheReadTokens = %d, want 800", result.CacheReadTokens)
	}
	// 50 candidate tokens plus 200 thinking tokens.
	if result.OutputTokens != 250 {
		t.Errorf("OutputTokens = %d, want 250 (candidates plus thinking)", result.OutputTokens)
	}
	if got := result.InputTokens + result.CacheReadTokens + result.OutputTokens; got != 1280 {
		t.Errorf("counts add up to %d, want Gemini's total of 1280", got)
	}
}

func TestGeminiStream(t *testing.T) {
	// Gemini streams server-sent events, one response object in each. Its
	// usage so far comes with each object.
	chunks := []map[string]interface{}{
		{
			"candidates":    []map[string]interface{}{{"content": map[string]interface{}{"parts": []map[string]string{{"text": "Hello"}}}}},
			"usageMetadata": map[string]int{"promptTokenCount": 1000, "cachedContentTokenCount": 800},
		},
		{
			"candidates": []map[string]interface{}{{"content": map[string]interface{}{"parts": []map[string]string{{"text": " world"}}}}},
			"usageMetadata": map[string]int{
				"promptTokenCount":        1000,
				"cachedContentTokenCount": 800,
				"candidatesTokenCount":    20,
				"thoughtsTokenCount":      100,
			},
		},
	}
	var body strings.Builder
	for _, chunk := range chunks {
		data, err := json.Marshal(chunk)
		if err != nil {
			t.Fatal(err)
		}
		body.WriteString("data: " + string(data) + "\n\n")
	}
	client := providertest.NewMockClient(providertest.NewStreamResponse(http.StatusOK, strings.NewReader(body.String())), nil)

	ctx := context.Background()
	p, err := gemini.New(ctx, "test-key", gemini.WithHTTPClient(client))
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}

	stream, err := p.Stream(ctx, providers.CallParams{
		Model:    "gemini-2.5-flash",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	})
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	defer func() { _ = stream.Close() }()

	// Keep the latest usage, as otellix.TraceStream does.
	var text string
	var input, output, cacheRead int64
	for {
		evt, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Recv failed: %v", err)
		}
		text += evt.Token
		if evt.InputTokens > 0 {
			input = evt.InputTokens
		}
		if evt.OutputTokens > 0 {
			output = evt.OutputTokens
		}
		if evt.CacheReadTokens > 0 {
			cacheRead = evt.CacheReadTokens
		}
	}

	if text != "Hello world" {
		t.Errorf("text = %q, want %q", text, "Hello world")
	}
	if input != 200 || cacheRead != 800 || output != 120 {
		t.Errorf("tokens: input=%d cacheRead=%d output=%d, want input=200 cacheRead=800 output=120", input, cacheRead, output)
	}
}
