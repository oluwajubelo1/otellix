package laravelgo_test

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"

	"github.com/oluwajubelo1/otellix"
	otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"
	"github.com/oluwajubelo1/otellix/providers"
)

func TestSpendListsTheBudgetsWithTheMostSpend(t *testing.T) {
	a := newApp(t, laravel.Options{}, keptIn(sharedStore{otellix.NewInMemoryBudgetStoreWithWindow(day)}), limits(nil))
	spendOn(a)

	checkRows(t, a.Command("otellix:spend").AssertSuccessful().AssertErrorOutputMissing("budgets shown"), spent()...)
	a.AssertNothingReported()
}

func TestSpendListsAsManyBudgetsAsAsked(t *testing.T) {
	a := newApp(t, laravel.Options{}, keptIn(sharedStore{otellix.NewInMemoryBudgetStoreWithWindow(day)}), limits(nil))
	spendOn(a)

	checkRows(t, a.Command("otellix:spend --top=2").AssertSuccessful().
		AssertErrorOutputContains("2 of 6 budgets shown, highest spend first. Use --top=0 to list them all."),
		spent()[:2]...)
	checkRows(t, a.Command("otellix:spend --top=0").AssertSuccessful().AssertErrorOutputMissing("budgets shown"), spent()...)
}

func TestSpendLooksUpOneUserOrProject(t *testing.T) {
	a := newApp(t, laravel.Options{}, keptIn(sharedStore{otellix.NewInMemoryBudgetStoreWithWindow(day)}), limits(nil))
	spendOn(a)
	r := resets()

	checkRows(t, a.Command("otellix:spend --user=1").AssertSuccessful(), []string{"user 1", "$25.00", "$30.00", "$5.00", r})
	checkRows(t, a.Command("otellix:spend --project=a").AssertSuccessful(), []string{"project a", "$37.50", "$100.00", "$62.50", r})
	checkRows(t, a.Command("otellix:spend --user=2 --project=team-3").AssertSuccessful(),
		[]string{"user 2", "$12.50", "$30.00", "$17.50", r},
		[]string{"project team-3", "$12.50", "$100.00", "$87.50", r},
	)
	// A user who hasn't spent anything has all of their limit left.
	checkRows(t, a.Command("otellix:spend --user=9").AssertSuccessful(), []string{"user 9", "$0.00", "$30.00", "$30.00", ""})
}

func TestSpendShowsSpendThatNoLimitApplies(t *testing.T) {
	a := newApp(t, laravel.Options{}, keptIn(sharedStore{otellix.NewInMemoryBudgetStoreWithWindow(day)}),
		laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": "30"}))
	// A cheap call, which costs a third of a cent.
	a.llm.Result = providers.CallResult{InputTokens: 1000, OutputTokens: 100}
	a.as(1).Get("/user/call").AssertOK().AssertSee("called")

	// Otellix keeps track of each project's spend without a project limit.
	r := resets()
	checkRows(t, a.Command("otellix:spend").AssertSuccessful(),
		[]string{"project a", "$0.0035", "none", "", r},
		[]string{"user 1", "$0.0035", "$30.00", "$30.00", r},
	)
}

func TestSpendSaysWhenNothingHasBeenSpent(t *testing.T) {
	a := newApp(t, laravel.Options{}, keptIn(sharedStore{otellix.NewInMemoryBudgetStoreWithWindow(day)}), limits(nil))

	result := a.Command("otellix:spend").AssertSuccessful().AssertErrorOutputContains("Nothing has been spent in this budget window.")
	if result.Stdout != "" {
		t.Errorf("the command printed %q, want no table", result.Stdout)
	}
}

func TestSpendNeedsSpendKeptWhereItCanSeeIt(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{"OTELLIX_USER_LIMIT": "30"}))
	a.as(1).Get("/user/call").AssertOK().AssertSee("called")

	// In a test, the command shares the memory of the application's requests.
	// On a server, it's a process of its own, which can't see theirs.
	for _, line := range []string{"otellix:spend", "otellix:spend --user=1"} {
		a.Command(line).AssertExitCode(1).AssertErrorOutputContains("set OTELLIX_BUDGET_STORE=redis")
	}
	a.AssertNothingReported()
}

func TestSpendNeedsABudgetLimit(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil)

	a.Command("otellix:spend").AssertExitCode(1).AssertErrorOutputContains("No budget limit is set")
	a.AssertNothingReported()
}

func TestSpendLooksUpBudgetsInAStoreThatCantListThem(t *testing.T) {
	a := newApp(t, laravel.Options{}, keptIn(unlistedStore{otellix.NewInMemoryBudgetStoreWithWindow(day)}), limits(nil))
	spendOn(a)

	a.Command("otellix:spend").AssertExitCode(1).
		AssertErrorOutputContains("can't list the budgets it holds. Look one up with --user or --project")
	checkRows(t, a.Command("otellix:spend --user=1").AssertSuccessful(), []string{"user 1", "$25.00", "$30.00", "$5.00", resets()})
	a.AssertNothingReported()
}

func TestSpendListsBudgetsKeptInRedis(t *testing.T) {
	prefix, other := newPrefix(), newPrefix()
	a := newApp(t, laravel.Options{}, byTeam, limits(map[string]string{
		"OTELLIX_BUDGET_STORE":  "redis",
		"OTELLIX_BUDGET_WINDOW": "day",
		"OTELLIX_REDIS_PREFIX":  prefix,
	}))
	useRedis(t, a, "default", prefix)
	// Another application, with budgets under another prefix.
	b := newApp(t, laravel.Options{}, byTeam, limits(map[string]string{
		"OTELLIX_BUDGET_STORE": "redis",
		"OTELLIX_REDIS_PREFIX": other,
	}))
	useRedis(t, b, "default", other)
	errs := captureErrors(t)

	spendOn(a)
	b.as(7).Get("/user/call").AssertOK().AssertSee("called")

	checkRows(t, a.Command("otellix:spend").AssertSuccessful(), spent()...)
	checkRows(t, a.Command("otellix:spend --user=1").AssertSuccessful(), spent()[1])
	if got := errs(); len(got) != 0 {
		t.Errorf("the OpenTelemetry error handler got %q, want nothing", got)
	}
}

