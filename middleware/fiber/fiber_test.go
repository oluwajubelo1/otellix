package fiber

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	jwt "github.com/golang-jwt/jwt/v5"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"go.opentelemetry.io/otel"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
)

// serverKey is the key the server verifies tokens with. Tokens signed with
// any other key are forged.
var serverKey = []byte("server-key")

func verifyWithServerKey() Option {
	return WithVerifiedJWT(
		func(*jwt.Token) (any, error) { return serverKey, nil },
		jwt.WithValidMethods([]string{"HS256"}),
	)
}

// token returns a JWT for sub signed with key, already expired if expired is
// set. A nil key is one the server never checks, as a caller forging their
// identity would use.
func token(t *testing.T, sub string, key []byte, expired bool) string {
	t.Helper()
	if key == nil {
		key = []byte("attacker-key")
	}
	claims := jwt.MapClaims{"sub": sub}
	if expired {
		claims["exp"] = time.Now().Add(-time.Hour).Unix()
	}
	tok, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
	if err != nil {
		t.Fatalf("sign token: %v", err)
	}
	return tok
}

// refusal returns why a budget with per-user and per-project limits refuses
// a call made with ctx: the Kind of UnverifiedIdentityError, "unattributed"
// for an UnattributedCallError, or "" if the call is allowed.
func refusal(ctx context.Context) string {
	mock := &providers.MockProvider{ProviderName: "openai"}
	budget := &otellix.BudgetConfig{PerUserLimit: 1, PerProjectLimit: 1}
	_, err := otellix.Trace(ctx, mock, providers.CallParams{Model: "gpt-4o"}, otellix.WithBudgetConfig(budget))
	var unverified *otellix.UnverifiedIdentityError
	var unattributed *otellix.UnattributedCallError
	switch {
	case errors.As(err, &unverified):
		return unverified.Kind
	case errors.As(err, &unattributed):
		return "unattributed"
	}
	return ""
}

func TestMiddlewareIdentity(t *testing.T) {
	tests := []struct {
		name        string
		opts        []Option
		authUser    string // set in c.Locals by a fake auth middleware
		authProject string
		jwtSub      string
		jwtKey      []byte // signs the JWT; default: a key the server doesn't know
		jwtExpired  bool
		header      string // sent as X-Project-ID
		wantUser    string
		wantProject string
		// wantRefused is why a budget with per-user and per-project limits
		// refuses the call, as refusal returns it, or "" if it's allowed.
		wantRefused string
	}{
		{
			name:        "default reads the JWT sub unverified, and no project header",
			jwtSub:      "jwt_user",
			header:      "header_project",
			wantUser:    "jwt_user",
			wantRefused: "user",
		},
		{
			name:        "no credentials leaves identity empty",
			wantRefused: "unattributed",
		},
		{
			name:        "context keys ignore caller-supplied JWT and header",
			opts:        []Option{WithUserFromContext("user_id"), WithProjectFromContext("project_id")},
			authUser:    "verified_user",
			authProject: "verified_project",
			jwtSub:      "forged_user",
			header:      "forged_project",
			wantUser:    "verified_user",
			wantProject: "verified_project",
		},
		{
			name:        "context key with no verified user leaves user empty",
			opts:        []Option{WithUserFromContext("user_id")},
			jwtSub:      "forged_user",
			wantRefused: "unattributed",
		},
		{
			name:        "project header is read when opted in, unverified",
			opts:        []Option{WithUserFromContext("user_id"), WithProjectHeader("X-Project-ID")},
			authUser:    "verified_user",
			header:      "header_project",
			wantUser:    "verified_user",
			wantProject: "header_project",
			wantRefused: "project",
		},
		{
			name:     "verified JWT accepts a token signed with the server key",
			opts:     []Option{verifyWithServerKey()},
			jwtSub:   "signed_user",
			jwtKey:   serverKey,
			wantUser: "signed_user",
		},
		{
			name:        "verified JWT rejects a forged signature",
			opts:        []Option{verifyWithServerKey()},
			jwtSub:      "forged_user",
			wantRefused: "unattributed",
		},
		{
			name:        "verified JWT rejects an expired token",
			opts:        []Option{verifyWithServerKey()},
			jwtSub:      "expired_user",
			jwtKey:      serverKey,
			jwtExpired:  true,
			wantRefused: "unattributed",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var gotUser, gotProject, gotRefused string
			app := fiber.New()
			app.Use(func(c fiber.Ctx) error {
				if tc.authUser != "" {
					c.Locals("user_id", tc.authUser)
				}
				if tc.authProject != "" {
					c.Locals("project_id", tc.authProject)
				}
				return c.Next()
			})
			app.Use(Middleware(tc.opts...))
			app.Post("/generate", func(c fiber.Ctx) error {
				gotUser = otellix.UserFromContext(c.Context())
				gotProject = otellix.ProjectFromContext(c.Context())
				gotRefused = refusal(c.Context())
				return nil
			})

			req := httptest.NewRequest(http.MethodPost, "/generate", nil)
			if tc.jwtSub != "" {
				req.Header.Set("Authorization", "Bearer "+token(t, tc.jwtSub, tc.jwtKey, tc.jwtExpired))
			}
			if tc.header != "" {
				req.Header.Set("X-Project-ID", tc.header)
			}
			if _, err := app.Test(req); err != nil {
				t.Fatalf("request: %v", err)
			}

			if gotUser != tc.wantUser || gotProject != tc.wantProject {
				t.Errorf("got user=%q project=%q, want user=%q project=%q", gotUser, gotProject, tc.wantUser, tc.wantProject)
			}
			if gotRefused != tc.wantRefused {
				t.Errorf("budgeted call refused for %q, want %q", gotRefused, tc.wantRefused)
			}
		})
	}
}

