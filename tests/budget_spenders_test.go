package tests

import (
	"context"
	"math"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/oluwajubelo1/otellix"
)

// wantBudget is a budget that Spenders, UserSpend or ProjectSpend should
// return.
type wantBudget struct {
	user, project string
	spend, limit  float64
}

// checkBudgets fails the test unless got holds the budgets in want, in
// order, each resetting about a day from now.
func checkBudgets(t *testing.T, got []otellix.BudgetSpend, want ...wantBudget) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("got %d budgets, want %d: %+v", len(got), len(want), got)
	}
	for i, w := range want {
		g := got[i]
		if g.UserID != w.user || g.ProjectID != w.project || math.Abs(g.Spend-w.spend) > 1e-9 || g.Limit != w.limit {
			t.Errorf("budget %d is %+v, want user %q, project %q, with $%.2f spent of $%.2f", i, g, w.user, w.project, w.spend, w.limit)
		}
		if until := time.Until(g.ResetAt); until < 23*time.Hour || until > 24*time.Hour {
			t.Errorf("budget %d resets at %v, want about a day from now", i, g.ResetAt)
		}
	}
}

func TestSpendersListsEveryBudgetWithSpendHighestFirst(t *testing.T) {
	ctx := context.Background()
	enforcer := otellix.NewBudgetEnforcer(&otellix.BudgetConfig{
		PerUserLimit:      5,
		PerProjectLimit:   50,
		UnattributedLimit: 2,
		Store:             otellix.NewInMemoryBudgetStore(24 * time.Hour),
	})
	enforcer.Record(ctx, "ada", "apollo", 3.00)
	enforcer.Record(ctx, "grace", "apollo", 1.00)
	enforcer.Record(ctx, "", "", 0.50)
	// Looking a user up records nothing, so they aren't a spender.
	enforcer.UserSpend(ctx, "linus")

	got, err := enforcer.Spenders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	checkBudgets(t, got,
		wantBudget{project: "apollo", spend: 4.00, limit: 50},
		wantBudget{user: "ada", spend: 3.00, limit: 5},
		wantBudget{user: "grace", spend: 1.00, limit: 5},
		wantBudget{spend: 0.50, limit: 2},
	)
}

func TestSpendersCountsTheHoldsOfCallsStillRunning(t *testing.T) {
	ctx := context.Background()
	enforcer := otellix.NewBudgetEnforcer(&otellix.BudgetConfig{
		PerUserLimit: 5,
		Store:        otellix.NewInMemoryBudgetStore(24 * time.Hour),
	})

	hold, ok := enforcer.Reserve(ctx, "ada", "", 0.25)
	if !ok {
		t.Fatal("the call should fit within ada's budget")
	}
	got, err := enforcer.Spenders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	checkBudgets(t, got, wantBudget{user: "ada", spend: 0.25, limit: 5})

	hold.Release(ctx)
	if got, _ := enforcer.Spenders(ctx); len(got) != 0 {
		t.Errorf("after the hold was released, Spenders returned %+v, want nothing", got)
	}
}

func TestSpendersListsSpendThatNoLimitApplies(t *testing.T) {
	ctx := context.Background()
	enforcer := otellix.NewBudgetEnforcer(&otellix.BudgetConfig{
		PerProjectLimit: 50,
		Store:           otellix.NewInMemoryBudgetStore(24 * time.Hour),
	})
	enforcer.Record(ctx, "ada", "apollo", 1.00)

	got, err := enforcer.Spenders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// Budgets with the same spend come in order of their IDs.
	checkBudgets(t, got,
		wantBudget{project: "apollo", spend: 1.00, limit: 50},
		wantBudget{user: "ada", spend: 1.00},
	)
}

func TestSpendersReadsSeparateUserAndProjectStores(t *testing.T) {
	ctx := context.Background()
	users := otellix.NewInMemoryBudgetStore(24 * time.Hour)
	enforcer := otellix.NewBudgetEnforcer(&otellix.BudgetConfig{
		PerUserLimit:    5,
		PerProjectLimit: 50,
		UserStore:       users,
		ProjectStore:    otellix.NewInMemoryBudgetStore(24 * time.Hour),
	})
	enforcer.Record(ctx, "ada", "apollo", 2.00)
	// Project spend in the user store isn't the project's: Otellix keeps it
	// in the project store.
	users.AddSpend(ctx, "project:stray", 9.00)

	got, err := enforcer.Spenders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	checkBudgets(t, got,
		wantBudget{project: "apollo", spend: 2.00, limit: 50},
		wantBudget{user: "ada", spend: 2.00, limit: 5},
	)
}

