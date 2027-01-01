// Package openai provides an Otellix provider wrapper for the OpenAI API.
package openai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/oluwajubelo1/otellix/providers"

	openaisdk "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/packages/ssestream"
)

// Provider wraps the official OpenAI Go SDK and implements providers.Provider.
type Provider struct {
	client openaisdk.Client
}

// New creates a new OpenAI provider. The API key is read from OPENAI_API_KEY
// environment variable by default, or can be passed via options.
func New(opts ...option.RequestOption) *Provider {
	client := openaisdk.NewClient(opts...)
	return &Provider{client: client}
}

// Name returns the provider identifier.
func (p *Provider) Name() string { return "openai" }

// TokenModality reports that every token the provider counts is text: it
// sends messages as text and returns the text of the response.
func (p *Provider) TokenModality() string { return "text" }

// Call sends a chat completion request to the OpenAI API and returns a standardised CallResult.
func (p *Provider) Call(ctx context.Context, params providers.CallParams) (providers.CallResult, error) {
	model := params.Model
	if model == "" {
		model = "gpt-4o"
	}

	// Build messages.
	messages := make([]openaisdk.ChatCompletionMessageParamUnion, 0, len(params.Messages)+1)

	// Add system prompt if provided.
	if params.SystemPrompt != "" {
		messages = append(messages, openaisdk.SystemMessage(params.SystemPrompt))
	}

	for _, msg := range params.Messages {
		switch msg.Role {
		case "user":
			messages = append(messages, openaisdk.UserMessage(msg.Content))
		case "assistant":
			messages = append(messages, openaisdk.AssistantMessage(msg.Content))
		}
	}

	// Build request params.
	reqParams := openaisdk.ChatCompletionNewParams{
		Model:    openaisdk.ChatModel(model),
		Messages: messages,
	}

	if params.MaxTokens > 0 {
		reqParams.MaxCompletionTokens = openaisdk.Int(int64(params.MaxTokens))
	}

	if params.Temperature != nil {
		reqParams.Temperature = openaisdk.Float(*params.Temperature)
	}

	// Execute the API call.
	resp, err := p.client.Chat.Completions.New(ctx, reqParams)
	if err != nil {
		return providers.CallResult{}, classifyError(model, err)
	}

	// Map response to standardised CallResult. OpenAI's prompt_tokens
	// includes cached tokens, which are priced separately, so they are
	// taken out of InputTokens to avoid charging them twice.
	cached := int64(resp.Usage.PromptTokensDetails.CachedTokens)
	return providers.CallResult{
		InputTokens:     int64(resp.Usage.PromptTokens) - cached,
		OutputTokens:    int64(resp.Usage.CompletionTokens),
		CacheReadTokens: cached,
		Model:           resp.Model,
		RawResponse:     resp,
	}, nil
}

// classifyError wraps raw errors with typed Otellix error types.
func classifyError(model string, err error) error {
	if err == nil {
		return nil
	}

	if errors.Is(err, context.DeadlineExceeded) {
		return &providers.TimeoutError{Provider: "openai", Model: model, Err: err}
	}
	if errors.Is(err, context.Canceled) {
		return &providers.TimeoutError{Provider: "openai", Model: model, Err: err}
	}

	var apiErr *openaisdk.Error
	if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests {
		return &providers.RateLimitError{
			Provider:   "openai",
			Model:      model,
			RetryAfter: apiErr.Response.Header.Get("Retry-After"),
			Err:        err,
		}
	}

	return &providers.ProviderError{
		Provider: "openai",
		Model:    model,
		Err:      fmt.Errorf("API call failed: %w", err),
	}
}

// Stream sends a chat completion request to the OpenAI API and streams the response back.
func (p *Provider) Stream(ctx context.Context, params providers.CallParams) (providers.Stream, error) {
	model := params.Model
	if model == "" {
		model = "gpt-4o"
	}

	// Build messages.
	messages := make([]openaisdk.ChatCompletionMessageParamUnion, 0, len(params.Messages)+1)
	if params.SystemPrompt != "" {
		messages = append(messages, openaisdk.SystemMessage(params.SystemPrompt))
	}
	for _, msg := range params.Messages {
		switch msg.Role {
		case "user":
			messages = append(messages, openaisdk.UserMessage(msg.Content))
		case "assistant":
			messages = append(messages, openaisdk.AssistantMessage(msg.Content))
		}
	}

	// Build request params. OpenAI sends a stream's usage only when
	// stream_options.include_usage asks for it, in a last chunk with no
	// choices. Without it, the stream's cost would be a guess.
	reqParams := openaisdk.ChatCompletionNewParams{
		Model:    openaisdk.ChatModel(model),
		Messages: messages,
		StreamOptions: openaisdk.ChatCompletionStreamOptionsParam{
			IncludeUsage: openaisdk.Bool(true),
		},
	}
	if params.MaxTokens > 0 {
		reqParams.MaxCompletionTokens = openaisdk.Int(int64(params.MaxTokens))
	}
	if params.Temperature != nil {
		reqParams.Temperature = openaisdk.Float(*params.Temperature)
	}

	// Execute the streaming API call.
	stream := p.client.Chat.Completions.NewStreaming(ctx, reqParams)

	return &openaiStream{
		stream: stream,
		model:  model,
	}, nil
}

type openaiStream struct {
	stream *ssestream.Stream[openaisdk.ChatCompletionChunk]
	model  string
}

func (s *openaiStream) Recv() (providers.StreamEvent, error) {
	if !s.stream.Next() {
		if err := s.stream.Err(); err != nil {
			return providers.StreamEvent{}, classifyError(s.model, err)
		}
		return providers.StreamEvent{}, io.EOF
	}

	chunk := s.stream.Current()
	event := providers.StreamEvent{}

	if len(chunk.Choices) > 0 {
		event.Token = chunk.Choices[0].Delta.Content
	}

	// The last chunk carries the usage that stream_options asked for.
	if chunk.Usage.PromptTokens > 0 {
		event.CacheReadTokens = int64(chunk.Usage.PromptTokensDetails.CachedTokens)
		event.InputTokens = int64(chunk.Usage.PromptTokens) - event.CacheReadTokens
		event.OutputTokens = int64(chunk.Usage.CompletionTokens)
	}

	return event, nil
}

func (s *openaiStream) Close() error {
	return s.stream.Close()
}