func TestMiddlewareSpan(t *testing.T) {
	recorder := tracetest.NewSpanRecorder()
	tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(tp)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = tp.Shutdown(context.Background())
	})

	app := fiber.New()
	app.Use(Middleware())
	app.Get("/missing/:id", func(c fiber.Ctx) error {
		return fiber.ErrNotFound
	})

	req := httptest.NewRequest(http.MethodGet, "/missing/42", nil)
	req.Header.Set("Authorization", "Bearer "+token(t, "span_user", nil, false))
	if _, err := app.Test(req); err != nil {
		t.Fatalf("request: %v", err)
	}

	spans := recorder.Ended()
	if len(spans) != 1 {
		t.Fatalf("expected 1 span, got %d", len(spans))
	}
	got := map[string]any{}
	for _, kv := range spans[0].Attributes() {
		got[string(kv.Key)] = kv.Value.AsInterface()
	}

	want := map[string]any{
		"llm.user_id":         "span_user",
		"llm.user_verified":   false,
		"llm.user_attributed": true,
		"http.method":         "GET",
		"http.route":          "/missing/:id",
		"http.status_code":    int64(404),
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("attribute %s = %v, want %v", k, got[k], v)
		}
	}
}

// TestMiddlewareRecordsTheConventionsNames checks the names the request span
// records the identity under, and the LLM span its call under, in each mode
// of Otellix's semantic conventions.
func TestMiddlewareRecordsTheConventionsNames(t *testing.T) {
	for _, tc := range []struct {
		conventions otellix.SemanticConventions
		request     map[string]string // on the request span
		call        map[string]string // on the LLM span
		absent      []string          // from both
	}{
		{otellix.SemConvLegacy,
			map[string]string{"llm.user_id": "ada", "llm.user_verified": "true", "llm.project_id": "acme", "llm.project_verified": "true"},
			map[string]string{"llm.provider": "openai"},
			[]string{"user.id", "otellix.user.id", "otellix.project.id", "gen_ai.provider.name"}},
		{otellix.SemConvDup,
			map[string]string{"llm.user_id": "ada", "user.id": "ada", "otellix.user.id": "ada", "otellix.user.verified": "true", "llm.project_id": "acme", "otellix.project.id": "acme"},
			map[string]string{"llm.provider": "openai", "gen_ai.provider.name": "openai", "gen_ai.operation.name": "chat"},
			nil},
		{otellix.SemConvGenAI,
			map[string]string{"user.id": "ada", "otellix.user.id": "ada", "otellix.user.verified": "true", "otellix.project.id": "acme", "otellix.project.verified": "true"},
			map[string]string{"gen_ai.provider.name": "openai", "gen_ai.operation.name": "chat"},
			[]string{"llm.user_id", "llm.project_id", "llm.provider"}},
	} {
		t.Run(string(tc.conventions), func(t *testing.T) {
			otellix.SetSemanticConventions(tc.conventions)
			t.Cleanup(func() { otellix.SetSemanticConventions(otellix.SemConvDup) })
			recorder := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			prev := otel.GetTracerProvider()
			otel.SetTracerProvider(tp)
			t.Cleanup(func() {
				otel.SetTracerProvider(prev)
				_ = tp.Shutdown(context.Background())
			})

			app := fiber.New()
			app.Use(func(c fiber.Ctx) error {
				c.Locals("user_id", "ada")
				c.Locals("project_id", "acme")
				return c.Next()
			})
			app.Use(Middleware(WithUserFromContext("user_id"), WithProjectFromContext("project_id")))
			app.Post("/generate", func(c fiber.Ctx) error {
				mock := &providers.MockProvider{ProviderName: "openai"}
				_, err := otellix.Trace(c.Context(), mock, providers.CallParams{Model: "gpt-4o"})
				return err
			})
			if _, err := app.Test(httptest.NewRequest(http.MethodPost, "/generate", nil)); err != nil {
				t.Fatalf("request: %v", err)
			}

			ended := recorder.Ended()
			if len(ended) != 2 {
				t.Fatalf("got %d spans, want the LLM call's and the request's", len(ended))
			}
			spans := map[string]map[string]string{}
			for _, span := range ended {
				kind := "call"
				if span.Name() == "http.request" {
					kind = "request"
				}
				attrs := map[string]string{}
				for _, kv := range span.Attributes() {
					attrs[string(kv.Key)] = kv.Value.Emit()
				}
				spans[kind] = attrs
			}
			for kind, want := range map[string]map[string]string{"request": tc.request, "call": tc.call} {
				for key, value := range want {
					if spans[kind][key] != value {
						t.Errorf("%s span: %s = %q, want %q", kind, key, spans[kind][key], value)
					}
				}
				for _, key := range tc.absent {
					if _, ok := spans[kind][key]; ok {
						t.Errorf("%s span: %s recorded, want it left out", kind, key)
					}
				}
			}
		})
	}
}

