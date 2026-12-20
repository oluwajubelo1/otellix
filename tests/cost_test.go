package tests

import (
	"testing"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
)

func TestCalculateCost(t *testing.T) {
	tests := []struct {
		name     string
		provider string
		model    string
		result   providers.CallResult
		wantCost float64
	}{
		// --- Anthropic ---
		{
			name:     "anthropic/claude-opus-4-6",
			provider: "anthropic",
			model:    "claude-opus-4-6",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*5.0 + 500.0*25.0) / 1_000_000,
		},
		{
			name:     "anthropic/claude-sonnet-4-6",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200, CacheWriteTokens: 0},
			wantCost: (1000.0*3.0 + 500.0*15.0 + 200.0*0.30) / 1_000_000,
		},
		{
			name:     "anthropic/claude-haiku-4-5",
			provider: "anthropic",
			model:    "claude-haiku-4-5",
			result:   providers.CallResult{InputTokens: 5000, OutputTokens: 1000, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (5000.0*1.0 + 1000.0*5.0) / 1_000_000,
		},
		// --- OpenAI ---
		{
			name:     "openai/gpt-4o",
			provider: "openai",
			model:    "gpt-4o",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 100, CacheWriteTokens: 0},
			wantCost: (1000.0*2.50 + 500.0*10.0 + 100.0*1.25) / 1_000_000,
		},
		{
			name:     "openai/gpt-4o-mini",
			provider: "openai",
			model:    "gpt-4o-mini",
			result:   providers.CallResult{InputTokens: 2000, OutputTokens: 800, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (2000.0*0.15 + 800.0*0.60) / 1_000_000,
		},
		// --- Gemini ---
		{
			name:     "gemini/gemini-2.5-pro",
			provider: "gemini",
			model:    "gemini-2.5-pro",
			result:   providers.CallResult{InputTokens: 3000, OutputTokens: 1000, CacheReadTokens: 500, CacheWriteTokens: 0},
			wantCost: (3000.0*1.25 + 1000.0*10.0 + 500.0*0.31) / 1_000_000,
		},
		{
			name:     "gemini/gemini-2.5-flash",
			provider: "gemini",
			model:    "gemini-2.5-flash",
			result:   providers.CallResult{InputTokens: 10000, OutputTokens: 2000, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (10000.0*0.30 + 2000.0*2.50) / 1_000_000,
		},
		// --- OpenAI newer ---
		{
			name:     "openai/gpt-5.4",
			provider: "openai",
			model:    "gpt-5.4",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*2.50 + 500.0*15.0) / 1_000_000,
		},
		{
			name:     "openai/gpt-5-mini",
			provider: "openai",
			model:    "gpt-5-mini",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.25 + 500.0*2.0) / 1_000_000,
		},
		{
			name:     "openai/o3",
			provider: "openai",
			model:    "o3",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*2.0 + 500.0*8.0) / 1_000_000,
		},
		{
			name:     "openai/gpt-oss-120b",
			provider: "openai",
			model:    "gpt-oss-120b",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.30 + 500.0*1.20) / 1_000_000,
		},
		{
			name:     "openai/gpt-5.4-mini",
			provider: "openai",
			model:    "gpt-5.4-mini",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200},
			wantCost: (1000.0*0.75 + 500.0*4.50 + 200.0*0.075) / 1_000_000,
		},
		{
			name:     "openai/gpt-5.4-nano",
			provider: "openai",
			model:    "gpt-5.4-nano",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200},
			wantCost: (1000.0*0.20 + 500.0*1.25 + 200.0*0.02) / 1_000_000,
		},
		{
			name:     "openai/gpt-4.1",
			provider: "openai",
			model:    "gpt-4.1",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200},
			wantCost: (1000.0*2.0 + 500.0*8.0 + 200.0*0.50) / 1_000_000,
		},
		{
			name:     "openai/gpt-4.1-mini",
			provider: "openai",
			model:    "gpt-4.1-mini",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200},
			wantCost: (1000.0*0.40 + 500.0*1.60 + 200.0*0.10) / 1_000_000,
		},
		{
			// OpenAI lists no cached-input price for pro models.
			name:     "openai/gpt-5.5-pro charges cached tokens as input",
			provider: "openai",
			model:    "gpt-5.5-pro",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200},
			wantCost: (1000.0*30.0 + 500.0*180.0 + 200.0*30.0) / 1_000_000,
		},
		{
			name:     "openai/gpt-6.3-astra",
			provider: "openai",
			model:    "gpt-6.3-astra",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200},
			wantCost: (1000.0*8.0 + 500.0*40.0 + 200.0*0.40) / 1_000_000,
		},
		{
			name:     "openai/gpt-5.6-terra",
			provider: "openai",
			model:    "gpt-5.6-terra",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200},
			wantCost: (1000.0*2.0 + 500.0*12.0 + 200.0*0.20) / 1_000_000,
		},
		{
			name:     "openai/gpt-5.1",
			provider: "openai",
			model:    "gpt-5.1",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 200},
			wantCost: (1000.0*1.25 + 500.0*10.0 + 200.0*0.125) / 1_000_000,
		},
		// --- Anthropic newer ---
		{
			name:     "anthropic/claude-sonnet-5",
			provider: "anthropic",
			model:    "claude-sonnet-5",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*2.0 + 500.0*10.0) / 1_000_000,
		},
		{
			name:     "anthropic/claude-opus-5",
			provider: "anthropic",
			model:    "claude-opus-5",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*5.0 + 500.0*25.0) / 1_000_000,
		},
		{
			name:     "anthropic/claude-opus-5-5",
			provider: "anthropic",
			model:    "claude-opus-5-5",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 2000, CacheWriteTokens: 300},
			wantCost: (1000.0*4.0 + 500.0*20.0 + 2000.0*0.20 + 300.0*5.0) / 1_000_000,
		},
		{
			name:     "anthropic/claude-sonnet-5-5",
			provider: "anthropic",
			model:    "claude-sonnet-5-5",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 2000, CacheWriteTokens: 300},
			wantCost: (1000.0*2.0 + 500.0*10.0 + 2000.0*0.10 + 300.0*2.50) / 1_000_000,
		},
		{
			name:     "anthropic/claude-haiku-5-5",
			provider: "anthropic",
			model:    "claude-haiku-5-5",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 2000, CacheWriteTokens: 300},
			wantCost: (1000.0*0.10 + 500.0*0.50 + 2000.0*0.01 + 300.0*0.125) / 1_000_000,
		},
		{
			name:     "anthropic/claude-fable-5-2",
			provider: "anthropic",
			model:    "claude-fable-5-2",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 2000, CacheWriteTokens: 300},
			wantCost: (1000.0*8.0 + 500.0*40.0 + 2000.0*0.20 + 300.0*10.0) / 1_000_000,
		},
		{
			name:     "anthropic/claude-fable-5-1",
			provider: "anthropic",
			model:    "claude-fable-5-1",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 2000, CacheWriteTokens: 300},
			wantCost: (1000.0*10.0 + 500.0*50.0 + 2000.0*0.25 + 300.0*12.50) / 1_000_000,
		},
		{
			name:     "anthropic/claude-haiku-3",
			provider: "anthropic",
			model:    "claude-haiku-3",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.25 + 500.0*1.25) / 1_000_000,
		},
		// --- Gemini newer ---
		{
			name:     "gemini/gemini-3.6-flash",
			provider: "gemini",
			model:    "gemini-3.6-flash",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*1.50 + 500.0*7.50) / 1_000_000,
		},
		{
			name:     "gemini/gemini-3.1-pro",
			provider: "gemini",
			model:    "gemini-3.1-pro",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*2.0 + 500.0*12.0) / 1_000_000,
		},
		// --- Kimi (Moonshot) ---
		{
			name:     "kimi/kimi-k3",
			provider: "kimi",
			model:    "kimi-k3",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*3.0 + 500.0*15.0) / 1_000_000,
		},
		{
			name:     "kimi/kimi-k2.6",
			provider: "kimi",
			model:    "kimi-k2.6",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.95 + 500.0*4.0) / 1_000_000,
		},
		{
			name:     "kimi/kimi-k2",
			provider: "kimi",
			model:    "kimi-k2",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.60 + 500.0*2.50) / 1_000_000,
		},
		// --- DeepSeek ---
		{
			name:     "deepseek/deepseek-v4",
			provider: "deepseek",
			model:    "deepseek-v4",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.30 + 500.0*0.50) / 1_000_000,
		},
		{
			name:     "deepseek/deepseek-r1",
			provider: "deepseek",
			model:    "deepseek-r1",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.55 + 500.0*2.19) / 1_000_000,
		},
		{
			name:     "deepseek/deepseek-chat",
			provider: "deepseek",
			model:    "deepseek-chat",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.28 + 500.0*0.42) / 1_000_000,
		},
		// --- Qwen ---
		{
			name:     "qwen/qwen3.5-397b",
			provider: "qwen",
			model:    "qwen3.5-397b",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.60 + 500.0*3.60) / 1_000_000,
		},
		{
			name:     "qwen/qwen3.7-flash",
			provider: "qwen",
			model:    "qwen3.7-flash",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.03 + 500.0*0.13) / 1_000_000,
		},
		// --- GLM ---
		{
			name:     "glm/glm-5.2",
			provider: "glm",
			model:    "glm-5.2",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*1.40 + 500.0*4.40) / 1_000_000,
		},
		{
			name:     "glm/glm-4.5-air",
			provider: "glm",
			model:    "glm-4.5-air",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.20 + 500.0*1.10) / 1_000_000,
		},
		// --- ERNIE ---
		{
			name:     "ernie/ernie-4.5",
			provider: "ernie",
			model:    "ernie-4.5",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.55 + 500.0*2.20) / 1_000_000,
		},
		// --- Hunyuan ---
		{
			name:     "hunyuan/hunyuan-hy3",
			provider: "hunyuan",
			model:    "hunyuan-hy3",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*0.063 + 500.0*0.21) / 1_000_000,
		},
		// --- Mistral ---
		{
			name:     "mistral/mistral-large",
			provider: "mistral",
			model:    "mistral-large",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*2.0 + 500.0*6.0) / 1_000_000,
		},
		// --- Grok ---
		{
			name:     "grok/grok-4",
			provider: "grok",
			model:    "grok-4",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: (1000.0*3.0 + 500.0*15.0) / 1_000_000,
		},
		// --- Ollama (free) ---
		{
			name:     "ollama/llama3",
			provider: "ollama",
			model:    "llama3",
			result:   providers.CallResult{InputTokens: 5000, OutputTokens: 2000, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: 0,
		},
		// --- Edge cases ---
		{
			name:     "unknown provider/model returns 0",
			provider: "unknown",
			model:    "nonexistent",
			result:   providers.CallResult{InputTokens: 1000, OutputTokens: 500},
			wantCost: 0,
		},
		{
			name:     "zero tokens",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			result:   providers.CallResult{InputTokens: 0, OutputTokens: 0, CacheReadTokens: 0, CacheWriteTokens: 0},
			wantCost: 0,
		},
		{
			name:     "cached tokens only",
			provider: "anthropic",
			model:    "claude-sonnet-4-6",
			result:   providers.CallResult{InputTokens: 0, OutputTokens: 0, CacheReadTokens: 1000, CacheWriteTokens: 0},
			wantCost: (1000.0 * 0.30) / 1_000_000,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := otellix.CalculateCost(tt.provider, tt.model, tt.result)
			// Use approximate comparison for floating point.
			if diff := got - tt.wantCost; diff > 1e-12 || diff < -1e-12 {
				t.Errorf("CalculateCost(%s, %s) = %.12f, want %.12f",
					tt.provider, tt.model, got, tt.wantCost)
			}
		})
	}
}

