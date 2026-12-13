package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"go.opentelemetry.io/otel"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/sdk/trace/tracetest"

	"github.com/oluwajubelo1/otellix"
)

// TestMiddlewareRecordsIdentityUnderTheConventionsNames checks the names the
// request span records the identity under, in each mode.
func TestMiddlewareRecordsIdentityUnderTheConventionsNames(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		conventions otellix.SemanticConventions
		want        map[string]string
		absent      []string
	}{
		{otellix.SemConvLegacy,
			map[string]string{"llm.user_id": "ada", "llm.user_verified": "true", "llm.user_attributed": "true"},
			[]string{"user.id", "otellix.user.id"}},
		{otellix.SemConvDup,
			map[string]string{"llm.user_id": "ada", "otellix.user.id": "ada", "user.id": "ada", "otellix.user.verified": "true"},
			nil},
		{otellix.SemConvGenAI,
			map[string]string{"otellix.user.id": "ada", "user.id": "ada", "otellix.user.verified": "true", "otellix.user.attributed": "true"},
			[]string{"llm.user_id"}},
	} {
		t.Run(string(tc.conventions), func(t *testing.T) {
			otellix.SetSemanticConventions(tc.conventions)
			t.Cleanup(func() { otellix.SetSemanticConventions(otellix.SemConvDup) })
			recorder := tracetest.NewSpanRecorder()
			tp := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(recorder))
			previous := otel.GetTracerProvider()
			otel.SetTracerProvider(tp)
			t.Cleanup(func() {
				otel.SetTracerProvider(previous)
				_ = tp.Shutdown(context.Background())
			})

			r := gin.New()
			r.Use(func(c *gin.Context) { c.Set("user_id", "ada") })
			r.Use(GinMiddleware(WithUserFromContext("user_id")))
			r.GET("/", func(*gin.Context) {})
			r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))

			ended := recorder.Ended()
			if len(ended) != 1 {
				t.Fatalf("got %d spans, want the request's", len(ended))
			}
			got := map[string]string{}
			for _, kv := range ended[0].Attributes() {
				got[string(kv.Key)] = kv.Value.Emit()
			}
			for key, want := range tc.want {
				if got[key] != want {
					t.Errorf("%s = %q, want %q", key, got[key], want)
				}
			}
			for _, key := range tc.absent {
				if _, ok := got[key]; ok {
					t.Errorf("%s recorded, want it left out", key)
				}
			}
			if tc.conventions == otellix.SemConvLegacy {
				for key := range got {
					if strings.HasPrefix(key, "otellix.") {
						t.Errorf("%s recorded, want only the original llm.* names", key)
					}
				}
			}
		})
	}
}