func TestSpendListsBudgetsKeptInARedisCluster(t *testing.T) {
	prefix := newPrefix()
	a := newApp(t, laravel.Options{Config: clusterConfig(t)}, byTeam, limits(map[string]string{
		"OTELLIX_BUDGET_STORE":     "redis",
		"OTELLIX_BUDGET_WINDOW":    "day",
		"OTELLIX_REDIS_CONNECTION": "budgets",
		"OTELLIX_REDIS_PREFIX":     prefix,
	}))
	// In a cluster, the store puts the prefix in a hash tag.
	useRedis(t, a, "budgets", "{"+prefix+"}")
	spendOn(a)

	checkRows(t, a.Command("otellix:spend").AssertSuccessful(), spent()...)
}

func TestSpendFailsWhenRedisCantBeReached(t *testing.T) {
	cfg := laraveltest.Config()
	cfg.Redis.Connections["down"] = config.RedisConnection{URL: "redis://127.0.0.1:1"}
	a := newApp(t, laravel.Options{Config: cfg}, nil, laraveltest.Env(map[string]string{
		"OTELLIX_USER_LIMIT":       "30",
		"OTELLIX_BUDGET_STORE":     "redis",
		"OTELLIX_REDIS_CONNECTION": "down",
	}))

	// Budgets read spend they can't reach as $0. The command fails instead of
	// showing that.
	for _, line := range []string{"otellix:spend", "otellix:spend --user=1"} {
		result := a.Command(line).AssertExitCode(1).AssertErrorOutputContains(`can't reach the "down" Redis connection`)
		a.AssertReported(result.Err)
	}
}

// sharedStore is a budget store of the application's own that keeps spend
// where every server can see it, as a database would. Here, that's the
// test's memory, which the command shares with the application's requests.
type sharedStore struct {
	*otellix.InMemoryBudgetStore
}

// unlistedStore is a store like sharedStore that can't list the budgets it
// holds.
type unlistedStore struct {
	otellix.BudgetStore
}

// day is the budget window of these tests: a calendar day in UTC, so every
// budget with spend resets at the same time.
var day = otellix.CalendarDay(time.UTC)

// resets is when budgets with spend reset, as otellix:spend shows it.
func resets() string {
	return day.ResetAt(time.Now(), time.Time{}).Format("2006-01-02 15:04 MST")
}

// byTeam charges calls to the projects of teamOf.
func byTeam(cfg *otellixlaravel.Config) {
	cfg.Project = teamOf
}

// keptIn charges calls to the projects of teamOf, and keeps spend in store.
func keptIn(store otellix.BudgetStore) func(cfg *otellixlaravel.Config) {
	return func(cfg *otellixlaravel.Config) {
		byTeam(cfg)
		cfg.Store = store
	}
}

// limits sets these tests' budget limits, $30 a user, $100 a project and $20
// for the calls with no user, and env's settings.
func limits(env map[string]string) laraveltest.Option {
	all := map[string]string{
		"OTELLIX_USER_LIMIT":         "30",
		"OTELLIX_PROJECT_LIMIT":      "100",
		"OTELLIX_UNATTRIBUTED_LIMIT": "20",
	}
	maps.Copy(all, env)

	return laraveltest.Env(all)
}

// spendOn makes calls in a, each costing $12.50: two as user 1, one each as
// users 2 and 3, and one as a guest. teamOf charges users 1 and 2 to project
// a, and user 3 to project team-3.
func spendOn(a *app) {
	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
	a.as(2).Get("/user/call").AssertOK().AssertSee("called")
	a.as(3).Get("/user/call").AssertOK().AssertSee("called")
	a.Get("/call").AssertOK().AssertSee("called")
}

// spent returns the rows that otellix:spend shows after spendOn: the highest
// spend first, and budgets with the same spend in order of their IDs.
func spent() [][]string {
	r := resets()

	return [][]string{
		{"project a", "$37.50", "$100.00", "$62.50", r},
		{"user 1", "$25.00", "$30.00", "$5.00", r},
		{"unattributed", "$12.50", "$20.00", "$7.50", r},
		{"project team-3", "$12.50", "$100.00", "$87.50", r},
		{"user 2", "$12.50", "$30.00", "$17.50", r},
		{"user 3", "$12.50", "$30.00", "$17.50", r},
	}
}

// checkRows fails the test unless the command printed a table of budgets
// with these rows, in order.
func checkRows(t *testing.T, result *laraveltest.CommandResult, want ...[]string) {
	t.Helper()
	var rows [][]string
	for line := range strings.Lines(result.Stdout) {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "│") {
			continue
		}
		var cells []string
		for cell := range strings.SplitSeq(strings.Trim(line, "│"), "┆") {
			cells = append(cells, strings.TrimSpace(cell))
		}
		rows = append(rows, cells)
	}
	if len(rows) == 0 || !slices.Equal(rows[0], []string{"Budget", "Spent", "Limit", "Left", "Resets"}) {
		t.Fatalf("the command printed no table of budgets\nstdout:\n%s\nstderr:\n%s", result.Stdout, result.Stderr)
	}
	if got := rows[1:]; !slices.EqualFunc(got, want, slices.Equal) {
		t.Errorf("the table's rows are\n%q\nwant\n%q", got, want)
	}
}
