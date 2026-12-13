# Contributing to Otellix

We love evaluating pull requests! Whether you're fixing bugs, adding new LLM providers, or expanding budget guardrail strategies, your contributions shape the future of practical LLM observability. Otellix is engineered especially to assist developers facing scaling costs in budget-constrained ecosystems, so thoughtful optimisations are strictly welcomed.

## Development Setup

1. Check out the project:
   ```bash
   git clone https://github.com/oluwajubelo1/otellix.git
   cd otellix
   ```
2. Check you're running Go 1.23 or newer. The [Fiber middleware](middleware/fiber) and the [Laravel Go package](integrations/laravelgo) are separate Go modules, and need Go 1.25 and Go 1.27 or newer.

## Finding something to work on

Issues labelled [good first issue](https://github.com/oluwajubelo1/otellix/labels/good%20first%20issue) are small and say where to start. Those labelled [help wanted](https://github.com/oluwajubelo1/otellix/labels/help%20wanted) are a step up. Comment on an issue before you start, so two people don't work on the same thing, and ask there if anything is unclear.

### Running robust tests

Every PR should ideally raise code coverage or maintain perfection across existing structures. To execute tests natively:

```bash
go test -v -race -cover ./...
```

The Fiber middleware and the Laravel Go package are separate modules, so run their tests from their own folders:

```bash
(cd middleware/fiber && go test -race ./...)
(cd integrations/laravelgo && go test -race ./...)
```

Tests that need Redis skip themselves when they can't reach it. CI runs them against a real Redis, so you don't need one to contribute.

If you are developing a new Provider wrapper (e.g. extending our Anthropic tracking API to another LLM environment), ensure you correctly satisfy the `providers.Provider` interface. Run the integration tests locally by supplying your personal API keys (if implementing actual network boundaries):

```bash
ANTHROPIC_API_KEY=your_key go run examples/realtime-stream/main.go
```

## Adding a new LLM provider

Implementing an untested LLM provider? Here is our design philosophy:
1. Wrap the provider using the `providers/provider.go` abstractions.
2. Build native mappings ensuring tokens (`InputTokens`, `OutputTokens`, `CacheReadTokens`, `CacheWriteTokens`) are explicitly collected securely inside your wrapper, alongside natively catching RateLimit and Timeout logic specifically.
3. Update the global pricing dictionary in `cost.go` dynamically with base metrics.
4. Open a pull request into `main` from a branch named `feat/[featurename]`.

## Pull Requests
- We follow structured **Conventional Commits** (e.g. `feat: add mistral provider`, `fix: correctly account cache metrics`).
- Name your branches explicitly natively: `feat/[name]`, `bugfix/[desc]`, `chore/[name]`.
- Open your pull request into `main`. CI doesn't run on pull requests into other branches.
- CI checks formatting, runs `golangci-lint` and runs the tests with the race detector. Run `gofmt -w .` and `golangci-lint run ./...` before you push to save pipeline time.
- A new feature gets a guide in [`docs/`](docs), linked from the README, and a change in behaviour updates the guides that describe it.
- Leave `CHANGELOG.md` alone: its entries are written when a release is made.
