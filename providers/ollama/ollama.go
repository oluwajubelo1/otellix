// Package ollama provides an Otellix provider wrapper for Ollama (local LLM inference).
package ollama

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"

	"github.com/oluwajubelo1/otellix/providers"
)

const defaultBaseURL = "http://localhost:11434"

// Provider wraps Ollama's HTTP API and implements providers.Provider.
// Ollama runs locally — all models are free ($0 cost).
type Provider struct {
	baseURL    string
	httpClient *http.Client
}

// Option is a functional option for the Ollama provider.
type Option func(*Provider)

// WithBaseURL sets the Ollama server address. Default: http://localhost:11434
func WithBaseURL(url string) Option {
	return func(p *Provider) { p.baseURL = url }
}

// WithHTTPClient sets a custom HTTP client.
func WithHTTPClient(client *http.Client) Option {
	return func(p *Provider) { p.httpClient = client }
}

// New creates a new Ollama provider.
func New(opts ...Option) *Provider {
	p := &Provider{
		baseURL:    defaultBaseURL,
		httpClient: http.DefaultClient,
	}
	for _, opt := range opts {
		opt(p)
	}
	return p
}

// Name returns the provider identifier.
func (p *Provider) Name() string { return "ollama" }

// TokenModality reports that every token the provider counts is text: it
// sends messages as text and returns the text of the response.
func (p *Provider) TokenModality() string { return "text" }

// ServerAddress reports the host and port parsed from the Ollama base URL.
// It uses the URL's port when set (and in 1..65535), or 80 for http and 443
// for https. If the base URL is invalid or has no host, it returns "", 0.
func (p *Provider) ServerAddress() (address string, port int) {
	u, err := url.Parse(p.baseURL)
	if err != nil {
		return "", 0
	}
	host := u.Hostname()
	if host == "" {
		return "", 0
	}
	if rawPort := u.Port(); rawPort != "" {
		if parsed, err := strconv.Atoi(rawPort); err == nil && parsed > 0 && parsed <= 65535 {
			port = parsed
		}
	} else {
		switch u.Scheme {
		case "http":
			port = 80
		case "https":
			port = 443
		}
	}
	return host, port
}

// ollamaRequest is the request body for Ollama's /api/chat endpoint.
type ollamaRequest struct {
	Model    string          `json:"model"`
	Messages []ollamaMessage `json:"messages"`
	Stream   bool            `json:"stream"`
	Options  *ollamaOptions  `json:"options,omitempty"`
}

type ollamaMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type ollamaOptions struct {
	Temperature *float64 `json:"temperature,omitempty"`
	NumPredict  int      `json:"num_predict,omitempty"`
}

// ollamaResponse is the response body from Ollama's /api/chat endpoint.
type ollamaResponse struct {
	Model   string        `json:"model"`
	Message ollamaMessage `json:"message"`
	Done    bool          `json:"done"`
	// Error is set on a line Ollama sends when a stream fails after it started,
	// when the 200 status can no longer change.
	Error string `json:"error"`

	PromptEvalCount int64 `json:"prompt_eval_count"`
	EvalCount       int64 `json:"eval_count"`
}

