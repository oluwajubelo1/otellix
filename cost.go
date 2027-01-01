package otellix

import (
	"context"
	"fmt"
	"sync"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"go.opentelemetry.io/otel/trace"

	"github.com/oluwajubelo1/otellix/internal/semconv"
	"github.com/oluwajubelo1/otellix/providers"
)

// PricingEntry holds the per-million-token pricing for a specific model.
type PricingEntry struct {
	InputPricePerMToken      float64 // USD per 1 million input tokens
	OutputPricePerMToken     float64 // USD per 1 million output tokens
	CacheReadPricePerMToken  float64 // USD per 1 million cached tokens read (hits)
	CacheWritePricePerMToken float64 // USD per 1 million cached tokens written (creation)

	// LongPrompt holds the prices for calls whose prompt is longer than
	// LongPrompt.AbovePromptTokens, for a model that charges more for long
	// prompts. Claude Haiku 5.5 does above 100,000 tokens, and OpenAI's newer
	// models above 272,000. Leave it unset for a model whose prices don't
	// depend on prompt length.
	LongPrompt LongPromptPricing
}

// LongPromptPricing is what a model charges per million tokens for a call
// whose prompt is longer than AbovePromptTokens. The prompt's length counts
// its input, cache read and cache write tokens together. Every token of such
// a call, output included, is charged at these prices.
type LongPromptPricing struct {
	AbovePromptTokens        int64 // 0 means the model has no long-prompt prices
	InputPricePerMToken      float64
	OutputPricePerMToken     float64
	CacheReadPricePerMToken  float64
	CacheWritePricePerMToken float64
}

// openAILongPrompt returns an OpenAI model's prices for requests with more
// than 272,000 prompt tokens, cached input included, which OpenAI charges
// at long-context rates, every token of the request.
func openAILongPrompt(input, output, cacheRead, cacheWrite float64) LongPromptPricing {
	return LongPromptPricing{
		AbovePromptTokens:        272_000,
		InputPricePerMToken:      input,
		OutputPricePerMToken:     output,
		CacheReadPricePerMToken:  cacheRead,
		CacheWritePricePerMToken: cacheWrite,
	}
}