// TestMiddlewareJoinsTheAppsProvider checks that when an earlier middleware
// starts a span from a provider of the app's own, the request span joins it
// instead of going to the global provider.
func TestMiddlewareJoinsTheAppsProvider(t *testing.T) {
	global := tracetest.NewSpanRecorder()
	globalProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(global))
	appSpans := tracetest.NewSpanRecorder()
	appProvider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(appSpans))
	prev := otel.GetTracerProvider()
	otel.SetTracerProvider(globalProvider)
	t.Cleanup(func() {
		otel.SetTracerProvider(prev)
		_ = globalProvider.Shutdown(context.Background())
		_ = appProvider.Shutdown(context.Background())
	})

	app := fiber.New()
	app.Use(func(c fiber.Ctx) error {
		ctx, span := appProvider.Tracer("app").Start(c.Context(), "request")
		defer span.End()
		c.SetContext(ctx)
		return c.Next()
	})
	app.Use(Middleware())
	app.Get("/", func(c fiber.Ctx) error { return nil })

	if _, err := app.Test(httptest.NewRequest(http.MethodGet, "/", nil)); err != nil {
		t.Fatalf("request: %v", err)
	}

	if n := len(global.Ended()); n != 0 {
		t.Errorf("the global provider recorded %d spans, want 0", n)
	}
	ended := appSpans.Ended()
	if len(ended) != 2 || ended[0].Name() != "http.request" || ended[1].Name() != "request" {
		t.Fatalf("the app's provider recorded %v, want http.request then request", ended)
	}
	if ended[0].Parent().SpanID() != ended[1].SpanContext().SpanID() {
		t.Errorf("http.request isn't a child of the app's request span")
	}
}