// Call sends a chat request to the local Ollama server.
func (p *Provider) Call(ctx context.Context, params providers.CallParams) (providers.CallResult, error) {
	model := params.Model
	if model == "" {
		model = "llama3.2"
	}

	// Build messages.
	messages := make([]ollamaMessage, 0, len(params.Messages)+1)
	if params.SystemPrompt != "" {
		messages = append(messages, ollamaMessage{Role: "system", Content: params.SystemPrompt})
	}
	for _, msg := range params.Messages {
		messages = append(messages, ollamaMessage{Role: msg.Role, Content: msg.Content})
	}

	reqBody := ollamaRequest{
		Model:    model,
		Messages: messages,
		Stream:   false,
	}

	if params.Temperature != nil || params.MaxTokens > 0 {
		reqBody.Options = &ollamaOptions{}
		if params.Temperature != nil {
			reqBody.Options.Temperature = params.Temperature
		}
		if params.MaxTokens > 0 {
			reqBody.Options.NumPredict = params.MaxTokens
		}
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return providers.CallResult{}, fmt.Errorf("ollama: failed to marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return providers.CallResult{}, fmt.Errorf("ollama: failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return providers.CallResult{}, classifyError(model, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return providers.CallResult{}, classifyHTTPResponseError(model, resp)
	}

	var ollamaResp ollamaResponse
	if err := json.NewDecoder(resp.Body).Decode(&ollamaResp); err != nil {
		return providers.CallResult{}, fmt.Errorf("ollama: failed to decode response: %w", err)
	}

	return providers.CallResult{
		InputTokens:  ollamaResp.PromptEvalCount,
		OutputTokens: ollamaResp.EvalCount,
		Model:        ollamaResp.Model,
		RawResponse:  ollamaResp,
	}, nil
}

// classifyError wraps raw errors with typed Otellix error types.
func classifyError(model string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &providers.TimeoutError{Provider: "ollama", Model: model, Err: err}
	}
	if errors.Is(err, context.Canceled) {
		return &providers.TimeoutError{Provider: "ollama", Model: model, Err: err}
	}
	return &providers.ProviderError{
		Provider: "ollama",
		Model:    model,
		Err:      fmt.Errorf("request failed: %w", err),
	}
}

// Stream sends a chat completion request to the Ollama API and streams the response back.
func (p *Provider) Stream(ctx context.Context, params providers.CallParams) (providers.Stream, error) {
	model := params.Model
	if model == "" {
		model = "llama3.2"
	}

	messages := make([]ollamaMessage, 0, len(params.Messages)+1)
	if params.SystemPrompt != "" {
		messages = append(messages, ollamaMessage{Role: "system", Content: params.SystemPrompt})
	}
	for _, msg := range params.Messages {
		messages = append(messages, ollamaMessage{Role: msg.Role, Content: msg.Content})
	}

	reqBody := ollamaRequest{
		Model:    model,
		Messages: messages,
		Stream:   true,
	}
	if params.Temperature != nil || params.MaxTokens > 0 {
		reqBody.Options = &ollamaOptions{}
		if params.Temperature != nil {
			reqBody.Options.Temperature = params.Temperature
		}
		if params.MaxTokens > 0 {
			reqBody.Options.NumPredict = params.MaxTokens
		}
	}

	body, err := json.Marshal(reqBody)
	if err != nil {
		return nil, fmt.Errorf("ollama: failed to marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/api/chat", bytes.NewReader(body))
	if err != nil {
		return nil, fmt.Errorf("ollama: failed to create request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, classifyError(model, err)
	}

	if resp.StatusCode != http.StatusOK {
		err := classifyHTTPResponseError(model, resp)
		_ = resp.Body.Close()
		return nil, err
	}

	return &ollamaStream{
		body:    resp.Body,
		scanner: bufio.NewScanner(resp.Body),
		model:   model,
	}, nil
}

// classifyHTTPResponseError maps a non-200 Ollama HTTP response to a typed provider error.
func classifyHTTPResponseError(model string, resp *http.Response) error {
	respBody, _ := io.ReadAll(resp.Body)
	err := fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(respBody))
	if resp.StatusCode == http.StatusTooManyRequests {
		return &providers.RateLimitError{
			Provider:   "ollama",
			Model:      model,
			RetryAfter: resp.Header.Get("Retry-After"),
			Err:        err,
		}
	}
	return &providers.ProviderError{
		Provider: "ollama",
		Model:    model,
		Err:      err,
	}
}

type ollamaStream struct {
	body    io.ReadCloser
	scanner *bufio.Scanner
	model   string
	// done is true once the line with "done": true arrived. A stream that ends
	// without it is incomplete.
	done bool
}

func (s *ollamaStream) Recv() (providers.StreamEvent, error) {
	if !s.scanner.Scan() {
		if err := s.scanner.Err(); err != nil {
			return providers.StreamEvent{}, classifyError(s.model, err)
		}
		if !s.done {
			return providers.StreamEvent{}, &providers.ProviderError{
				Provider: "ollama",
				Model:    s.model,
				Err:      fmt.Errorf("stream ended before the response was done: %w", io.ErrUnexpectedEOF),
			}
		}
		return providers.StreamEvent{}, io.EOF
	}

	var resp ollamaResponse
	if err := json.Unmarshal(s.scanner.Bytes(), &resp); err != nil {
		return providers.StreamEvent{}, fmt.Errorf("ollama: failed to decode stream chunk: %w", err)
	}

	if resp.Error != "" {
		return providers.StreamEvent{}, &providers.ProviderError{
			Provider: "ollama",
			Model:    s.model,
			Err:      errors.New(resp.Error),
		}
	}

	event := providers.StreamEvent{
		Token: resp.Message.Content,
	}

	if resp.Done {
		s.done = true
		event.InputTokens = resp.PromptEvalCount
		event.OutputTokens = resp.EvalCount
	}

	return event, nil
}

func (s *ollamaStream) Close() error {
	return s.body.Close()
}