// pricingTable holds the default pricing keyed by "provider/model".
// Protected by pricingMu for concurrent RegisterModel calls.
// Prices are USD per 1 million tokens, at each provider's standard rates.
// Anthropic's and OpenAI's were checked against their pricing pages in
// December 2026, the others in July–August 2026. OpenAI's older models that
// its page no longer lists keep their earlier prices.
// CacheWritePricePerMToken is the price of a 5-minute cache write. OpenAI
// lists cache writes for some models only, at 30 minutes or 12 hours, so
// those models have the 30-minute price, and the others their input price.
var (
	pricingMu    sync.RWMutex
	pricingTable = map[string]PricingEntry{
		// --- Anthropic ---
		"anthropic/claude-opus-4-5":            {InputPricePerMToken: 5.0, OutputPricePerMToken: 25.0, CacheReadPricePerMToken: 0.50, CacheWritePricePerMToken: 6.25},
		"anthropic/claude-opus-4-6":            {InputPricePerMToken: 5.0, OutputPricePerMToken: 25.0, CacheReadPricePerMToken: 0.50, CacheWritePricePerMToken: 6.25},
		"anthropic/claude-opus-4-7":            {InputPricePerMToken: 5.0, OutputPricePerMToken: 25.0, CacheReadPricePerMToken: 0.50, CacheWritePricePerMToken: 6.25},
		"anthropic/claude-opus-4-8":            {InputPricePerMToken: 5.0, OutputPricePerMToken: 25.0, CacheReadPricePerMToken: 0.50, CacheWritePricePerMToken: 6.25},
		"anthropic/claude-opus-5":              {InputPricePerMToken: 5.0, OutputPricePerMToken: 25.0, CacheReadPricePerMToken: 0.50, CacheWritePricePerMToken: 6.25},
		"anthropic/claude-opus-5-5":            {InputPricePerMToken: 4.0, OutputPricePerMToken: 20.0, CacheReadPricePerMToken: 0.20, CacheWritePricePerMToken: 5.00},
		"anthropic/claude-opus-4-1":            {InputPricePerMToken: 15.0, OutputPricePerMToken: 75.0, CacheReadPricePerMToken: 1.50, CacheWritePricePerMToken: 18.75},
		"anthropic/claude-opus-4":              {InputPricePerMToken: 15.0, OutputPricePerMToken: 75.0, CacheReadPricePerMToken: 1.50, CacheWritePricePerMToken: 18.75},
		"anthropic/claude-3-opus":              {InputPricePerMToken: 15.0, OutputPricePerMToken: 75.0, CacheReadPricePerMToken: 1.50, CacheWritePricePerMToken: 18.75},
		"anthropic/claude-3-opus-20240229":     {InputPricePerMToken: 15.0, OutputPricePerMToken: 75.0, CacheReadPricePerMToken: 1.50, CacheWritePricePerMToken: 18.75},
		"anthropic/claude-sonnet-4-5":          {InputPricePerMToken: 3.0, OutputPricePerMToken: 15.0, CacheReadPricePerMToken: 0.30, CacheWritePricePerMToken: 3.75},
		"anthropic/claude-sonnet-4-6":          {InputPricePerMToken: 3.0, OutputPricePerMToken: 15.0, CacheReadPricePerMToken: 0.30, CacheWritePricePerMToken: 3.75},
		"anthropic/claude-sonnet-5":            {InputPricePerMToken: 2.0, OutputPricePerMToken: 10.0, CacheReadPricePerMToken: 0.20, CacheWritePricePerMToken: 2.50},
		"anthropic/claude-sonnet-5-5":          {InputPricePerMToken: 2.0, OutputPricePerMToken: 10.0, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 2.50},
		"anthropic/claude-3-5-sonnet":          {InputPricePerMToken: 3.0, OutputPricePerMToken: 15.0, CacheReadPricePerMToken: 0.30, CacheWritePricePerMToken: 3.75},
		"anthropic/claude-3-5-sonnet-20240620": {InputPricePerMToken: 3.0, OutputPricePerMToken: 15.0, CacheReadPricePerMToken: 0.30, CacheWritePricePerMToken: 3.75},
		"anthropic/claude-3-7-sonnet":          {InputPricePerMToken: 3.0, OutputPricePerMToken: 15.0, CacheReadPricePerMToken: 0.30, CacheWritePricePerMToken: 3.75},
		"anthropic/claude-sonnet-4":            {InputPricePerMToken: 3.0, OutputPricePerMToken: 15.0, CacheReadPricePerMToken: 0.30, CacheWritePricePerMToken: 3.75},
		"anthropic/claude-haiku-4-5":           {InputPricePerMToken: 1.0, OutputPricePerMToken: 5.0, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 1.25},
		"anthropic/claude-haiku-3-5":           {InputPricePerMToken: 0.80, OutputPricePerMToken: 4.0, CacheReadPricePerMToken: 0.08, CacheWritePricePerMToken: 1.00},
		"anthropic/claude-3-5-haiku":           {InputPricePerMToken: 0.80, OutputPricePerMToken: 4.0, CacheReadPricePerMToken: 0.08, CacheWritePricePerMToken: 1.00},
		"anthropic/claude-haiku-3":             {InputPricePerMToken: 0.25, OutputPricePerMToken: 1.25, CacheReadPricePerMToken: 0.025, CacheWritePricePerMToken: 0.3125},
		"anthropic/claude-3-haiku":             {InputPricePerMToken: 0.25, OutputPricePerMToken: 1.25, CacheReadPricePerMToken: 0.025, CacheWritePricePerMToken: 0.3125},
		"anthropic/claude-fable-5":             {InputPricePerMToken: 10.0, OutputPricePerMToken: 50.0, CacheReadPricePerMToken: 1.00, CacheWritePricePerMToken: 12.50},
		"anthropic/claude-mythos-5":            {InputPricePerMToken: 10.0, OutputPricePerMToken: 50.0, CacheReadPricePerMToken: 1.00, CacheWritePricePerMToken: 12.50},
		"anthropic/claude-fable-5-1":           {InputPricePerMToken: 10.0, OutputPricePerMToken: 50.0, CacheReadPricePerMToken: 0.25, CacheWritePricePerMToken: 12.50},
		"anthropic/claude-mythos-5-1":          {InputPricePerMToken: 10.0, OutputPricePerMToken: 50.0, CacheReadPricePerMToken: 0.25, CacheWritePricePerMToken: 12.50},
		"anthropic/claude-fable-5-2":           {InputPricePerMToken: 8.0, OutputPricePerMToken: 40.0, CacheReadPricePerMToken: 0.20, CacheWritePricePerMToken: 10.00},
		"anthropic/claude-mythos-5-2":          {InputPricePerMToken: 8.0, OutputPricePerMToken: 40.0, CacheReadPricePerMToken: 0.20, CacheWritePricePerMToken: 10.00},

		// Claude Haiku 5.5 charges more for prompts over 100,000 tokens.
		"anthropic/claude-haiku-5-5": {
			InputPricePerMToken: 0.10, OutputPricePerMToken: 0.50, CacheReadPricePerMToken: 0.01, CacheWritePricePerMToken: 0.125,
			LongPrompt: LongPromptPricing{AbovePromptTokens: 100_000, InputPricePerMToken: 0.50, OutputPricePerMToken: 2.50, CacheReadPricePerMToken: 0.05, CacheWritePricePerMToken: 0.625},
		},

		// --- OpenAI ---
		// Above 272,000 prompt tokens, cached input included, OpenAI charges every
		// token of a request to the models with LongPrompt at their long rates.
		"openai/gpt-6.3-astra":            {InputPricePerMToken: 8.0, OutputPricePerMToken: 40.0, CacheReadPricePerMToken: 0.40, CacheWritePricePerMToken: 10.0, LongPrompt: openAILongPrompt(16.0, 60.0, 0.80, 20.0)},
		"openai/gpt-6.3-astra-healthcare": {InputPricePerMToken: 8.0, OutputPricePerMToken: 40.0, CacheReadPricePerMToken: 0.40, CacheWritePricePerMToken: 10.0, LongPrompt: openAILongPrompt(16.0, 60.0, 0.80, 20.0)},
		"openai/gpt-6.2-astra":            {InputPricePerMToken: 8.0, OutputPricePerMToken: 40.0, CacheReadPricePerMToken: 0.40, CacheWritePricePerMToken: 10.0, LongPrompt: openAILongPrompt(16.0, 60.0, 0.80, 20.0)},
		"openai/gpt-6.2-astra-healthcare": {InputPricePerMToken: 8.0, OutputPricePerMToken: 40.0, CacheReadPricePerMToken: 0.40, CacheWritePricePerMToken: 10.0, LongPrompt: openAILongPrompt(16.0, 60.0, 0.80, 20.0)},
		"openai/gpt-6.2-sol":              {InputPricePerMToken: 2.0, OutputPricePerMToken: 10.0, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 2.50, LongPrompt: openAILongPrompt(4.0, 15.0, 0.20, 5.0)},
		"openai/gpt-6.2-sol-healthcare":   {InputPricePerMToken: 2.0, OutputPricePerMToken: 10.0, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 2.50, LongPrompt: openAILongPrompt(4.0, 15.0, 0.20, 5.0)},
		"openai/gpt-6.1-sol":              {InputPricePerMToken: 2.0, OutputPricePerMToken: 10.0, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 2.50, LongPrompt: openAILongPrompt(4.0, 15.0, 0.20, 5.0)},
		"openai/gpt-6.1-sol-healthcare":   {InputPricePerMToken: 2.0, OutputPricePerMToken: 10.0, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 2.0, LongPrompt: openAILongPrompt(4.0, 15.0, 0.20, 4.0)},
		"openai/gpt-6.1-terra":            {InputPricePerMToken: 1.0, OutputPricePerMToken: 5.0, CacheReadPricePerMToken: 0.05, CacheWritePricePerMToken: 1.25, LongPrompt: openAILongPrompt(2.0, 7.50, 0.10, 2.50)},
		"openai/gpt-6.1-terra-healthcare": {InputPricePerMToken: 1.0, OutputPricePerMToken: 5.0, CacheReadPricePerMToken: 0.05, CacheWritePricePerMToken: 1.25, LongPrompt: openAILongPrompt(2.0, 7.50, 0.10, 2.50)},
		"openai/gpt-6-astra":              {InputPricePerMToken: 10.0, OutputPricePerMToken: 50.0, CacheReadPricePerMToken: 1.0, CacheWritePricePerMToken: 12.50, LongPrompt: openAILongPrompt(20.0, 75.0, 2.0, 25.0)},
		"openai/gpt-6-astra-healthcare":   {InputPricePerMToken: 10.0, OutputPricePerMToken: 50.0, CacheReadPricePerMToken: 1.0, CacheWritePricePerMToken: 10.0, LongPrompt: openAILongPrompt(20.0, 75.0, 2.0, 20.0)},
		"openai/gpt-6-sol":                {InputPricePerMToken: 2.0, OutputPricePerMToken: 10.0, CacheReadPricePerMToken: 0.20, CacheWritePricePerMToken: 2.50, LongPrompt: openAILongPrompt(4.0, 15.0, 0.40, 5.0)},
		"openai/gpt-6-luna":               {InputPricePerMToken: 0.10, OutputPricePerMToken: 0.50, CacheReadPricePerMToken: 0.01, CacheWritePricePerMToken: 0.125, LongPrompt: openAILongPrompt(0.20, 0.75, 0.02, 0.25)},
		"openai/gpt-6-luna-healthcare":    {InputPricePerMToken: 0.10, OutputPricePerMToken: 0.50, CacheReadPricePerMToken: 0.01, CacheWritePricePerMToken: 0.125, LongPrompt: openAILongPrompt(0.20, 0.75, 0.02, 0.25)},
		"openai/gpt-5.6-sol":              {InputPricePerMToken: 5.0, OutputPricePerMToken: 30.0, CacheReadPricePerMToken: 0.50, CacheWritePricePerMToken: 6.25, LongPrompt: openAILongPrompt(10.0, 45.0, 1.0, 12.50)},
		"openai/gpt-5.6-terra":            {InputPricePerMToken: 2.0, OutputPricePerMToken: 12.0, CacheReadPricePerMToken: 0.20, CacheWritePricePerMToken: 2.50, LongPrompt: openAILongPrompt(4.0, 18.0, 0.40, 5.0)},
		"openai/gpt-5.6-luna":             {InputPricePerMToken: 0.20, OutputPricePerMToken: 1.20, CacheReadPricePerMToken: 0.02, CacheWritePricePerMToken: 0.25, LongPrompt: openAILongPrompt(0.40, 1.80, 0.04, 0.50)},
		// OpenAI lists no cached-input price for its pro models (gpt-5.5-pro,
		// gpt-5.4-pro and gpt-5.2-pro), so their cached tokens are charged as input.
		"openai/gpt-5.5":       {InputPricePerMToken: 5.0, OutputPricePerMToken: 30.0, CacheReadPricePerMToken: 0.50, CacheWritePricePerMToken: 5.0, LongPrompt: openAILongPrompt(10.0, 45.0, 1.0, 10.0)},
		"openai/gpt-5.5-pro":   {InputPricePerMToken: 30.0, OutputPricePerMToken: 180.0, CacheReadPricePerMToken: 30.0, CacheWritePricePerMToken: 30.0, LongPrompt: openAILongPrompt(60.0, 270.0, 60.0, 60.0)},
		"openai/gpt-5.4":       {InputPricePerMToken: 2.50, OutputPricePerMToken: 15.0, CacheReadPricePerMToken: 0.25, CacheWritePricePerMToken: 2.50, LongPrompt: openAILongPrompt(5.0, 22.50, 0.50, 5.0)},
		"openai/gpt-5.4-pro":   {InputPricePerMToken: 30.0, OutputPricePerMToken: 180.0, CacheReadPricePerMToken: 30.0, CacheWritePricePerMToken: 30.0, LongPrompt: openAILongPrompt(60.0, 270.0, 60.0, 60.0)},
		"openai/gpt-5.4-mini":  {InputPricePerMToken: 0.75, OutputPricePerMToken: 4.50, CacheReadPricePerMToken: 0.075, CacheWritePricePerMToken: 0.75},
		"openai/gpt-5.4-nano":  {InputPricePerMToken: 0.20, OutputPricePerMToken: 1.25, CacheReadPricePerMToken: 0.02, CacheWritePricePerMToken: 0.20},
		"openai/gpt-5.3-codex": {InputPricePerMToken: 1.75, OutputPricePerMToken: 14.0, CacheReadPricePerMToken: 0.175, CacheWritePricePerMToken: 1.75},
		"openai/gpt-5.2":       {InputPricePerMToken: 1.75, OutputPricePerMToken: 14.0, CacheReadPricePerMToken: 0.175, CacheWritePricePerMToken: 1.75},
		"openai/gpt-5.2-pro":   {InputPricePerMToken: 21.0, OutputPricePerMToken: 168.0, CacheReadPricePerMToken: 21.0, CacheWritePricePerMToken: 21.0},
		"openai/gpt-5.1":       {InputPricePerMToken: 1.25, OutputPricePerMToken: 10.0, CacheReadPricePerMToken: 0.125, CacheWritePricePerMToken: 1.25},
		"openai/gpt-4.1":       {InputPricePerMToken: 2.0, OutputPricePerMToken: 8.0, CacheReadPricePerMToken: 0.50, CacheWritePricePerMToken: 2.0},
		"openai/gpt-4.1-mini":  {InputPricePerMToken: 0.40, OutputPricePerMToken: 1.60, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 0.40},
		"openai/gpt-4o":        {InputPricePerMToken: 2.50, OutputPricePerMToken: 10.0, CacheReadPricePerMToken: 1.25, CacheWritePricePerMToken: 2.50},
		"openai/gpt-4o-mini":   {InputPricePerMToken: 0.15, OutputPricePerMToken: 0.60, CacheReadPricePerMToken: 0.075, CacheWritePricePerMToken: 0.15},
		// Older models that OpenAI's pricing page no longer lists.
		"openai/gpt-5":         {InputPricePerMToken: 1.25, OutputPricePerMToken: 10.0, CacheReadPricePerMToken: 0.125, CacheWritePricePerMToken: 1.25},
		"openai/gpt-5-mini":    {InputPricePerMToken: 0.25, OutputPricePerMToken: 2.0, CacheReadPricePerMToken: 0.025, CacheWritePricePerMToken: 0.25},
		"openai/gpt-5-nano":    {InputPricePerMToken: 0.05, OutputPricePerMToken: 0.40, CacheReadPricePerMToken: 0.005, CacheWritePricePerMToken: 0.05},
		"openai/gpt-4.1-nano":  {InputPricePerMToken: 0.10, OutputPricePerMToken: 0.40, CacheReadPricePerMToken: 0.01, CacheWritePricePerMToken: 0.10},
		"openai/gpt-4-turbo":   {InputPricePerMToken: 10.0, OutputPricePerMToken: 30.0, CacheReadPricePerMToken: 1.0, CacheWritePricePerMToken: 10.0},
		"openai/gpt-4":         {InputPricePerMToken: 30.0, OutputPricePerMToken: 60.0, CacheReadPricePerMToken: 3.0, CacheWritePricePerMToken: 30.0},
		"openai/gpt-3.5-turbo": {InputPricePerMToken: 0.50, OutputPricePerMToken: 1.50, CacheReadPricePerMToken: 0.05, CacheWritePricePerMToken: 0.50},
		"openai/o3":            {InputPricePerMToken: 2.0, OutputPricePerMToken: 8.0, CacheReadPricePerMToken: 0.20, CacheWritePricePerMToken: 2.0},
		"openai/o3-mini":       {InputPricePerMToken: 1.10, OutputPricePerMToken: 4.40, CacheReadPricePerMToken: 0.11, CacheWritePricePerMToken: 1.10},
		"openai/o3-pro":        {InputPricePerMToken: 20.0, OutputPricePerMToken: 80.0, CacheReadPricePerMToken: 2.0, CacheWritePricePerMToken: 20.0},
		"openai/o4-mini":       {InputPricePerMToken: 1.10, OutputPricePerMToken: 4.40, CacheReadPricePerMToken: 0.11, CacheWritePricePerMToken: 1.10},
		"openai/o1":            {InputPricePerMToken: 15.0, OutputPricePerMToken: 60.0, CacheReadPricePerMToken: 1.5, CacheWritePricePerMToken: 15.0},
		"openai/o1-mini":       {InputPricePerMToken: 3.0, OutputPricePerMToken: 12.0, CacheReadPricePerMToken: 0.3, CacheWritePricePerMToken: 3.0},
		"openai/o1-pro":        {InputPricePerMToken: 150.0, OutputPricePerMToken: 600.0, CacheReadPricePerMToken: 15.0, CacheWritePricePerMToken: 150.0},
		"openai/o1-preview":    {InputPricePerMToken: 15.0, OutputPricePerMToken: 60.0, CacheReadPricePerMToken: 1.5, CacheWritePricePerMToken: 15.0},
		"openai/gpt-oss-120b":  {InputPricePerMToken: 0.30, OutputPricePerMToken: 1.20, CacheReadPricePerMToken: 0.03, CacheWritePricePerMToken: 0.30},
		"openai/gpt-oss-20b":   {InputPricePerMToken: 0.03, OutputPricePerMToken: 0.15, CacheReadPricePerMToken: 0.003, CacheWritePricePerMToken: 0.03},

		// --- Google Gemini ---
		"gemini/gemini-3.6-flash":      {InputPricePerMToken: 1.50, OutputPricePerMToken: 7.50, CacheReadPricePerMToken: 0.375, CacheWritePricePerMToken: 1.50},
		"gemini/gemini-3.5-flash":      {InputPricePerMToken: 1.50, OutputPricePerMToken: 9.0, CacheReadPricePerMToken: 0.375, CacheWritePricePerMToken: 1.50},
		"gemini/gemini-3.5-flash-lite": {InputPricePerMToken: 0.30, OutputPricePerMToken: 2.50, CacheReadPricePerMToken: 0.075, CacheWritePricePerMToken: 0.30},
		"gemini/gemini-3.1-pro":        {InputPricePerMToken: 2.0, OutputPricePerMToken: 12.0, CacheReadPricePerMToken: 0.50, CacheWritePricePerMToken: 2.0},
		"gemini/gemini-3-pro":          {InputPricePerMToken: 2.0, OutputPricePerMToken: 12.0, CacheReadPricePerMToken: 0.50, CacheWritePricePerMToken: 2.0},
		"gemini/gemini-3-flash":        {InputPricePerMToken: 0.50, OutputPricePerMToken: 3.0, CacheReadPricePerMToken: 0.125, CacheWritePricePerMToken: 0.50},
		"gemini/gemini-2.5-pro":        {InputPricePerMToken: 1.25, OutputPricePerMToken: 10.0, CacheReadPricePerMToken: 0.31, CacheWritePricePerMToken: 1.25},
		"gemini/gemini-2.5-flash":      {InputPricePerMToken: 0.30, OutputPricePerMToken: 2.50, CacheReadPricePerMToken: 0.075, CacheWritePricePerMToken: 0.30},
		"gemini/gemini-2.5-flash-lite": {InputPricePerMToken: 0.10, OutputPricePerMToken: 0.40, CacheReadPricePerMToken: 0.025, CacheWritePricePerMToken: 0.10},
		"gemini/gemini-2.0-flash":      {InputPricePerMToken: 0.10, OutputPricePerMToken: 0.40, CacheReadPricePerMToken: 0.025, CacheWritePricePerMToken: 0.10},
		"gemini/gemini-2.0-flash-lite": {InputPricePerMToken: 0.075, OutputPricePerMToken: 0.30, CacheReadPricePerMToken: 0.018, CacheWritePricePerMToken: 0.075},
		"gemini/gemini-1.5-pro":        {InputPricePerMToken: 1.25, OutputPricePerMToken: 5.0, CacheReadPricePerMToken: 0.31, CacheWritePricePerMToken: 1.25},
		"gemini/gemini-1.5-flash":      {InputPricePerMToken: 0.075, OutputPricePerMToken: 0.30, CacheReadPricePerMToken: 0.018, CacheWritePricePerMToken: 0.075},

		// --- Moonshot AI (Kimi) ---
		"kimi/kimi-k3":                {InputPricePerMToken: 3.0, OutputPricePerMToken: 15.0, CacheReadPricePerMToken: 0.30, CacheWritePricePerMToken: 3.0},
		"kimi/kimi-k2.7-code":         {InputPricePerMToken: 0.95, OutputPricePerMToken: 4.0, CacheReadPricePerMToken: 0.19, CacheWritePricePerMToken: 0.95},
		"kimi/kimi-k2.6":              {InputPricePerMToken: 0.95, OutputPricePerMToken: 4.0, CacheReadPricePerMToken: 0.16, CacheWritePricePerMToken: 0.95},
		"kimi/kimi-k2.5":              {InputPricePerMToken: 0.60, OutputPricePerMToken: 3.0, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 0.60},
		"kimi/kimi-k2":                {InputPricePerMToken: 0.60, OutputPricePerMToken: 2.50, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 0.60},
		"kimi/kimi-k2-0905-preview":   {InputPricePerMToken: 0.60, OutputPricePerMToken: 2.50, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 0.60},
		"kimi/kimi-k2-0711-preview":   {InputPricePerMToken: 0.60, OutputPricePerMToken: 2.50, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 0.60},
		"kimi/kimi-k2-thinking":       {InputPricePerMToken: 0.60, OutputPricePerMToken: 2.50, CacheReadPricePerMToken: 0.10, CacheWritePricePerMToken: 0.60},
		"kimi/kimi-k2-turbo-preview":  {InputPricePerMToken: 1.15, OutputPricePerMToken: 8.0, CacheReadPricePerMToken: 0.15, CacheWritePricePerMToken: 1.15},
		"kimi/kimi-k2-thinking-turbo": {InputPricePerMToken: 1.15, OutputPricePerMToken: 8.0, CacheReadPricePerMToken: 0.15, CacheWritePricePerMToken: 1.15},
		"kimi/moonshot-v1-8k":         {InputPricePerMToken: 0.20, OutputPricePerMToken: 2.0, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"kimi/moonshot-v1-32k":        {InputPricePerMToken: 1.0, OutputPricePerMToken: 3.0, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"kimi/moonshot-v1-128k":       {InputPricePerMToken: 2.0, OutputPricePerMToken: 5.0, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},

		// --- DeepSeek ---
		"deepseek/deepseek-v4":       {InputPricePerMToken: 0.30, OutputPricePerMToken: 0.50, CacheReadPricePerMToken: 0.03, CacheWritePricePerMToken: 0.30},
		"deepseek/deepseek-v4-flash": {InputPricePerMToken: 0.14, OutputPricePerMToken: 0.28, CacheReadPricePerMToken: 0.014, CacheWritePricePerMToken: 0.14},
		"deepseek/deepseek-v4-pro":   {InputPricePerMToken: 0.435, OutputPricePerMToken: 0.87, CacheReadPricePerMToken: 0.0435, CacheWritePricePerMToken: 0.435},
		"deepseek/deepseek-r1":       {InputPricePerMToken: 0.55, OutputPricePerMToken: 2.19, CacheReadPricePerMToken: 0.14, CacheWritePricePerMToken: 0.55},
		"deepseek/deepseek-reasoner": {InputPricePerMToken: 0.55, OutputPricePerMToken: 2.19, CacheReadPricePerMToken: 0.14, CacheWritePricePerMToken: 0.55},
		"deepseek/deepseek-chat":     {InputPricePerMToken: 0.28, OutputPricePerMToken: 0.42, CacheReadPricePerMToken: 0.028, CacheWritePricePerMToken: 0.28},
		"deepseek/deepseek-v3":       {InputPricePerMToken: 0.27, OutputPricePerMToken: 1.10, CacheReadPricePerMToken: 0.027, CacheWritePricePerMToken: 0.27},
		"deepseek/deepseek-v3.1":     {InputPricePerMToken: 0.27, OutputPricePerMToken: 0.95, CacheReadPricePerMToken: 0.027, CacheWritePricePerMToken: 0.27},
		"deepseek/deepseek-v3.2":     {InputPricePerMToken: 0.28, OutputPricePerMToken: 0.42, CacheReadPricePerMToken: 0.028, CacheWritePricePerMToken: 0.28},

		// --- Alibaba Qwen ---
		"qwen/qwen3.5-397b":  {InputPricePerMToken: 0.60, OutputPricePerMToken: 3.60, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"qwen/qwen3.5-plus":  {InputPricePerMToken: 0.40, OutputPricePerMToken: 2.40, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"qwen/qwen3.5-flash": {InputPricePerMToken: 0.10, OutputPricePerMToken: 0.40, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"qwen/qwen3.7-flash": {InputPricePerMToken: 0.03, OutputPricePerMToken: 0.13, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"qwen/qwen-max":      {InputPricePerMToken: 1.20, OutputPricePerMToken: 3.60, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"qwen/qwen-plus":     {InputPricePerMToken: 0.40, OutputPricePerMToken: 1.20, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"qwen/qwen-turbo":    {InputPricePerMToken: 0.20, OutputPricePerMToken: 0.60, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},

		// --- Zhipu GLM ---
		"glm/glm-5.2":       {InputPricePerMToken: 1.40, OutputPricePerMToken: 4.40, CacheReadPricePerMToken: 0.28, CacheWritePricePerMToken: 1.40},
		"glm/glm-5.1":       {InputPricePerMToken: 1.40, OutputPricePerMToken: 4.40, CacheReadPricePerMToken: 0.28, CacheWritePricePerMToken: 1.40},
		"glm/glm-5":         {InputPricePerMToken: 1.0, OutputPricePerMToken: 3.20, CacheReadPricePerMToken: 0.20, CacheWritePricePerMToken: 1.0},
		"glm/glm-4.7":       {InputPricePerMToken: 0.60, OutputPricePerMToken: 2.20, CacheReadPricePerMToken: 0.11, CacheWritePricePerMToken: 0.60},
		"glm/glm-4.6":       {InputPricePerMToken: 0.60, OutputPricePerMToken: 2.20, CacheReadPricePerMToken: 0.11, CacheWritePricePerMToken: 0.60},
		"glm/glm-4.5":       {InputPricePerMToken: 0.60, OutputPricePerMToken: 2.20, CacheReadPricePerMToken: 0.11, CacheWritePricePerMToken: 0.60},
		"glm/glm-4.5-air":   {InputPricePerMToken: 0.20, OutputPricePerMToken: 1.10, CacheReadPricePerMToken: 0.03, CacheWritePricePerMToken: 0.20},
		"glm/glm-4.5-flash": {InputPricePerMToken: 0.0, OutputPricePerMToken: 0.0, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"glm/glm-4.7-flash": {InputPricePerMToken: 0.0, OutputPricePerMToken: 0.0, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},

		// --- Baidu ERNIE ---
		"ernie/ernie-4.5":       {InputPricePerMToken: 0.55, OutputPricePerMToken: 2.20, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"ernie/ernie-x1":        {InputPricePerMToken: 0.28, OutputPricePerMToken: 1.10, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"ernie/ernie-4.5-turbo": {InputPricePerMToken: 0.07, OutputPricePerMToken: 0.28, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"ernie/ernie-speed":     {InputPricePerMToken: 0.017, OutputPricePerMToken: 0.017, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},

		// --- Tencent Hunyuan ---
		"hunyuan/hunyuan-hy3":      {InputPricePerMToken: 0.063, OutputPricePerMToken: 0.21, CacheReadPricePerMToken: 0.021, CacheWritePricePerMToken: 0.063},
		"hunyuan/hunyuan-large":    {InputPricePerMToken: 0.56, OutputPricePerMToken: 1.68, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"hunyuan/hunyuan-standard": {InputPricePerMToken: 0.07, OutputPricePerMToken: 0.14, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},

		// --- Mistral ---
		"mistral/mistral-medium-3.5": {InputPricePerMToken: 1.50, OutputPricePerMToken: 7.50, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"mistral/mistral-large":      {InputPricePerMToken: 2.0, OutputPricePerMToken: 6.0, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"mistral/mistral-large-3":    {InputPricePerMToken: 0.50, OutputPricePerMToken: 1.50, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"mistral/mistral-small":      {InputPricePerMToken: 0.20, OutputPricePerMToken: 0.60, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"mistral/mistral-small-4":    {InputPricePerMToken: 0.10, OutputPricePerMToken: 0.30, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"mistral/codestral":          {InputPricePerMToken: 0.30, OutputPricePerMToken: 0.90, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"mistral/mistral-nemo":       {InputPricePerMToken: 0.15, OutputPricePerMToken: 0.15, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"mistral/ministral-3b":       {InputPricePerMToken: 0.04, OutputPricePerMToken: 0.04, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"mistral/ministral-8b":       {InputPricePerMToken: 0.10, OutputPricePerMToken: 0.10, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"mistral/magistral-medium":   {InputPricePerMToken: 2.0, OutputPricePerMToken: 5.0, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"mistral/magistral-small":    {InputPricePerMToken: 0.50, OutputPricePerMToken: 1.50, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},

		// --- xAI Grok ---
		"grok/grok-4":      {InputPricePerMToken: 3.0, OutputPricePerMToken: 15.0, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"grok/grok-4.3":    {InputPricePerMToken: 1.25, OutputPricePerMToken: 2.50, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"grok/grok-4.20":   {InputPricePerMToken: 2.0, OutputPricePerMToken: 6.0, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"grok/grok-3":      {InputPricePerMToken: 3.0, OutputPricePerMToken: 15.0, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},
		"grok/grok-4-fast": {InputPricePerMToken: 0.20, OutputPricePerMToken: 0.50, CacheReadPricePerMToken: 0.0, CacheWritePricePerMToken: 0.0},

		// --- Ollama (local, free) ---
		"ollama/any": {InputPricePerMToken: 0, OutputPricePerMToken: 0, CacheReadPricePerMToken: 0, CacheWritePricePerMToken: 0},
	}
)

// CalculateCost computes the USD cost for an LLM call based on the provider,
// model, and token counts in the result.
//
// Returns 0 for unknown provider/model combinations (does not panic).
func CalculateCost(provider, model string, result providers.CallResult) float64 {
	entry, _ := GetPricing(provider, model)
	return entry.cost(result)
}

// cost returns the USD cost of the tokens in result at this pricing.
func (e PricingEntry) cost(result providers.CallResult) float64 {
	in, out, read, write := e.InputPricePerMToken, e.OutputPricePerMToken, e.CacheReadPricePerMToken, e.CacheWritePricePerMToken
	if l := e.LongPrompt; l.AbovePromptTokens > 0 &&
		result.InputTokens+result.CacheReadTokens+result.CacheWriteTokens > l.AbovePromptTokens {
		in, out, read, write = l.InputPricePerMToken, l.OutputPricePerMToken, l.CacheReadPricePerMToken, l.CacheWritePricePerMToken
	}

	inputCost := float64(result.InputTokens) * in / 1_000_000
	outputCost := float64(result.OutputTokens) * out / 1_000_000
	readCacheCost := float64(result.CacheReadTokens) * read / 1_000_000
	writeCacheCost := float64(result.CacheWriteTokens) * write / 1_000_000

	return inputCost + outputCost + readCacheCost + writeCacheCost
}

// EstimateCallCost estimates what a call will cost before it is made: input
// tokens are estimated from the system prompt and messages, and outputTokens
// of output are assumed. Returns 0 for unknown provider/model combinations.
func EstimateCallCost(provider, model string, params providers.CallParams, outputTokens int64) float64 {
	entry, _ := GetPricing(provider, model)
	return entry.cost(estimateTokens(params, outputTokens))
}

// estimateTokens estimates the token counts of a call from its prompt.
func estimateTokens(params providers.CallParams, outputTokens int64) providers.CallResult {
	return providers.CallResult{
		InputTokens:  estimateInputTokens(params),
		OutputTokens: outputTokens,
	}
}

// estimateInputTokens estimates the input tokens of a call from its prompt.
func estimateInputTokens(params providers.CallParams) int64 {
	contents := make([]string, len(params.Messages))
	for i, m := range params.Messages {
		contents[i] = m.Content
	}
	return EstimateTokens(params.SystemPrompt) + EstimateTokensFromMessages(contents)
}

// pricing returns the pricing for the call's model. A model with no pricing
// of its own uses the budget's UnpricedModelPrice, if set; missing reports
// that the model isn't in the pricing table either way.
func (c *Config) pricing() (entry PricingEntry, missing bool) {
	if entry, ok := GetPricing(c.Provider, c.Model); ok {
		return entry, false
	}
	if c.BudgetConfig != nil && c.BudgetConfig.UnpricedModelPrice != nil {
		return *c.BudgetConfig.UnpricedModelPrice, true
	}
	return PricingEntry{}, true
}

// unpricedError returns an UnpricedModelError if the call's model has no
// pricing and the budget blocks such calls.
func (c *Config) unpricedError() error {
	bc := c.BudgetConfig
	if bc == nil || bc.UnpricedModel != UnpricedBlock || bc.UnpricedModelPrice != nil {
		return nil
	}
	if _, missing := c.pricing(); missing {
		return &UnpricedModelError{Provider: c.Provider, Model: c.Model}
	}
	return nil
}

// estimateCost estimates what a call will cost before it is made, for the
// checks of its budgets and of its run.
func (c *Config) estimateCost(params providers.CallParams) float64 {
	entry, _ := c.pricing()
	return entry.cost(estimateTokens(params, c.BudgetConfig.estimatedOutputTokens(params)))
}

// unpricedWarned holds the "provider/model" keys already warned about, so
// each unpriced model is reported once rather than on every call.
var unpricedWarned sync.Map

// flagUnpriced marks a call to a model with no pricing on its span and in
// the otellix.llm.calls.unpriced metric, and warns once per model through
// the OTel error handler.
func (c *Config) flagUnpriced(ctx context.Context, span trace.Span) {
	if _, missing := c.pricing(); !missing {
		return
	}
	span.SetAttributes(semconv.Bool("llm.pricing_missing", semconv.PricingMissing, true)...)
	mode := semconv.Current()
	if mode.EmitsLegacy() {
		unpricedCount.Add(ctx, 1, metric.WithAttributes(
			attribute.String("provider", c.Provider),
			attribute.String("model", c.Model),
		))
	}
	if mode.EmitsGenAI() {
		attrs := []attribute.KeyValue{
			attribute.String(semconv.OperationName, semconv.OperationFor(c.Provider)),
			attribute.String(semconv.ProviderName, semconv.ProviderNameFor(c.Provider)),
		}
		if c.Model != "" {
			attrs = append(attrs, attribute.String(semconv.RequestModel, c.Model))
		}
		genaiUnpriced.Add(ctx, 1, metric.WithAttributes(attrs...))
	}
	if _, warned := unpricedWarned.LoadOrStore(c.Provider+"/"+c.Model, true); !warned {
		otel.Handle(fmt.Errorf("otellix: no pricing for %s/%s, so its calls are costed at $0; add it with otellix.RegisterModel", c.Provider, c.Model))
	}
}

// EstimateCost estimates the cost assuming the given number of output tokens.
// Used for pre-call budget checks where actual token counts are unknown.
func EstimateCost(provider, model string, estimatedOutputTokens int64) float64 {
	entry, ok := GetPricing(provider, model)
	if !ok {
		if provider == "ollama" {
			return 0
		}
		return 0
	}
	// Rough estimate: assume input tokens ≈ output tokens for estimation.
	return float64(estimatedOutputTokens) * (entry.InputPricePerMToken + entry.OutputPricePerMToken) / 1_000_000
}

// GetPricing returns the pricing entry for a specific provider/model combination.
// Returns (entry, false) if not found.
func GetPricing(provider, model string) (PricingEntry, bool) {
	key := provider + "/" + model
	pricingMu.RLock()
	defer pricingMu.RUnlock()

	entry, ok := pricingTable[key]
	if !ok {
		// Try ollama wildcard.
		if provider == "ollama" {
			entry, ok = pricingTable["ollama/any"]
		}
	}
	return entry, ok
}

// RegisterModel adds or updates pricing for a provider/model combination.
// This allows callers to add custom models or override built-in pricing.
//
// Example:
//
//	otellix.RegisterModel("anthropic", "claude-4-opus", otellix.PricingEntry{
//	    InputPricePerMToken:  20.0,
//	    OutputPricePerMToken: 100.0,
//	})
func RegisterModel(provider, model string, entry PricingEntry) {
	key := provider + "/" + model
	pricingMu.Lock()
	defer pricingMu.Unlock()
	pricingTable[key] = entry
}

// ListPricing returns a snapshot of all known provider/model pricing entries.
// The returned map's keys are in "provider/model" format (e.g., "anthropic/claude-sonnet-4-6").
// This is useful for analyzing pricing data and suggesting model alternatives.
func ListPricing() map[string]PricingEntry {
	pricingMu.RLock()
	defer pricingMu.RUnlock()

	out := make(map[string]PricingEntry, len(pricingTable))
	for k, v := range pricingTable {
		out[k] = v
	}
	return out
}
