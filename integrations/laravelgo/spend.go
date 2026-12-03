package laravelgo

import (
	"context"
	"flag"
	"fmt"

	"go.laravel.com/console"

	"github.com/oluwajubelo1/otellix"
)

// spendCommand is the otellix:spend command, which shows what has been
// spent against the application's budgets in the current window.
type spendCommand struct {
	user    string
	project string
	top     int
}

func (*spendCommand) Name() string { return "otellix:spend" }

func (*spendCommand) Description() string {
	return "Show what has been spent against your LLM budgets"
}

func (c *spendCommand) Flags(flags *flag.FlagSet) {
	flags.StringVar(&c.user, "user", "", "Show the budget of the user with this `ID`")
	flags.StringVar(&c.project, "project", "", "Show the budget of the project with this `ID`")
	flags.IntVar(&c.top, "top", 20, "List the `N` budgets with the most spend, or every budget with 0")
}

func (c *spendCommand) Run(ctx context.Context, out *console.Console) error {
	o := From(ctx)
	if o.budget == nil {
		out.Error("No budget limit is set, so Otellix doesn't keep track of spend. Set OTELLIX_USER_LIMIT, OTELLIX_PROJECT_LIMIT or OTELLIX_UNATTRIBUTED_LIMIT.")
		return console.Exit(1)
	}
	// A command runs in a process of its own, which can't see the memory of
	// the servers that made the calls.
	if _, ok := o.budget.Store.(*otellix.InMemoryBudgetStore); ok {
		out.Error("Spend is kept in the memory of each server, where this command can't see it. To see it here, keep spend in Redis: set OTELLIX_BUDGET_STORE=redis.")
		return console.Exit(1)
	}
	// The Redis store reads spend it can't reach as $0, which the command
	// would show as nothing spent.
	if store, ok := o.budget.Store.(*redisStore); ok {
		if err := store.ping(ctx); err != nil {
			return fmt.Errorf("otellix: can't reach the %q Redis connection, which keeps spend: %w", store.connection, err)
		}
	}
	enforcer := otellix.NewBudgetEnforcer(o.budget)

	if c.user != "" || c.project != "" {
		var budgets []otellix.BudgetSpend
		if c.user != "" {
			budgets = append(budgets, enforcer.UserSpend(ctx, c.user))
		}
		if c.project != "" {
			budgets = append(budgets, enforcer.ProjectSpend(ctx, c.project))
		}
		spendTable(out, budgets)

		return nil
	}

	if _, ok := o.budget.Store.(otellix.BudgetLister); !ok {
		out.Errorf("The budget store, a %T, can't list the budgets it holds. Look one up with --user or --project, or give the store a BudgetKeys method: see otellix.BudgetLister.", o.budget.Store)
		return console.Exit(1)
	}
	budgets, err := enforcer.Spenders(ctx)
	if err != nil {
		return err
	}
	if len(budgets) == 0 {
		out.Info("Nothing has been spent in this budget window.")
		return nil
	}
	shown := budgets
	if c.top > 0 && len(shown) > c.top {
		shown = shown[:c.top]
	}
	spendTable(out, shown)
	if len(shown) < len(budgets) {
		out.Infof("%d of %d budgets shown, highest spend first. Use --top=0 to list them all.", len(shown), len(budgets))
	}

	return nil
}

// spendTable writes budgets as a table: what each has spent, its limit,
// what's left, and when its spend next drops.
func spendTable(out *console.Console, budgets []otellix.BudgetSpend) {
	rows := make([][]string, len(budgets))
	for i, b := range budgets {
		spent, limit, left, resets := dollars(b.Spend), "none", "", ""
		if b.Limit > 0 {
			limit, left = dollars(b.Limit), dollars(max(b.Limit-b.Spend, 0))
			switch used := b.Spend / b.Limit; {
			case used >= 1:
				spent = out.Paint(console.Error, spent)
			case used >= 0.8:
				spent = out.Paint(console.Warning, spent)
			}
		}
		if b.Spend > 0 {
			resets = b.ResetAt.Format("2006-01-02 15:04 MST")
		}
		rows[i] = []string{budgetName(b), spent, limit, left, resets}
	}
	out.Table([]string{"Budget", "Spent", "Limit", "Left", "Resets"}, rows)
}

// budgetName names b: "user 42", "project 7", or "unattributed" for the
// budget that calls with no user share.
func budgetName(b otellix.BudgetSpend) string {
	switch {
	case b.UserID != "":
		return "user " + b.UserID
	case b.ProjectID != "":
		return "project " + b.ProjectID
	}

	return "unattributed"
}

// dollars formats amount in US dollars: to the cent, or, below a cent, as a
// cheap call costs, to a hundredth of a cent.
func dollars(amount float64) string {
	if amount > 0 && amount < 0.01 {
		return fmt.Sprintf("$%.4f", amount)
	}

	return fmt.Sprintf("$%.2f", amount)
}
