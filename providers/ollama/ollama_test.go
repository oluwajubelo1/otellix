package ollama_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/oluwajubelo1/otellix/providers"
	"github.com/oluwajubelo1/otellix/providers/ollama"
)

func TestOllamaCall(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp := map[string]interface{}{
			"model":             "llama3",
			"message":           map[string]string{"role": "assistant", "content": "Hello"},
			"prompt_eval_count": 10,
			"eval_count":        20,
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
	defer server.Close()

	p := ollama.New(ollama.WithBaseURL(server.URL))

	result, err := p.Call(context.Background(), providers.CallParams{
		Model:    "llama3",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	})

	if err != nil {
		t.Fatalf("Call failed: %v", err)
	}

	if result.InputTokens != 10 || result.OutputTokens != 20 {
		t.Errorf("Unexpected tokens: %+v", result)
	}
}

func TestOllamaStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")

		// Chunk 1
		_, _ = fmt.Fprintln(w, `{"message": {"content": "Hello"}, "done": false}`)
		// Chunk 2
		_, _ = fmt.Fprintln(w, `{"message": {"content": " world"}, "done": false}`)
		// Final Chunk
		_, _ = fmt.Fprintln(w, `{"message": {"content": ""}, "done": true, "prompt_eval_count": 10, "eval_count": 20}`)
	}))
	defer server.Close()

	p := ollama.New(ollama.WithBaseURL(server.URL))

	stream, err := p.Stream(context.Background(), providers.CallParams{
		Model:    "llama3",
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
			if err == io.EOF {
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

func TestOllamaStreamHTTPError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_, _ = fmt.Fprint(w, `{"error": "model 'missing' not found"}`)
	}))
	defer server.Close()

	p := ollama.New(ollama.WithBaseURL(server.URL))
	stream, err := p.Stream(context.Background(), providers.CallParams{Model: "missing"})
	if stream != nil {
		t.Error("expected no stream on an HTTP error")
	}

	var provErr *providers.ProviderError
	if !errors.As(err, &provErr) {
		t.Fatalf("expected *providers.ProviderError, got %T: %v", err, err)
	}
	if provErr.Provider != "ollama" || provErr.Model != "missing" {
		t.Errorf("unexpected provider error fields: %+v", provErr)
	}
	if !strings.Contains(err.Error(), "HTTP 404") || !strings.Contains(err.Error(), "not found") {
		t.Errorf("expected the status and response body in the error, got %q", err.Error())
	}
}

// streamOf serves the given lines as an Ollama stream and returns what Recv
// gave before it stopped, and the error it stopped with.
func streamOf(t *testing.T, lines ...string) (string, error) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/x-ndjson")
		for _, line := range lines {
			_, _ = fmt.Fprintln(w, line)
		}
	}))
	defer server.Close()

	p := ollama.New(ollama.WithBaseURL(server.URL))
	stream, err := p.Stream(context.Background(), providers.CallParams{
		Model:    "llama3",
		Messages: []providers.Message{{Role: "user", Content: "Hi"}},
	})
	if err != nil {
		t.Fatalf("Stream failed: %v", err)
	}
	defer func() { _ = stream.Close() }()

	text := ""
	for {
		evt, err := stream.Recv()
		if err != nil {
			return text, err
		}
		text += evt.Token
	}
}

func TestOllamaStreamErrorLine(t *testing.T) {
	text, err := streamOf(t,
		`{"message": {"content": "Hello"}, "done": false}`,
		`{"error": "an error was encountered while running the model"}`,
	)

	if text != "Hello" {
		t.Errorf("expected the text sent before the error, got %q", text)
	}
	var provErr *providers.ProviderError
	if !errors.As(err, &provErr) {
		t.Fatalf("expected *providers.ProviderError, got %T: %v", err, err)
	}
	if provErr.Provider != "ollama" || provErr.Model != "llama3" {
		t.Errorf("unexpected provider error fields: %+v", provErr)
	}
	if !strings.Contains(err.Error(), "an error was encountered while running the model") {
		t.Errorf("expected Ollama's message in the error, got %q", err.Error())
	}
}

func TestOllamaStreamEndsBeforeDone(t *testing.T) {
	text, err := streamOf(t,
		`{"message": {"content": "Hello"}, "done": false}`,
		`{"message": {"content": " wor"}, "done": false}`,
	)

	if text != "Hello wor" {
		t.Errorf("expected the text sent before the stream ended, got %q", text)
	}
	if errors.Is(err, io.EOF) {
		t.Fatalf("an incomplete stream ended with io.EOF, as a complete one does")
	}
	var provErr *providers.ProviderError
	if !errors.As(err, &provErr) {
		t.Fatalf("expected *providers.ProviderError, got %T: %v", err, err)
	}
	if provErr.Provider != "ollama" || provErr.Model != "llama3" {
		t.Errorf("unexpected provider error fields: %+v", provErr)
	}
	if !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("expected the error to wrap io.ErrUnexpectedEOF, got %v", err)
	}
}

func TestOllamaStreamEmptyBody(t *testing.T) {
	if _, err := streamOf(t); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("expected io.ErrUnexpectedEOF for a stream with no lines, got %v", err)
	}
}

func TestOllamaServerAddress(t *testing.T) {
	defaultAddr, defaultPort := ollama.New().ServerAddress()
	if defaultAddr != "localhost" || defaultPort != 11434 {
		t.Errorf("default ServerAddress() = (%q, %d), want (%q, %d)", defaultAddr, defaultPort, "localhost", 11434)
	}

	for _, tc := range []struct {
		name     string
		baseURL  string
		wantAddr string
		wantPort int
	}{
		{"custom host and port", "http://ollama.internal:8080", "ollama.internal", 8080},
		{"custom host port with path", "http://ollama.internal:11435/v1/", "ollama.internal", 11435},
		{"http implicit default port", "http://ollama.example.com", "ollama.example.com", 80},
		{"https implicit default port", "https://ollama.example.com", "ollama.example.com", 443},
		{"https explicit port", "https://ollama.example.com:8443", "ollama.example.com", 8443},
		{"ipv6 with port", "http://[::1]:11434", "::1", 11434},
		{"ipv6 http implicit port", "http://[2001:db8::1]", "2001:db8::1", 80},
		{"ipv6 https implicit port", "https://[2001:db8::1]", "2001:db8::1", 443},
		{"unknown scheme no port", "ftp://ollama.example.com", "ollama.example.com", 0},
		{"unknown scheme explicit port", "ws://ollama.example.com:9000", "ollama.example.com", 9000},
		{"port out of range", "http://localhost:99999", "localhost", 0},
		{"port zero", "http://localhost:0", "localhost", 0},
		{"empty url", "", "", 0},
		{"missing scheme", "localhost:11434", "", 0},
		{"unix socket", "unix:///var/run/ollama.sock", "", 0},
		{"invalid url", "://bad", "", 0},
		{"non-numeric port", "http://localhost:abc", "", 0},
		{"unclosed ipv6", "http://[::1", "", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ollama.New(ollama.WithBaseURL(tc.baseURL))
			gotAddr, gotPort := p.ServerAddress()
			if gotAddr != tc.wantAddr || gotPort != tc.wantPort {
				t.Errorf("ServerAddress(%q) = (%q, %d), want (%q, %d)", tc.baseURL, gotAddr, gotPort, tc.wantAddr, tc.wantPort)
			}
		})
	}
}