func TestGetPricing(t *testing.T) {
	t.Run("known model returns entry", func(t *testing.T) {
		entry, ok := otellix.GetPricing("anthropic", "claude-sonnet-4-6")
		if !ok {
			t.Fatal("expected to find pricing for anthropic/claude-sonnet-4-6")
		}
		if entry.InputPricePerMToken != 3.0 {
			t.Errorf("input price = %f, want 3.0", entry.InputPricePerMToken)
		}
	})

	t.Run("unknown model returns false", func(t *testing.T) {
		_, ok := otellix.GetPricing("unknown", "model")
		if ok {
			t.Error("expected false for unknown model")
		}
	})

	t.Run("ollama wildcard", func(t *testing.T) {
		entry, ok := otellix.GetPricing("ollama", "custom-model")
		if !ok {
			t.Fatal("expected ollama wildcard to match")
		}
		if entry.InputPricePerMToken != 0 {
			t.Errorf("ollama should be free, got input price %f", entry.InputPricePerMToken)
		}
	})
}

func TestRegisterModel(t *testing.T) {
	otellix.RegisterModel("custom", "my-model", otellix.PricingEntry{
		InputPricePerMToken:      5.0,
		OutputPricePerMToken:     25.0,
		CacheReadPricePerMToken:  0.5,
		CacheWritePricePerMToken: 1.0,
	})

	entry, ok := otellix.GetPricing("custom", "my-model")
	if !ok {
		t.Fatal("expected to find custom model pricing")
	}
	if entry.InputPricePerMToken != 5.0 {
		t.Errorf("input price = %f, want 5.0", entry.InputPricePerMToken)
	}

	// Test cost calculation with custom model.
	cost := otellix.CalculateCost("custom", "my-model", providers.CallResult{
		InputTokens: 1_000_000, OutputTokens: 1_000_000, CacheReadTokens: 1_000_000, CacheWriteTokens: 1_000_000,
	})
	want := 5.0 + 25.0 + 0.5 + 1.0
	if diff := cost - want; diff > 1e-9 || diff < -1e-9 {
		t.Errorf("cost = %f, want %f", cost, want)
	}
}

