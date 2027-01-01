package openai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/oluwajubelo1/otellix/providers"

	openaisdk "github.com/openai/openai-go"
	"github.com/openai/openai-go/option"
	"github.com/openai/openai-go/packages/ssestream"
	"github.com/openai/openai-go/responses"
)

// ResponsesProvider calls OpenAI's Responses API and implements
// providers.Provider. OpenAI offers some models only there, such as
// gpt-5.4-pro and gpt-5.3-codex, and New's Chat Completions calls to them
// fail with a 404.
type ResponsesProvider struct {
	client openaisdk.Client
}

// NewResponses creates an OpenAI provider that sends its calls to the
// Responses API. It takes the same options as New.
func NewResponses(opts ...option.RequestOption) *ResponsesProvider {
	return &ResponsesProvider{client: openaisdk.NewClient(opts...)}
}

// Name returns the provider identifier. It's the same as New's, since the
// API a call goes to doesn't change its price.
func (p *ResponsesProvider) Name() string { return "openai" }

// TokenModality reports that every token the provider counts is text: it
// sends messages as text and returns the text of the response.
func (p *ResponsesProvider) TokenModality() string { return "text" }

// Call sends a request to the Responses API and returns a standardised
// CallResult. Its RawResponse is a *responses.Response, whose OutputText
// method returns the answer. A response that OpenAI reports as failed is
// returned with an error.
func (p *ResponsesProvider) Call(ctx context.Context, params providers.CallParams) (providers.CallResult, error) {
	req := responsesRequest(params)
	resp, err := p.client.Responses.New(ctx, req)
	if err != nil {
		return providers.CallResult{}, classifyError(req.Model, err)
	}

	result, _, _ := responsesAPI.ParseResponse([]byte(resp.RawJSON()))
	result.RawResponse = resp
	if resp.Status == responses.ResponseStatusFailed {
		return result, responseError(req.Model, string(resp.Error.Code), resp.Error.Message)
	}
	return result, nil
}

// Stream sends a request to the Responses API and streams the response back.
func (p *ResponsesProvider) Stream(ctx context.Context, params providers.CallParams) (providers.Stream, error) {
	req := responsesRequest(params)
	return &responsesStream{
		stream: p.client.Responses.NewStreaming(ctx, req),
		model:  req.Model,
	}, nil
}

// responsesRequest maps CallParams to a Responses API request.
func responsesRequest(params providers.CallParams) responses.ResponseNewParams {
	req := responses.ResponseNewParams{Model: params.Model}
	if req.Model == "" {
		req.Model = "gpt-4o"
	}
	if params.SystemPrompt != "" {
		req.Instructions = openaisdk.String(params.SystemPrompt)
	}

	input := make(responses.ResponseInputParam, 0, len(params.Messages))
	for _, msg := range params.Messages {
		input = append(input, responses.ResponseInputItemParamOfMessage(msg.Content, responses.EasyInputMessageRole(msg.Role)))
	}
	req.Input = responses.ResponseNewParamsInputUnion{OfInputItemList: input}

	if params.MaxTokens > 0 {
		req.MaxOutputTokens = openaisdk.Int(int64(params.MaxTokens))
	}
	if params.Temperature != nil {
		req.Temperature = openaisdk.Float(*params.Temperature)
	}
	return req
}

type responsesStream struct {
	stream *ssestream.Stream[responses.ResponseStreamEventUnion]
	model  string
}

// Recv returns the next event with text or usage, and skips the others, such
// as response.created. A response that fails ends the stream with an error,
// which comes with the usage OpenAI reports for it.
func (s *responsesStream) Recv() (providers.StreamEvent, error) {
	for s.stream.Next() {
		data := []byte(s.stream.Current().RawJSON())
		event, ok := responsesAPI.ParseEvent("", data)
		if err := s.eventError(data); err != nil {
			return event, err
		}
		if ok {
			return event, nil
		}
	}
	if err := s.stream.Err(); err != nil {
		return providers.StreamEvent{}, classifyError(s.model, err)
	}
	return providers.StreamEvent{}, io.EOF
}

// eventError returns the error of an event that ends the stream with one:
// response.failed, or error, which the SDK wraps in an object with the
// event's name and data.
func (s *responsesStream) eventError(data []byte) error {
	type apiError struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	var evt struct {
		Type     string `json:"type"`
		Response struct {
			Error apiError `json:"error"`
		} `json:"response"`

		Event string   `json:"event"`
		Data  apiError `json:"data"`
	}
	if json.Unmarshal(data, &evt) != nil {
		return nil
	}
	switch {
	case evt.Type == "response.failed":
		return responseError(s.model, evt.Response.Error.Code, evt.Response.Error.Message)
	case evt.Event == "error":
		return responseError(s.model, evt.Data.Code, evt.Data.Message)
	}
	return nil
}

func (s *responsesStream) Close() error {
	return s.stream.Close()
}

// responseError wraps an error that OpenAI reports in the body of a response,
// after its status was 200.
func responseError(model, code, message string) error {
	err := fmt.Errorf("response failed: %s: %s", code, message)
	if code == string(responses.ResponseErrorCodeRateLimitExceeded) {
		return &providers.RateLimitError{Provider: "openai", Model: model, Err: err}
	}
	return &providers.ProviderError{Provider: "openai", Model: model, Err: err}
}
