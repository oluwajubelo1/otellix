package semconv

import (
	"testing"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
)

// useMode sets the mode for one test and puts the previous one back after.
func useMode(t *testing.T, m Mode) {
	t.Helper()
	previous := current.Load()
	current.Store(&m)
	t.Cleanup(func() { current.Store(previous) })
}

// captureErrors collects what is reported through the OpenTelemetry error
// handler during one test.
func captureErrors(t *testing.T) *[]error {
	t.Helper()
	var errs []error
	previous := otel.GetErrorHandler()
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { errs = append(errs, err) }))
	t.Cleanup(func() { otel.SetErrorHandler(previous) })
	return &errs
}

func TestFromEnv(t *testing.T) {
	for value, want := range map[string]Mode{
		"":          Dup,
		"legacy":    Legacy,
		"dup":       Dup,
		"gen_ai":    GenAI,
		" GEN_AI ":  GenAI,
		"Legacy":    Legacy,
		"genai":     Dup, // unknown, so the default
		"gen_ai/up": Dup,
	} {
		if got := fromEnv(value); got != want {
			t.Errorf("fromEnv(%q) = %q, want %q", value, got, want)
		}
	}
}

func TestFromEnvReportsUnknownValues(t *testing.T) {
	errs := captureErrors(t)
	fromEnv("gen_ai")
	if len(*errs) != 0 {
		t.Fatalf("a known value reported %v", *errs)
	}
	fromEnv("genai")
	if len(*errs) != 1 {
		t.Fatalf("an unknown value reported %d errors, want 1", len(*errs))
	}
}

func TestCurrentReadsTheEnvironmentOnce(t *testing.T) {
	previous := current.Load()
	t.Cleanup(func() { current.Store(previous) })

	current.Store(nil)
	t.Setenv(EnvVar, "legacy")
	if got := Current(); got != Legacy {
		t.Fatalf("Current() = %q with %s=legacy, want %q", got, EnvVar, Legacy)
	}
	t.Setenv(EnvVar, "gen_ai")
	if got := Current(); got != Legacy {
		t.Errorf("Current() = %q after the variable changed, want %q, read once", got, Legacy)
	}
}

func TestSetIgnoresUnknownModes(t *testing.T) {
	useMode(t, GenAI)
	errs := captureErrors(t)

	Set("bogus")
	if got := Current(); got != GenAI {
		t.Errorf("Current() = %q after Set(\"bogus\"), want %q unchanged", got, GenAI)
	}
	if len(*errs) != 1 {
		t.Errorf("Set(\"bogus\") reported %d errors, want 1", len(*errs))
	}

	Set(Legacy)
	if got := Current(); got != Legacy {
		t.Errorf("Current() = %q after Set(Legacy), want %q", got, Legacy)
	}
}

func TestSpanName(t *testing.T) {
	for _, tc := range []struct {
		mode            Mode
		provider, model string
		stream          bool
		want            string
	}{
		{Legacy, "openai", "gpt-4o", false, "llm.call"},
		{Legacy, "openai", "gpt-4o", true, "llm.call.stream"},
		{Dup, "openai", "gpt-4o", false, "llm.call"},
		{Dup, "openai", "gpt-4o", true, "llm.call.stream"},
		{GenAI, "openai", "gpt-4o", false, "chat gpt-4o"},
		{GenAI, "openai", "gpt-4o", true, "chat gpt-4o"},
		{GenAI, "gemini", "gemini-2.5-flash", false, "generate_content gemini-2.5-flash"},
		{GenAI, "anthropic", "", false, "chat"},
	} {
		if got := SpanName(tc.mode, tc.provider, tc.model, tc.stream); got != tc.want {
			t.Errorf("SpanName(%q, %q, %q, %v) = %q, want %q", tc.mode, tc.provider, tc.model, tc.stream, got, tc.want)
		}
	}
}

func TestProviderNameFor(t *testing.T) {
	for provider, want := range map[string]string{
		"openai":    "openai",
		"anthropic": "anthropic",
		"ollama":    "ollama",
		"deepseek":  "deepseek",
		"mistral":   "mistral",
		"gemini":    "gcp.gemini",
		"kimi":      "moonshot_ai",
		"grok":      "x_ai",
		"custom":    "custom",
	} {
		if got := ProviderNameFor(provider); got != want {
			t.Errorf("ProviderNameFor(%q) = %q, want %q", provider, got, want)
		}
	}
}

func TestOperationFor(t *testing.T) {
	for provider, want := range map[string]string{
		"gemini":    OperationGenerateContent,
		"openai":    OperationChat,
		"anthropic": OperationChat,
		"":          OperationChat,
	} {
		if got := OperationFor(provider); got != want {
			t.Errorf("OperationFor(%q) = %q, want %q", provider, got, want)
		}
	}
}

func TestAttributeHelpersFollowTheMode(t *testing.T) {
	for _, tc := range []struct {
		mode Mode
		want []string
	}{
		{Legacy, []string{"llm.user_id"}},
		{Dup, []string{"llm.user_id", UserIDOtellix}},
		{GenAI, []string{UserIDOtellix}},
	} {
		t.Run(string(tc.mode), func(t *testing.T) {
			useMode(t, tc.mode)
			for name, attrs := range map[string][]string{
				"String":  keys(String("llm.user_id", UserIDOtellix, "ada")),
				"Bool":    keys(Bool("llm.user_id", UserIDOtellix, true)),
				"Float64": keys(Float64("llm.user_id", UserIDOtellix, 1)),
			} {
				if len(attrs) != len(tc.want) {
					t.Fatalf("%s returned %v, want %v", name, attrs, tc.want)
				}
				for i := range attrs {
					if attrs[i] != tc.want[i] {
						t.Errorf("%s returned %v, want %v", name, attrs, tc.want)
					}
				}
			}
		})
	}
}

func keys(attrs []attribute.KeyValue) []string {
	names := make([]string, len(attrs))
	for i, kv := range attrs {
		names[i] = string(kv.Key)
	}
	return names
}

func TestModalityFor(t *testing.T) {
	for reported, want := range map[string]string{
		"text":    ModalityText,
		"image":   ModalityImage,
		"audio":   ModalityAudio,
		"unknown": ModalityUnknown,
		"video":   ModalityUnknown,
		"Text":    ModalityUnknown,
		"":        ModalityUnknown,
	} {
		if got := ModalityFor(reported); got != want {
			t.Errorf("ModalityFor(%q) = %q, want %q", reported, got, want)
		}
	}
}
