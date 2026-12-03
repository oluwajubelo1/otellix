package tests

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/oluwajubelo1/otellix"
	"github.com/oluwajubelo1/otellix/providers"
)

// TestSeparateUserAndProjectStores checks that with a UserStore and a
// ProjectStore, each limit's spend goes to its own store and window.
func TestSeparateUserAndProjectStores(t *testing.T) {
	ctx := context.Background()
	userStore := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	projectStore := otellix.NewInMemoryBudgetStoreWithWindow(otellix.CalendarMonth(time.UTC))
	budget := &otellix.BudgetConfig{
		PerUserLimit:    1,
		PerProjectLimit: 10,
		UserStore:       userStore,
		ProjectStore:    projectStore,
	}
	mock := &providers.MockProvider{ProviderName: "openai", Result: providers.CallResult{OutputTokens: 1000}}

	if _, err := otellix.Trace(ctx, mock, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithProjectID("acme"), otellix.WithBudgetConfig(budget)); err != nil {
		t.Fatal(err)
	}

	cost := otellix.CalculateCost("openai", "gpt-4o", providers.CallResult{OutputTokens: 1000})
	for _, c := range []struct {
		name  string
		store *otellix.InMemoryBudgetStore
		key   string
		want  float64
	}{
		{"user spend in the user store", userStore, "user:ada", cost},
		{"project spend in the project store", projectStore, "project:acme", cost},
		{"no project spend in the user store", userStore, "project:acme", 0},
		{"no user spend in the project store", projectStore, "user:ada", 0},
	} {
		if got := c.store.GetSpend(ctx, c.key); got < c.want*0.999 || got > c.want*1.001 {
			t.Errorf("%s: got $%.6f, want $%.6f", c.name, got, c.want)
		}
	}
}

// TestSeparateStoresReleaseUserHoldWhenProjectIsFull checks that a call
// that fits the user's budget but not the project's holds nothing.
func TestSeparateStoresReleaseUserHoldWhenProjectIsFull(t *testing.T) {
	ctx := context.Background()
	userStore := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	projectStore := otellix.NewInMemoryBudgetStoreWithWindow(otellix.CalendarMonth(time.UTC))
	budget := &otellix.BudgetConfig{
		PerUserLimit:    1,
		PerProjectLimit: 0.000001,
		FallbackAction:  otellix.FallbackBlock,
		UserStore:       userStore,
		ProjectStore:    projectStore,
	}
	mock := &providers.MockProvider{ProviderName: "openai"}

	_, err := otellix.Trace(ctx, mock, providers.CallParams{Model: "gpt-4o"},
		otellix.WithUserID("ada"), otellix.WithProjectID("acme"), otellix.WithBudgetConfig(budget))

	var budgetErr *otellix.BudgetExceededError
	if !errors.As(err, &budgetErr) {
		t.Fatalf("expected the project's limit to block the call, got %v", err)
	}
	if spend := userStore.GetSpend(ctx, "user:ada"); spend != 0 {
		t.Errorf("the user's hold should be released when the project's doesn't fit, got $%.6f held", spend)
	}
	// The project's calendar month resets on the 1st, midnight UTC.
	if want := otellix.CalendarMonth(time.UTC).ResetAt(time.Now(), time.Time{}); !budgetErr.ResetAt.Equal(want) {
		t.Errorf("expected the project's reset time %v, got %v", want, budgetErr.ResetAt)
	}
}

// tenantKey is the context key of the tenant whose spend a tenantStore keeps.
type tenantKey struct{}

// tenantStore keeps spend only for calls whose context names a tenant, as a
// store that finds its connection in the context does. Without one, it can't
// reach its spend: it reads none, records none, and counts the call.
type tenantStore struct {
	spend   *otellix.InMemoryBudgetStore
	mu      sync.Mutex
	missing int
}

func (s *tenantStore) reachable(ctx context.Context) bool {
	if ctx.Value(tenantKey{}) != nil {
		return true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.missing++
	return false
}

func (s *tenantStore) GetSpend(ctx context.Context, key string) float64 {
	if !s.reachable(ctx) {
		return 0
	}
	return s.spend.GetSpend(ctx, key)
}

func (s *tenantStore) AddSpend(ctx context.Context, key string, amount float64) {
	if s.reachable(ctx) {
		s.spend.AddSpend(ctx, key, amount)
	}
}

func (s *tenantStore) GetResetTime(ctx context.Context, key string) time.Time {
	if !s.reachable(ctx) {
		return time.Time{}
	}
	return s.spend.GetResetTime(ctx, key)
}

func (s *tenantStore) Reserve(ctx context.Context, amount float64, limits []otellix.BudgetLimit) (string, bool, error) {
	if !s.reachable(ctx) {
		return "", false, errors.New("no tenant")
	}
	return s.spend.Reserve(ctx, amount, limits)
}

func (s *tenantStore) Release(ctx context.Context, id string, keys []string) {
	if s.reachable(ctx) {
		s.spend.Release(ctx, id, keys)
	}
}

// TestBudgetsReadTheStoreWithTheCallsContext checks that every use of the
// store gets the call's context, including the reads that describe a refused
// call and the budget left after one.
func TestBudgetsReadTheStoreWithTheCallsContext(t *testing.T) {
	ctx := context.WithValue(context.Background(), tenantKey{}, "acme")
	expensive := providers.CallResult{InputTokens: 1_000_000, OutputTokens: 1_000_000}
	cost := otellix.CalculateCost("openai", "gpt-4o", expensive)
	store := &tenantStore{spend: otellix.NewInMemoryBudgetStore(24 * time.Hour)}
	// One call's estimate fits within the limit, and its cost goes over it.
	budget := &otellix.BudgetConfig{PerUserLimit: cost / 2, FallbackAction: otellix.FallbackBlock, Store: store}
	mock := &providers.MockProvider{ProviderName: "openai", Result: expensive}
	params := providers.CallParams{Model: "gpt-4o"}
	opts := []otellix.Option{otellix.WithUserID("ada"), otellix.WithBudgetConfig(budget)}

	if _, err := otellix.Trace(ctx, mock, params, opts...); err != nil {
		t.Fatal(err)
	}
	_, callErr := otellix.Trace(ctx, mock, params, opts...)
	_, streamErr := otellix.TraceStream(ctx, mock, params, opts...)

	for name, err := range map[string]error{"call": callErr, "stream": streamErr} {
		var budgetErr *otellix.BudgetExceededError
		if !errors.As(err, &budgetErr) {
			t.Errorf("the %s over the limit returned %v, want a BudgetExceededError", name, err)
			continue
		}
		if budgetErr.CurrentSpend < cost*0.999 || budgetErr.CurrentSpend > cost*1.001 {
			t.Errorf("the refused %s reports $%.6f spent, want the first call's $%.6f", name, budgetErr.CurrentSpend, cost)
		}
	}
	if store.missing != 0 {
		t.Errorf("%d uses of the store came without the call's context", store.missing)
	}
}
