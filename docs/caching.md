# Prompt Caching ROI Analysis

Prompt caching is one of the most effective ways to reduce LLM costs. Providers like Anthropic and OpenAI now offer significant discounts for tokens served from cache. 

Otellix provides specialized metrics to help you quantify these savings in real-time.

## Captured Metrics

The following attributes are automatically added to your OTel spans:

| Attribute | Description |
| --- | --- |
| `llm.cache_read_tokens` | Tokens served from the provider-side cache. |
| `llm.cache_write_tokens` | Tokens written to the cache, billed at the model’s cache-write rate. |

Otellix uses separate rates for fresh input, cache reads, cache writes and output to calculate `llm.cost_usd`. A write can cost more than fresh input.

## Why it matters
By tracking `llm.cache_read_tokens` and the discounted cost in `llm.cost_usd`, you can:
1.  **Calculate ROI**: See the direct financial benefit of your prompt engineering efforts.
2.  **Optimize Cache TTLs**: Identify which prompts are frequently hit and which are rarely reused.
3.  **Budgeting**: Compare the cost of filling the cache with the savings from later reads.

## Provider Support

### Anthropic (Claude 3.5)
Otellix automatically extracts `cache_read_tokens` and `cache_write_tokens` from the Anthropic response metadata.

### OpenAI (GPT-4o)
OpenAI provides "Cached Tokens" in their usage block. Otellix maps these to the standard `cache_read` metric.

---

## Example Trace Analysis

Three calls each have 2,000 input tokens and 500 output tokens. Why do their costs differ?

The [GenAI input count](semantic-conventions.md#input-tokens-include-cached-tokens) includes cache reads and writes. In `providers.CallResult`, put only the fresh tokens in `InputTokens`. For a 2,000-token prompt with 1,000 cache reads and no writes, that leaves 1,000 fresh tokens.

This example runs locally with synthetic counts. It makes no model requests.

```go
package main

import (
	"fmt"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
)

func main() {
	calls := []providers.CallResult{
		{InputTokens: 2000, OutputTokens: 500},
		{InputTokens: 1000, CacheReadTokens: 1000, OutputTokens: 500},
		{InputTokens: 1000, CacheWriteTokens: 1000, OutputTokens: 500},
	}
	for _, call := range calls {
		usd := otellix.CalculateCost("anthropic", "claude-sonnet-5-5", call)
		fmt.Printf("$%.4f\n", usd)
	}
}
```

With the [built-in prices](../cost.go) for Claude Sonnet 5.5 shown below, the program prints the last column in order. Rates are in USD per million tokens.

| Prompt | Calculation | Cost per call |
| --- | --- | ---: |
| All fresh | (2,000 × $2 + 500 × $10) / 1,000,000 | $0.0090 |
| Half read from cache | (1,000 × $2 + 1,000 × $0.10 + 500 × $10) / 1,000,000 | $0.0071 |
| Half written to cache | (1,000 × $2 + 1,000 × $2.50 + 500 × $10) / 1,000,000 | $0.0095 |

A write followed by one read costs $0.0166 for the two calls. Two fresh calls cost $0.0180. Reusing the cached prefix once saves $0.0014 at these rates. If the entry expires before that read, the write alone adds $0.0005.
