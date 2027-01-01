// Package providers defines the interface that all LLM provider wrappers implement.
package providers

import (
	"context"
	"fmt"
	"io"
	"sync"
)

// CallResult holds the standardized response from any LLM provider call.
type CallResult struct {
	// InputTokens is the number of tokens in the prompt/input.
	InputTokens int64

	// OutputTokens is the number of tokens in the completion/output.
	OutputTokens int64

	// CacheReadTokens is the number of tokens read from cache (cache hits).
	CacheReadTokens int64

	// CacheWriteTokens is the number of tokens used to create/update cache (cache creation).
	CacheWriteTokens int64

	// Model is the actual model used (may differ from requested if provider auto-selects).
	Model string

	// RawResponse holds the provider's raw response for caller inspection.
	RawResponse interface{}
}

// CallParams holds the parameters for an LLM provider call.
type CallParams struct {
	// Model is the model identifier to use.
	Model string

	// Messages is the conversation messages to send.
	Messages []Message

	// MaxTokens is the maximum number of tokens to generate.
	MaxTokens int

	// Temperature controls randomness (0.0–1.0). Nil means use provider default.
	Temperature *float64

	// SystemPrompt is the system-level instruction.
	SystemPrompt string

	// Extra holds provider-specific parameters not covered by the standard fields.
	Extra map[string]interface{}
}

// Message represents a single message in a conversation.
type Message struct {
	Role    string // "user", "assistant", "system"
	Content string
}

// StreamEvent represents a single chunk of data streamed from the provider.
type StreamEvent struct {
	Token        string
	InputTokens  int64 // Available if provider reports usage mid-stream or at end
	OutputTokens int64 // Available if provider reports usage mid-stream or at end

	// CacheReadTokens and CacheWriteTokens are the prompt-cache tokens read
	// and written, when the provider reports them. As in CallResult,
	// InputTokens doesn't include them.
	CacheReadTokens  int64
	CacheWriteTokens int64
}

// Stream represents an active stream from a provider.
type Stream interface {
	// Recv returns the next event. Returns io.EOF when the stream is completely finished.
	// The event returned with io.EOF, or with an error, may carry the
	// stream's final usage, which TraceStream counts.
	Recv() (StreamEvent, error)
	// Close terminates the stream early and releases resources.
	Close() error
}

// Provider is the interface that every LLM provider wrapper must implement.
// It abstracts the differences between providers into a single Call method.
type Provider interface {
	// Call sends a request to the LLM and returns a standardized result.
	Call(ctx context.Context, params CallParams) (CallResult, error)

	// Stream sends a request to the LLM and streams the response back.
	Stream(ctx context.Context, params CallParams) (Stream, error)

	// Name returns the provider identifier (e.g. "anthropic", "openai").
	Name() string
}

// ModalityReporter is an optional interface for a Provider that knows the
// modality of every token it counts: "text", "image" or "audio".
//
// Otellix records it as gen_ai.token.modality on the OpenTelemetry GenAI
// token metrics. For a provider that doesn't implement ModalityReporter, or
// reports any other value, the modality is "unknown", as the conventions
// require when it can't be known.
type ModalityReporter interface {
	TokenModality() string
}

// ServerAddressReporter is an optional interface for a Provider that knows the
// host and port of the server it calls.
//
// Otellix records them as server.address and server.port on the call's span
// and on the OpenTelemetry GenAI metrics. When address is empty, neither is
// recorded. When port is 0 or negative, server.port is left out.
type ServerAddressReporter interface {
	ServerAddress() (address string, port int)
}

// --- Error types ---

// RateLimitError is returned when the provider responds with HTTP 429.
type RateLimitError struct {
	Provider   string
	Model      string
	RetryAfter string // value of Retry-After header, if present
	Err        error
}

func (e *RateLimitError) Error() string {
	msg := fmt.Sprintf("%s/%s: rate limit exceeded", e.Provider, e.Model)
	if e.RetryAfter != "" {
		msg += fmt.Sprintf(" (retry after %s)", e.RetryAfter)
	}
	return msg
}

func (e *RateLimitError) Unwrap() error { return e.Err }

// TimeoutError is returned when the call exceeds the context deadline.
type TimeoutError struct {
	Provider string
	Model    string
	Err      error
}

func (e *TimeoutError) Error() string {
	return fmt.Sprintf("%s/%s: request timed out", e.Provider, e.Model)
}

func (e *TimeoutError) Unwrap() error { return e.Err }

// ProviderError is a general error from a provider call, wrapping the original error
// with provider and model context.
type ProviderError struct {
	Provider string
	Model    string
	Err      error
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("%s/%s: %v", e.Provider, e.Model, e.Err)
}

func (e *ProviderError) Unwrap() error { return e.Err }

// --- Mock provider for testing ---

// MockProvider is a test double that returns preconfigured results.
type MockProvider struct {
	mu           sync.Mutex
	ProviderName string
	Result       CallResult
	Err          error
	CallCount    int
	LastParams   CallParams
}

func (m *MockProvider) Call(ctx context.Context, params CallParams) (CallResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.CallCount++
	m.LastParams = params
	if m.Err != nil {
		return CallResult{}, m.Err
	}
	result := m.Result
	if result.Model == "" {
		result.Model = params.Model
	}
	return result, nil
}

// mockStream streams tokens, then ends with io.EOF and result's usage.
type mockStream struct {
	tokens []string
	idx    int
	result CallResult
}

func (s *mockStream) Recv() (StreamEvent, error) {
	if s.idx >= len(s.tokens) {
		return StreamEvent{
			InputTokens:      s.result.InputTokens,
			OutputTokens:     s.result.OutputTokens,
			CacheReadTokens:  s.result.CacheReadTokens,
			CacheWriteTokens: s.result.CacheWriteTokens,
		}, io.EOF
	}
	tok := s.tokens[s.idx]
	s.idx++
	return StreamEvent{Token: tok}, nil
}

func (s *mockStream) Close() error {
	return nil
}

func (m *MockProvider) Stream(ctx context.Context, params CallParams) (Stream, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.CallCount++
	m.LastParams = params
	if m.Err != nil {
		return nil, m.Err
	}
	result := m.Result
	if result.Model == "" {
		result.Model = params.Model
	}
	return &mockStream{tokens: []string{"mock", " ", "stream", " ", "response"}, result: result}, nil
}

func (m *MockProvider) Name() string {
	if m.ProviderName != "" {
		return m.ProviderName
	}
	return "mock"
}