func TestCalculateCostLongPrompt(t *testing.T) {
	// Claude Haiku 5.5 charges more once a prompt is over 100,000 tokens,
	// counting input, cache read and cache write tokens together.
	tests := []struct {
		name     string
		result   providers.CallResult
		wantCost float64
	}{
		{
			name:     "prompt of exactly 100,000 tokens pays the standard prices",
			result:   providers.CallResult{InputTokens: 60_000, OutputTokens: 1000, CacheReadTokens: 30_000, CacheWriteTokens: 10_000},
			wantCost: (60_000*0.10 + 1000*0.50 + 30_000*0.01 + 10_000*0.125) / 1_000_000,
		},
		{
			name:     "cache tokens count towards the prompt's length",
			result:   providers.CallResult{InputTokens: 60_000, OutputTokens: 1000, CacheReadTokens: 30_000, CacheWriteTokens: 10_001},
			wantCost: (60_000*0.50 + 1000*2.50 + 30_000*0.05 + 10_001*0.625) / 1_000_000,
		},
		{
			name:     "long prompt pays the higher prices for output too",
			result:   providers.CallResult{InputTokens: 150_000, OutputTokens: 2000},
			wantCost: (150_000*0.50 + 2000*2.50) / 1_000_000,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := otellix.CalculateCost("anthropic", "claude-haiku-5-5", tt.result)
			if diff := got - tt.wantCost; diff > 1e-12 || diff < -1e-12 {
				t.Errorf("CalculateCost = %.12f, want %.12f", got, tt.wantCost)
			}
		})
	}

	// OpenAI's newer models charge long-context prices, for every token,
	// once a request has more than 272,000 prompt tokens, cached ones included.
	openAITests := []struct {
		name     string
		model    string
		result   providers.CallResult
		wantCost float64
	}{
		{
			name:     "gpt-5.4 prompt of exactly 272,000 tokens pays the standard prices",
			model:    "gpt-5.4",
			result:   providers.CallResult{InputTokens: 200_000, OutputTokens: 1000, CacheReadTokens: 72_000},
			wantCost: (200_000*2.50 + 1000*15.0 + 72_000*0.25) / 1_000_000,
		},
		{
			name:     "gpt-5.4 cached tokens count towards the prompt's length",
			model:    "gpt-5.4",
			result:   providers.CallResult{InputTokens: 200_000, OutputTokens: 1000, CacheReadTokens: 72_001},
			wantCost: (200_000*5.0 + 1000*22.50 + 72_001*0.50) / 1_000_000,
		},
		{
			name:     "gpt-6-luna long prompt pays the higher prices for output too",
			model:    "gpt-6-luna",
			result:   providers.CallResult{InputTokens: 300_000, OutputTokens: 2000},
			wantCost: (300_000*0.20 + 2000*0.75) / 1_000_000,
		},
		{
			name:     "gpt-4o has no long-context prices",
			model:    "gpt-4o",
			result:   providers.CallResult{InputTokens: 300_000, OutputTokens: 2000},
			wantCost: (300_000*2.50 + 2000*10.0) / 1_000_000,
		},
	}
	for _, tt := range openAITests {
		t.Run(tt.name, func(t *testing.T) {
			got := otellix.CalculateCost("openai", tt.model, tt.result)
			if diff := got - tt.wantCost; diff > 1e-12 || diff < -1e-12 {
				t.Errorf("CalculateCost = %.12f, want %.12f", got, tt.wantCost)
			}
		})
	}

	t.Run("RegisterModel accepts long-prompt prices", func(t *testing.T) {
		otellix.RegisterModel("custom", "long-prompt-model", otellix.PricingEntry{
			InputPricePerMToken:  1.0,
			OutputPricePerMToken: 2.0,
			LongPrompt: otellix.LongPromptPricing{
				AbovePromptTokens:    1000,
				InputPricePerMToken:  3.0,
				OutputPricePerMToken: 4.0,
			},
		})
		short := otellix.CalculateCost("custom", "long-prompt-model", providers.CallResult{InputTokens: 1000, OutputTokens: 1000})
		long := otellix.CalculateCost("custom", "long-prompt-model", providers.CallResult{InputTokens: 1001, OutputTokens: 1000})
		if want := (1000*1.0 + 1000*2.0) / 1_000_000; short-want > 1e-12 || short-want < -1e-12 {
			t.Errorf("short prompt cost = %.12f, want %.12f", short, want)
		}
		if want := (1001*3.0 + 1000*4.0) / 1_000_000; long-want > 1e-12 || long-want < -1e-12 {
			t.Errorf("long prompt cost = %.12f, want %.12f", long, want)
		}
	})
}
