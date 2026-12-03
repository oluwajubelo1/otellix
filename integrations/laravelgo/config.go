package laravelgo

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/config"

	"github.com/oluwajubelo1/otellix"
)

// Config is the package's settings. Register reads each one from the
// environment variable its comment names, then applies the functions passed
// to New, so code may change any of them.
type Config struct {
	// UserLimit is the most each signed-in user may spend on LLM calls, in
	// US dollars, per Window. OTELLIX_USER_LIMIT sets it. Zero, the default,
	// means no limit.
	//
	// While UserLimit is set and UnattributedLimit isn't, calls with no
	// signed-in user, such as those from queued jobs and guests, are refused
	// with *otellix.UnattributedCallError, so no call can spend without a
	// limit.
	UserLimit float64

	// ProjectLimit is the most each project may spend, in US dollars, per
	// Window. OTELLIX_PROJECT_LIMIT sets it. Project says which project a
	// call belongs to, so it needs Project. Zero, the default, means no
	// limit.
	ProjectLimit float64

	// UnattributedLimit is the most that calls with no signed-in user may
	// spend together, in US dollars, per Window. OTELLIX_UNATTRIBUTED_LIMIT
	// sets it. Zero, the default, means no limit.
	UnattributedLimit float64

	// Window is the period that limits apply to. OTELLIX_BUDGET_WINDOW sets
	// it: day or month for a calendar day or month in
	// OTELLIX_BUDGET_TIMEZONE (UTC unless set), or a duration such as 24h or
	// 720h for a rolling window. The default is a rolling 24 hours. It
	// applies to the default store: a Store of your own has its own window.
	Window otellix.BudgetWindow

	// Action is what happens to a call that would go over a limit.
	// OTELLIX_BUDGET_ACTION sets it: block, the default, refuses the call
	// with *otellix.BudgetExceededError; notify lets it run and records the
	// overrun on its span; and downgrade switches it to FallbackModel.
	Action otellix.FallbackAction

	// FallbackModel is the cheaper model that the downgrade Action switches
	// a call to. OTELLIX_FALLBACK_MODEL sets it.
	FallbackModel string

	// Project returns the ID of the project to charge a call to, such as
	// the signed-in user's team, or "" for none. Budgets limit the IDs it
	// returns, so derive them from state you trust, like the signed-in
	// user's record, never from request input. Nil, the default, charges
	// calls to no project.
	//
	// It runs for every call, including those from jobs and commands, whose
	// contexts have no auth guard: check auth.ID, which returns "" there,
	// before auth.User, which panics.
	Project func(ctx context.Context) string

	// Store holds how much each user and project has spent. Nil, the
	// default, keeps spend in this process's memory, which suits a single
	// server. With several servers, give them a shared store, such as
	// Otellix's Redis store, so they enforce one limit together.
	Store otellix.BudgetStore

	// Options apply to every call made through the package, before the
	// call's own options. For example, otellix.WithRequestCache.
	Options []otellix.Option
}

// configFromEnv reads the package's settings from env. A variable that
// doesn't parse is recorded on env, which stops the application starting.
func configFromEnv(env *config.Env) Config {
	loc := env.Value("OTELLIX_BUDGET_TIMEZONE", time.UTC, parseTimeZone)

	return Config{
		UserLimit:         env.Value("OTELLIX_USER_LIMIT", 0.0, parseLimit),
		ProjectLimit:      env.Value("OTELLIX_PROJECT_LIMIT", 0.0, parseLimit),
		UnattributedLimit: env.Value("OTELLIX_UNATTRIBUTED_LIMIT", 0.0, parseLimit),
		Window: env.Value("OTELLIX_BUDGET_WINDOW", otellix.RollingWindow(otellix.DefaultBudgetInterval), func(value string) (otellix.BudgetWindow, error) {
			return parseWindow(value, loc)
		}),
		Action:        env.Value("OTELLIX_BUDGET_ACTION", otellix.FallbackBlock, parseAction),
		FallbackModel: env.String("OTELLIX_FALLBACK_MODEL", ""),
	}
}

func parseLimit(value string) (float64, error) {
	limit, err := strconv.ParseFloat(value, 64)
	if err != nil || limit < 0 || math.IsInf(limit, 0) || math.IsNaN(limit) {
		return 0, errors.New("isn't an amount of US dollars of zero or more, such as 5 or 0.50")
	}

	return limit, nil
}

func parseWindow(value string, loc *time.Location) (otellix.BudgetWindow, error) {
	switch strings.ToLower(value) {
	case "day":
		return otellix.CalendarDay(loc), nil
	case "month":
		return otellix.CalendarMonth(loc), nil
	}
	d, err := time.ParseDuration(value)
	if err != nil || d <= 0 {
		return otellix.BudgetWindow{}, errors.New("isn't day, month, or a duration such as 24h or 720h")
	}

	return otellix.RollingWindow(d), nil
}

func parseTimeZone(value string) (*time.Location, error) {
	loc, err := time.LoadLocation(value)
	if err != nil {
		return nil, errors.New("isn't a time zone, such as UTC or Africa/Lagos")
	}

	return loc, nil
}

func parseAction(value string) (otellix.FallbackAction, error) {
	switch strings.ToLower(value) {
	case "block":
		return otellix.FallbackBlock, nil
	case "notify":
		return otellix.FallbackNotify, nil
	case "downgrade":
		return otellix.FallbackDowngrade, nil
	}

	return 0, errors.New("isn't block, notify, or downgrade")
}

// validate reports settings that would leave a budget unable to do what it
// says, which are mistakes in the application's setup.
func (c *Config) validate() error {
	if c.Action == otellix.FallbackDowngrade && c.FallbackModel == "" {
		return errors.New("otellix: the budget action is downgrade, but there's no model to downgrade to: set OTELLIX_FALLBACK_MODEL")
	}
	if c.ProjectLimit > 0 && c.Project == nil {
		return errors.New("otellix: OTELLIX_PROJECT_LIMIT is set, but nothing says which project a call belongs to: set Config.Project in otellixlaravel.New")
	}

	return nil
}

// budget returns the budget that the settings describe, or nil when they
// set no limit.
func (c *Config) budget() *otellix.BudgetConfig {
	if c.UserLimit == 0 && c.ProjectLimit == 0 && c.UnattributedLimit == 0 {
		return nil
	}
	store := c.Store
	if store == nil {
		store = otellix.NewInMemoryBudgetStoreWithWindow(c.Window)
	}

	return &otellix.BudgetConfig{
		PerUserLimit:      c.UserLimit,
		PerProjectLimit:   c.ProjectLimit,
		UnattributedLimit: c.UnattributedLimit,
		FallbackAction:    c.Action,
		FallbackModel:     c.FallbackModel,
		Store:             store,
	}
}