// staleStore lists keys besides those with spend, as the Redis store lists
// the keys whose spend has left the window until Redis expires them.
type staleStore struct {
	*otellix.InMemoryBudgetStore
	stale []string
}

func (s staleStore) BudgetKeys(ctx context.Context) ([]string, error) {
	keys, err := s.InMemoryBudgetStore.BudgetKeys(ctx)
	return append(keys, s.stale...), err
}

func TestSpendersListsOnlyBudgetsWithSpend(t *testing.T) {
	ctx := context.Background()
	enforcer := otellix.NewBudgetEnforcer(&otellix.BudgetConfig{
		PerUserLimit: 5,
		Store: staleStore{
			InMemoryBudgetStore: otellix.NewInMemoryBudgetStore(24 * time.Hour),
			// Keys with nothing spent, and keys that aren't budgets.
			stale: []string{"user:linus", "project:gone", "user:", "project:", "other:x", "user:ada"},
		},
	})
	enforcer.Record(ctx, "ada", "", 1.00)

	got, err := enforcer.Spenders(ctx)
	if err != nil {
		t.Fatal(err)
	}
	checkBudgets(t, got, wantBudget{user: "ada", spend: 1.00, limit: 5})
}

// unlistedStore is a budget store that can't list its keys.
type unlistedStore struct {
	otellix.BudgetStore
}

func TestSpendersNeedsStoresThatCanListTheirBudgets(t *testing.T) {
	ctx := context.Background()
	enforcer := otellix.NewBudgetEnforcer(&otellix.BudgetConfig{
		PerUserLimit: 5,
		Store:        unlistedStore{otellix.NewInMemoryBudgetStore(24 * time.Hour)},
	})
	enforcer.Record(ctx, "ada", "", 1.00)

	if _, err := enforcer.Spenders(ctx); err == nil || !strings.Contains(err.Error(), "otellix.BudgetLister") {
		t.Errorf("Spenders returned %v, want an error saying the store doesn't implement otellix.BudgetLister", err)
	}
	// Looking one budget up needs only the store's spend.
	checkBudgets(t, []otellix.BudgetSpend{enforcer.UserSpend(ctx, "ada")}, wantBudget{user: "ada", spend: 1.00, limit: 5})
}

func TestUserSpendAndProjectSpendLookUpOneBudget(t *testing.T) {
	ctx := context.Background()
	enforcer := otellix.NewBudgetEnforcer(&otellix.BudgetConfig{
		PerUserLimit:      5,
		PerProjectLimit:   50,
		UnattributedLimit: 2,
		Store:             otellix.NewInMemoryBudgetStore(24 * time.Hour),
	})
	enforcer.Record(ctx, "ada", "apollo", 3.00)
	enforcer.Record(ctx, "", "", 0.50)

	checkBudgets(t, []otellix.BudgetSpend{
		enforcer.UserSpend(ctx, "ada"),
		enforcer.UserSpend(ctx, "linus"),
		enforcer.UserSpend(ctx, ""),
		enforcer.ProjectSpend(ctx, "apollo"),
	},
		wantBudget{user: "ada", spend: 3.00, limit: 5},
		wantBudget{user: "linus", limit: 5},
		wantBudget{spend: 0.50, limit: 2},
		wantBudget{project: "apollo", spend: 3.00, limit: 50},
	)
	if got := enforcer.ProjectSpend(ctx, ""); got != (otellix.BudgetSpend{}) {
		t.Errorf(`ProjectSpend("") = %+v, want no budget`, got)
	}
}

func TestInMemoryStoreListsTheKeysWithSpendInTheWindow(t *testing.T) {
	ctx := context.Background()
	store := otellix.NewInMemoryBudgetStore(time.Hour)
	store.AddSpend(ctx, "user:ada", 1.00)
	store.AddSpend(ctx, "project:apollo", 2.00)
	store.GetSpend(ctx, "user:linus") // a lookup, with nothing spent

	keys, err := store.BudgetKeys(ctx)
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(keys)
	if want := []string{"project:apollo", "user:ada"}; !slices.Equal(keys, want) {
		t.Errorf("BudgetKeys returned %q, want %q", keys, want)
	}

	// Spend that has left the window doesn't count.
	short := otellix.NewInMemoryBudgetStore(50 * time.Millisecond)
	short.AddSpend(ctx, "user:ada", 1.00)
	time.Sleep(100 * time.Millisecond)
	if keys, _ := short.BudgetKeys(ctx); len(keys) != 0 {
		t.Errorf("BudgetKeys returned %q once the spend left the window, want nothing", keys)
	}
}
