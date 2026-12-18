package otellix

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel"

	"github.com/oluwajubelo1/otellix/providers"
)

// FallbackAction determines what happens when a budget ceiling is exceeded.
type FallbackAction int

const (
	// FallbackBlock returns a BudgetExceededError immediately — the LLM is never called.
	FallbackBlock FallbackAction = iota

	// FallbackNotify calls the LLM anyway. If the call leaves no budget, its
	// span gets a budget.warning event.
	FallbackNotify

	// FallbackDowngrade swaps to a cheaper model (Config.FallbackModel) and proceeds.
	FallbackDowngrade
)

// String returns the action's name: "block", "notify" or "downgrade".
func (a FallbackAction) String() string {
	switch a {
	case FallbackBlock:
		return "block"
	case FallbackNotify:
		return "notify"
	case FallbackDowngrade:
		return "downgrade"
	}
	return "FallbackAction(" + strconv.Itoa(int(a)) + ")"
}

// BudgetConfig holds budget enforcement settings.
type BudgetConfig struct {
	// PerUserLimit is the maximum USD spend per user within the budget window.
	PerUserLimit float64

	// PerProjectLimit is the maximum USD spend per project within the budget window.
	PerProjectLimit float64

	// UnattributedLimit is the maximum USD spend, shared by all calls with no
	// user ID, within the budget window. If PerUserLimit is set and this
	// isn't, calls with no user ID return UnattributedCallError: they'd
	// otherwise escape every per-user limit.
	UnattributedLimit float64

	// PerUserDailyLimit is the maximum USD spend per user within the budget window.
	// It is used only when PerUserLimit is zero.
	//
	// Deprecated: the limit applies to the configured window, which need not be
	// a day. Use PerUserLimit.
	PerUserDailyLimit float64

	// PerProjectDailyLimit is the maximum USD spend per project within the budget window.
	// It is used only when PerProjectLimit is zero.
	//
	// Deprecated: the limit applies to the configured window, which need not be
	// a day. Use PerProjectLimit.
	PerProjectDailyLimit float64

	// FallbackAction determines what to do when the budget is exceeded.
	FallbackAction FallbackAction

	// FallbackModel is the cheaper model to use when FallbackDowngrade is triggered.
	FallbackModel string

	// Window is the budget window for the default in-memory store, e.g.
	// CalendarMonth(time.UTC). It takes precedence over ResetInterval.
	// Ignored when Store is set: configure the store's window instead.
	Window *BudgetWindow

	// ResetInterval is the rolling window duration for the default in-memory
	// store. Default: 24 hours. Ignored when Store or Window is set.
	ResetInterval time.Duration

	// Store is the backing store for budget data. Default: in-memory.
	Store BudgetStore

	// UserStore, when set, holds the spend for per-user limits and
	// UnattributedLimit instead of Store, so they can have a different
	// window from project limits. For example, a rolling 24-hour window for
	// users is fair in every time zone, while project limits follow your
	// billing month. Default: Store.
	UserStore BudgetStore

	// ProjectStore, when set, holds the spend for per-project limits
	// instead of Store. Default: Store.
	ProjectStore BudgetStore

	// EstimatedOutputTokens is how many output tokens the pre-call budget
	// check assumes a call will produce, capped at params.MaxTokens when that
	// is set. Default: 500. Input tokens are estimated from the prompt.
	EstimatedOutputTokens int64

	// ReserveWorstCase makes the pre-call check assume every call produces
	// its full params.MaxTokens of output. Concurrent calls then can never
	// overshoot a limit together, but a user can be blocked before reaching
	// it, because each call holds its worst case while it runs. Calls without
	// MaxTokens use EstimatedOutputTokens.
	ReserveWorstCase bool

	// UnpricedModel decides what happens when a call uses a model with no
	// pricing (see RegisterModel). Default: UnpricedAllow.
	UnpricedModel UnpricedModelAction

	// UnpricedModelPrice is the pricing used for models with no pricing of
	// their own, so their spend still counts towards budgets. It takes
	// precedence over UnpricedModel.
	UnpricedModelPrice *PricingEntry

	// OnExceeded, if set, is called when a call goes over a limit: before it
	// starts, if its estimated cost doesn't fit, or part way through a
	// stream that runs past what the budget can cover. It's called at most
	// once per call, with the call's context, after Otellix has decided what
	// to do about the call and before Trace, TraceStream or Recv returns. So
	// keep it quick, and hand slow work, such as sending an email, to a
	// queue or a goroutine. A call that fits its estimate but costs more
	// doesn't call it, though the next call over the limit does.
	//
	// Calls made with the context it gets don't call OnExceeded again, for
	// this budget or any other, so it can't set off an endless chain by
	// making an LLM call charged to the same budget.
	OnExceeded func(ctx context.Context, exceeded BudgetExceeded)
}

// UnpricedModelAction determines what happens when a budgeted call uses a
// model with no pricing, whose cost would otherwise count as $0.
type UnpricedModelAction int

const (
	// UnpricedAllow lets the call go ahead. Its cost counts as $0, and it is
	// flagged with the llm.pricing_missing span attribute and the
	// otellix.llm.calls.unpriced metric.
	UnpricedAllow UnpricedModelAction = iota

	// UnpricedBlock returns an UnpricedModelError and never calls the provider.
	UnpricedBlock
)

// UnpricedModelError is returned when BudgetConfig.UnpricedModel is
// UnpricedBlock and a call uses a model with no pricing.
type UnpricedModelError struct {
	Provider string
	Model    string
}

func (e *UnpricedModelError) Error() string {
	return fmt.Sprintf("otellix: no pricing for %s/%s, so its cost can't be checked against the budget; add it with otellix.RegisterModel",
		e.Provider, e.Model)
}

// UnverifiedIdentityError is returned when a budget limit would apply to a
// user or project ID that wasn't verified: one the HTTP middleware read from
// an unverified JWT or a header, which callers can set to anything. A limit
// on such an ID could be dodged by sending a new one with each request, or
// pointed at someone else's budget. The provider isn't called.
type UnverifiedIdentityError struct {
	// Kind is "user" or "project".
	Kind string
	// ID is the unverified ID.
	ID string
}

func (e *UnverifiedIdentityError) Error() string {
	fix := "WithVerifiedJWT or WithUserFromContext, or set it with otellix.ContextWithUser"
	if e.Kind == "project" {
		fix = "WithProjectFromContext, or set it with otellix.ContextWithProject"
	}
	return fmt.Sprintf("otellix: a budget limit applies to %s ID %q, which wasn't verified: it came from an unverified JWT or a header, which callers can set to anything. Verify it in the middleware with %s after your own auth check (the Fiber middleware needs v0.2.0 or later for this). See docs/verified-identity.md",
		e.Kind, e.ID, fix)
}

// UnattributedCallError is returned when a budget sets PerUserLimit but not
// UnattributedLimit, and a call has no user ID. No per-user limit could
// apply to such a call, so without this, anything that reached the call
// without a user, such as a request with no token, would be unlimited. The
// provider isn't called.
type UnattributedCallError struct{}

func (e *UnattributedCallError) Error() string {
	return "otellix: the budget limits each user, but the call has no user ID, so no limit would apply to it. " +
		"Set the user with otellix.WithUserID or the middleware, or cap all calls with no user together with BudgetConfig.UnattributedLimit. " +
		"See docs/attribution.md#calls-with-no-user"
}

// identityError returns an error if the call's identity would let it
// escape a budget limit: an UnverifiedIdentityError if a limit would depend
// on an unverified user or project ID, or an UnattributedCallError if the
// budget limits each user but the call has none and nothing caps such calls.
//
// A user ID matters to per-user limits, and to UnattributedLimit, which a
// call escapes by having any user ID.
func (c *Config) identityError() error {
	bc := c.BudgetConfig
	if bc == nil {
		return nil
	}
	if c.userUnverified && c.UserID != "" && (bc.userLimit() > 0 || bc.UnattributedLimit > 0) {
		return &UnverifiedIdentityError{Kind: "user", ID: c.UserID}
	}
	if c.projectUnverified && c.ProjectID != "" && bc.projectLimit() > 0 {
		return &UnverifiedIdentityError{Kind: "project", ID: c.ProjectID}
	}
	if c.UserID == "" && bc.userLimit() > 0 && bc.UnattributedLimit <= 0 {
		return &UnattributedCallError{}
	}
	return nil
}

// defaultEstimatedOutputTokens is the output assumed by the pre-call budget
// check when BudgetConfig.EstimatedOutputTokens is unset.
const defaultEstimatedOutputTokens = 500

// estimatedOutputTokens returns the output tokens the pre-call check assumes
// for params. A nil config, as for a call checked only against its run's
// limits, assumes the defaults.
func (c *BudgetConfig) estimatedOutputTokens(params providers.CallParams) int64 {
	maxTokens := int64(params.MaxTokens)
	var n int64
	if c != nil {
		if c.ReserveWorstCase && maxTokens > 0 {
			return maxTokens
		}
		n = c.EstimatedOutputTokens
	}
	if n <= 0 {
		n = defaultEstimatedOutputTokens
	}
	if maxTokens > 0 && maxTokens < n {
		return maxTokens
	}
	return n
}

// userLimit returns the per-user limit, falling back to the deprecated field.
func (c *BudgetConfig) userLimit() float64 {
	if c.PerUserLimit > 0 {
		return c.PerUserLimit
	}
	return c.PerUserDailyLimit
}

// projectLimit returns the per-project limit, falling back to the deprecated field.
func (c *BudgetConfig) projectLimit() float64 {
	if c.PerProjectLimit > 0 {
		return c.PerProjectLimit
	}
	return c.PerProjectDailyLimit
}

// BudgetStore is the interface for pluggable budget storage backends.
type BudgetStore interface {
	// GetSpend returns the current spend for a key within the budget window.
	GetSpend(ctx context.Context, key string) float64

	// AddSpend records additional spend for a key.
	AddSpend(ctx context.Context, key string, amount float64)

	// GetResetTime returns when the current budget window resets for a key.
	GetResetTime(ctx context.Context, key string) time.Time
}

// BudgetLimit is one limit a reservation must fit within.
type BudgetLimit struct {
	Key   string  // budget store key, e.g. "user:usr_123"
	Limit float64 // USD
}

// BudgetReserver is implemented by budget stores that can check limits and
// hold spend in one atomic step. Without it, concurrent calls can all pass
// the budget check before any of them records its spend, and together
// overshoot the limit. InMemoryBudgetStore and the Redis store implement it.
type BudgetReserver interface {
	// Reserve holds amount against every key in limits, but only if each
	// key's spend plus amount stays within its limit; otherwise it holds
	// nothing and returns ok=false. A hold counts as spend until it is
	// released or falls out of the budget window.
	Reserve(ctx context.Context, amount float64, limits []BudgetLimit) (id string, ok bool, err error)

	// Release drops the hold id from keys. Actual spend is recorded
	// separately with AddSpend.
	Release(ctx context.Context, id string, keys []string)
}

// BudgetLister is implemented by budget stores that can list the keys they
// keep spend under, so reports can find every budget with spend.
// BudgetEnforcer.Spenders needs it. InMemoryBudgetStore and the Redis store
// implement it.
type BudgetLister interface {
	// BudgetKeys returns the keys that hold spend, such as "user:42",
	// "project:7" and "unattributed", in any order. It may include keys
	// whose spend has since left the window.
	BudgetKeys(ctx context.Context) ([]string, error)
}

// BudgetExceededError is returned when a call is blocked by budget enforcement.
//
// ResetAt is in the window's time zone for calendar windows, and in UTC for
// rolling ones. To show it to a user, convert it to theirs with
// ResetAt.In(userLocation).
type BudgetExceededError struct {
	UserID       string
	ProjectID    string
	CurrentSpend float64
	Limit        float64
	ResetAt      time.Time
}

func (e *BudgetExceededError) Error() string {
	return fmt.Sprintf("budget exceeded: user=%s project=%s spend=$%.4f limit=$%.4f resets=%s",
		e.UserID, e.ProjectID, e.CurrentSpend, e.Limit, e.ResetAt.Format(time.RFC3339))
}

// BudgetExceeded describes a call that went over a budget limit, for
// BudgetConfig.OnExceeded. It holds what the BudgetExceededError of a
// refused call holds, and what Otellix did about the call.
type BudgetExceeded struct {
	// UserID and ProjectID are the call's user and project.
	UserID    string
	ProjectID string
	// Limit is the limit the call went over, and CurrentSpend what was spent
	// against it, including the holds of calls still running. With several
	// limits, it's the one with the least left.
	CurrentSpend float64
	Limit        float64
	// ResetAt is when the limit's spend starts to drop: the start of the
	// next day or month for a calendar window, or, for a rolling window, when
	// the oldest spend in it stops counting.
	ResetAt time.Time
	// Action is what Otellix did about the call. FallbackBlock refused it,
	// or cut its stream off. FallbackNotify let it run. FallbackDowngrade
	// switched it to the fallback model.
	//
	// Action can differ from the budget's FallbackAction. A call that
	// FallbackDowngrade can't switch, because there's no fallback model,
	// runs as it is, and so does a stream that goes over part way, since it
	// can't change model once it's running. Both have FallbackNotify.
	Action FallbackAction
}

// BudgetSpend is what has been spent against one budget in its window: a
// user's, a project's, or the one that calls with no user share. See
// BudgetEnforcer.Spenders, UserSpend and ProjectSpend.
type BudgetSpend struct {
	// UserID is the user whose budget it is, and ProjectID the project.
	// Both are "" for the budget that calls with no user share.
	UserID    string
	ProjectID string
	// Spend is what has been spent in the window, in US dollars, including
	// the holds of calls still running.
	Spend float64
	// Limit is the budget's limit, or 0 if none applies. Otellix records
	// each user's and project's spend even when no limit applies to them.
	Limit float64
	// ResetAt is when the budget's spend next drops: the start of the next
	// day or month for a calendar window, or, for a rolling window, when the
	// oldest spend in it stops counting.
	ResetAt time.Time
}

// spendEntry holds a key's spend as time-ordered buckets, plus the holds of
// calls still in flight.
type spendEntry struct {
	mu      sync.Mutex
	buckets []spendBucket
	holds   map[string]spendHold
}

// spendHold is spend reserved by a call in flight.
type spendHold struct {
	amount float64
	at     time.Time
}

// spendBucket is one or more spend events merged together. It counts
// towards the window until its latest event falls out of it.
type spendBucket struct {
	amount float64
	first  time.Time
	last   time.Time
}

// InMemoryBudgetStore is a thread-safe, in-memory budget store. Spend is
// lost when the process restarts, so it suits development, tests and
// single-process deployments. Use RedisBudgetStore for anything else.
type InMemoryBudgetStore struct {
	data   sync.Map // map[string]*spendEntry
	window BudgetWindow
	holdID atomic.Uint64
}

// NewInMemoryBudgetStore creates a new in-memory store with a rolling window of the given length.
func NewInMemoryBudgetStore(interval time.Duration) *InMemoryBudgetStore {
	return NewInMemoryBudgetStoreWithWindow(RollingWindow(interval))
}

// NewInMemoryBudgetStoreWithWindow creates a new in-memory store with the given window,
// e.g. CalendarMonth(time.UTC).
func NewInMemoryBudgetStoreWithWindow(window BudgetWindow) *InMemoryBudgetStore {
	return &InMemoryBudgetStore{window: window}
}

func (s *InMemoryBudgetStore) getOrCreate(key string) *spendEntry {
	val, _ := s.data.LoadOrStore(key, &spendEntry{})
	return val.(*spendEntry)
}

// prune drops buckets and holds that no longer count at now. Callers must hold entry.mu.
func (s *InMemoryBudgetStore) prune(entry *spendEntry, now time.Time) {
	start := s.window.Start(now)
	i := 0
	for i < len(entry.buckets) && entry.buckets[i].last.Before(start) {
		i++
	}
	entry.buckets = entry.buckets[i:]

	for id, h := range entry.holds {
		if h.at.Before(start) {
			delete(entry.holds, id)
		}
	}
}

// total returns the spend that counts at now, holds included. Callers must hold entry.mu.
func (s *InMemoryBudgetStore) total(entry *spendEntry, now time.Time) float64 {
	s.prune(entry, now)
	var total float64
	for _, b := range entry.buckets {
		total += b.amount
	}
	for _, h := range entry.holds {
		total += h.amount
	}
	return total
}

func (s *InMemoryBudgetStore) GetSpend(ctx context.Context, key string) float64 {
	entry := s.getOrCreate(key)
	entry.mu.Lock()
	defer entry.mu.Unlock()

	return s.total(entry, time.Now())
}

// Reserve holds amount against every key in limits if each key's spend plus
// amount stays within its limit.
func (s *InMemoryBudgetStore) Reserve(ctx context.Context, amount float64, limits []BudgetLimit) (string, bool, error) {
	keys := make([]string, len(limits))
	for i, l := range limits {
		keys[i] = l.Key
	}
	// Lock in sorted order so calls locking overlapping keys can't deadlock.
	slices.Sort(keys)
	keys = slices.Compact(keys)
	entries := make(map[string]*spendEntry, len(keys))
	for _, k := range keys {
		entry := s.getOrCreate(k)
		entry.mu.Lock()
		defer entry.mu.Unlock()
		entries[k] = entry
	}

	now := time.Now()
	for _, l := range limits {
		if s.total(entries[l.Key], now)+amount > l.Limit {
			return "", false, nil
		}
	}

	id := strconv.FormatUint(s.holdID.Add(1), 10)
	for _, entry := range entries {
		if entry.holds == nil {
			entry.holds = make(map[string]spendHold)
		}
		entry.holds[id] = spendHold{amount: amount, at: now}
	}
	return id, true, nil
}

// Release drops the hold id from keys.
func (s *InMemoryBudgetStore) Release(ctx context.Context, id string, keys []string) {
	for _, k := range keys {
		entry := s.getOrCreate(k)
		entry.mu.Lock()
		delete(entry.holds, id)
		entry.mu.Unlock()
	}
}

func (s *InMemoryBudgetStore) AddSpend(ctx context.Context, key string, amount float64) {
	entry := s.getOrCreate(key)
	entry.mu.Lock()
	defer entry.mu.Unlock()

	now := time.Now()
	s.prune(entry, now)

	if n := len(entry.buckets); n > 0 && s.window.canMerge(entry.buckets[n-1].first, now) {
		entry.buckets[n-1].amount += amount
		entry.buckets[n-1].last = now
		return
	}
	entry.buckets = append(entry.buckets, spendBucket{amount: amount, first: now, last: now})
}

func (s *InMemoryBudgetStore) GetResetTime(ctx context.Context, key string) time.Time {
	entry := s.getOrCreate(key)
	entry.mu.Lock()
	defer entry.mu.Unlock()

	now := time.Now()
	s.prune(entry, now)
	var oldest time.Time
	if len(entry.buckets) > 0 {
		oldest = entry.buckets[0].last
	}
	return s.window.ResetAt(now, oldest)
}

// BudgetKeys returns the keys with spend, or holds, in the window.
func (s *InMemoryBudgetStore) BudgetKeys(ctx context.Context) ([]string, error) {
	now := time.Now()
	var keys []string
	s.data.Range(func(key, value any) bool {
		entry := value.(*spendEntry)
		entry.mu.Lock()
		spent := s.total(entry, now) > 0
		entry.mu.Unlock()
		if spent {
			keys = append(keys, key.(string))
		}
		return true
	})
	return keys, nil
}

// unattributedKey is the budget store key shared by calls with no user ID.
const unattributedKey = "unattributed"

// BudgetEnforcer checks and records budget usage.
type BudgetEnforcer struct {
	config *BudgetConfig
	// userStore holds per-user and unattributed spend, projectStore
	// per-project spend. Both are config.Store unless split is set.
	userStore    BudgetStore
	projectStore BudgetStore
	split        bool
}

// reportingExceeded marks the context that OnExceeded gets, so calls made
// with it don't call OnExceeded again.
type reportingExceeded struct{}

// reportExceeded calls the budget's OnExceeded, if it's set, for a call
// that went over a limit, with what Otellix did about it. budget describes
// the limit, if the caller has already built it to return, or is nil.
func (e *BudgetEnforcer) reportExceeded(ctx context.Context, userID, projectID string, action FallbackAction, budget *BudgetExceededError) {
	if e.config.OnExceeded == nil || ctx.Value(reportingExceeded{}) != nil {
		return
	}
	if budget == nil {
		budget = e.BudgetErrorContext(ctx, userID, projectID)
	}
	e.config.OnExceeded(context.WithValue(ctx, reportingExceeded{}, true), BudgetExceeded{
		UserID:       budget.UserID,
		ProjectID:    budget.ProjectID,
		CurrentSpend: budget.CurrentSpend,
		Limit:        budget.Limit,
		ResetAt:      budget.ResetAt,
		Action:       action,
	})
}

// defaultStoreMu guards the lazy creation of a config's default store, so
// concurrent first calls on the same config share one store.
var defaultStoreMu sync.Mutex

// NewBudgetEnforcer creates a new enforcer. Uses InMemoryBudgetStore if
// config.Store is nil and a limit needs it.
func NewBudgetEnforcer(config *BudgetConfig) *BudgetEnforcer {
	defaultStoreMu.Lock()
	defer defaultStoreMu.Unlock()

	if config.Store == nil && (config.UserStore == nil || config.ProjectStore == nil) {
		window := RollingWindow(config.ResetInterval)
		if config.Window != nil {
			window = *config.Window
		}
		config.Store = NewInMemoryBudgetStoreWithWindow(window)
	}

	e := &BudgetEnforcer{
		config:       config,
		userStore:    config.Store,
		projectStore: config.Store,
		split:        config.UserStore != nil || config.ProjectStore != nil,
	}
	if config.UserStore != nil {
		e.userStore = config.UserStore
	}
	if config.ProjectStore != nil {
		e.projectStore = config.ProjectStore
	}
	return e
}

// userKeyPrefix and projectKeyPrefix start the store keys of each user's
// and each project's budget.
const (
	userKeyPrefix    = "user:"
	projectKeyPrefix = "project:"
)

// storeFor returns the store that holds key's spend.
func (e *BudgetEnforcer) storeFor(key string) BudgetStore {
	if strings.HasPrefix(key, projectKeyPrefix) {
		return e.projectStore
	}
	return e.userStore
}

// userBudget returns the store key and limit that apply to userID: the
// user's own budget, or the shared unattributed budget when userID is empty.
// An empty key means no user-level limit applies.
func (e *BudgetEnforcer) userBudget(userID string) (key string, limit float64) {
	if userID != "" {
		if l := e.config.userLimit(); l > 0 {
			return userKeyPrefix + userID, l
		}
		return "", 0
	}
	if e.config.UnattributedLimit > 0 {
		return unattributedKey, e.config.UnattributedLimit
	}
	return "", 0
}

// limits returns the limits that apply to a call: the user's (or the shared
// unattributed one) and the project's.
func (e *BudgetEnforcer) limits(userID, projectID string) []BudgetLimit {
	var limits []BudgetLimit
	if key, limit := e.userBudget(userID); key != "" {
		limits = append(limits, BudgetLimit{Key: key, Limit: limit})
	}
	if l := e.config.projectLimit(); l > 0 && projectID != "" {
		limits = append(limits, BudgetLimit{Key: projectKeyPrefix + projectID, Limit: l})
	}
	return limits
}

// limitGroup is the limits held in one store.
type limitGroup struct {
	store  BudgetStore
	limits []BudgetLimit
}

// groups splits limits by the store that holds them, user limits first.
// With one store, they stay together, so they're reserved in one step.
func (e *BudgetEnforcer) groups(limits []BudgetLimit) []limitGroup {
	if !e.split {
		return []limitGroup{{store: e.userStore, limits: limits}}
	}
	var user, project []BudgetLimit
	for _, l := range limits {
		if strings.HasPrefix(l.Key, projectKeyPrefix) {
			project = append(project, l)
		} else {
			user = append(user, l)
		}
	}
	var groups []limitGroup
	if len(user) > 0 {
		groups = append(groups, limitGroup{store: e.userStore, limits: user})
	}
	if len(project) > 0 {
		groups = append(groups, limitGroup{store: e.projectStore, limits: project})
	}
	return groups
}

// Check determines whether a call is allowed given current budget usage.
// Returns (allowed, fallbackAction).
//
// Check holds nothing, so calls checked at the same time can all be allowed
// and together overshoot a limit. Use Reserve to prevent that.
func (e *BudgetEnforcer) Check(ctx context.Context, userID, projectID string, estimatedCost float64) (bool, FallbackAction) {
	for _, l := range e.limits(userID, projectID) {
		if e.storeFor(l.Key).GetSpend(ctx, l.Key)+estimatedCost > l.Limit {
			return false, e.config.FallbackAction
		}
	}
	return true, e.config.FallbackAction
}

// Reservation is spend held against a call's budgets while the call runs,
// so calls made at the same time can't all pass the budget check at once.
type Reservation struct {
	holds []hold
	once  sync.Once
}

// hold is spend held in one store.
type hold struct {
	store BudgetReserver
	id    string
	keys  []string
}

// Release drops the hold. It is safe to call more than once, and on a nil
// Reservation.
func (r *Reservation) Release(ctx context.Context) {
	if r == nil {
		return
	}
	r.once.Do(func() {
		// Release even if ctx was cancelled, or the hold would count against
		// the budget until it falls out of the window.
		ctx := context.WithoutCancel(ctx)
		for _, h := range r.holds {
			h.store.Release(ctx, h.id, h.keys)
		}
	})
}

// Reserve checks whether estimatedCost fits within every budget that applies
// to the call and, if it does, holds it until the returned Reservation is
// released. Record the call's actual cost with Record, then release the hold.
//
// Limits in one store are checked and held in one atomic step. With a
// separate UserStore and ProjectStore, each store is held in turn, and if
// one doesn't fit, the holds already made are released.
//
// It returns a nil Reservation when nothing was held: no limit applies, the
// call isn't allowed, or the stores don't implement BudgetReserver, in which
// case it falls back to checking them.
func (e *BudgetEnforcer) Reserve(ctx context.Context, userID, projectID string, estimatedCost float64) (*Reservation, bool) {
	limits := e.limits(userID, projectID)
	if len(limits) == 0 {
		return nil, true
	}

	res := &Reservation{}
	for _, g := range e.groups(limits) {
		reserver, ok := g.store.(BudgetReserver)
		if !ok {
			for _, l := range g.limits {
				if g.store.GetSpend(ctx, l.Key)+estimatedCost > l.Limit {
					res.Release(ctx)
					return nil, false
				}
			}
			continue
		}

		id, ok, err := reserver.Reserve(ctx, estimatedCost, g.limits)
		if err != nil {
			// Fail open, as GetSpend does when the store is unreachable: a
			// budget store outage shouldn't stop every LLM call.
			otel.Handle(fmt.Errorf("otellix: budget reservation failed, allowing the call: %w", err))
			continue
		}
		if !ok {
			res.Release(ctx)
			return nil, false
		}
		keys := make([]string, len(g.limits))
		for i, l := range g.limits {
			keys[i] = l.Key
		}
		res.holds = append(res.holds, hold{store: reserver, id: id, keys: keys})
	}

	if len(res.holds) == 0 {
		return nil, true
	}
	return res, true
}

// Record adds actual cost to the budget store after a successful call.
func (e *BudgetEnforcer) Record(ctx context.Context, userID, projectID string, actualCost float64) {
	if userID != "" {
		e.userStore.AddSpend(ctx, userKeyPrefix+userID, actualCost)
	} else if e.config.UnattributedLimit > 0 {
		e.userStore.AddSpend(ctx, unattributedKey, actualCost)
	}
	if projectID != "" {
		e.projectStore.AddSpend(ctx, projectKeyPrefix+projectID, actualCost)
	}
}

// Remaining returns the remaining budget for a user/project (whichever is lower).
// It reads the stores with context.Background(). Use RemainingContext to pass
// the call's context, which a store may need, such as one that finds its
// connection there.
func (e *BudgetEnforcer) Remaining(userID, projectID string) float64 {
	return e.RemainingContext(context.Background(), userID, projectID)
}

// RemainingContext returns the remaining budget for a user/project, whichever
// is lower, reading the stores with ctx.
func (e *BudgetEnforcer) RemainingContext(ctx context.Context, userID, projectID string) float64 {
	remaining := float64(1<<63 - 1) // start at max

	if key, limit := e.userBudget(userID); key != "" {
		userRemaining := limit - e.userStore.GetSpend(ctx, key)
		if userRemaining < remaining {
			remaining = userRemaining
		}
	}
	if e.config.projectLimit() > 0 && projectID != "" {
		projRemaining := e.config.projectLimit() - e.projectStore.GetSpend(ctx, projectKeyPrefix+projectID)
		if projRemaining < remaining {
			remaining = projRemaining
		}
	}
	return remaining
}

// tightestBudget returns the applicable budget with the least remaining:
// the user's (or the shared unattributed one) or the project's. An empty
// key means no limit applies.
func (e *BudgetEnforcer) tightestBudget(ctx context.Context, userID, projectID string) (key string, usage, limit float64) {
	if k, l := e.userBudget(userID); k != "" {
		key, limit = k, l
		usage = e.userStore.GetSpend(ctx, k)
	}
	if l := e.config.projectLimit(); l > 0 && projectID != "" {
		k := projectKeyPrefix + projectID
		u := e.projectStore.GetSpend(ctx, k)
		if key == "" || l-u < limit-usage {
			key, usage, limit = k, u, l
		}
	}
	return key, usage, limit
}

// Status returns the current detailed budget status for a user/project.
func (e *BudgetEnforcer) Status(ctx context.Context, userID, projectID string) BudgetStatus {
	if ctx == nil {
		ctx = context.Background()
	}

	_, usage, limit := e.tightestBudget(ctx, userID, projectID)

	return BudgetStatus{
		Usage:      usage,
		Remaining:  limit - usage,
		IsExceeded: limit > 0 && usage >= limit,
		Mode:       e.config.FallbackAction,
	}
}

// BudgetError creates a BudgetExceededError describing the tightest budget.
// It reads the stores with context.Background(). Use BudgetErrorContext to
// pass the call's context, which a store may need, such as one that finds its
// connection there.
func (e *BudgetEnforcer) BudgetError(userID, projectID string) *BudgetExceededError {
	return e.BudgetErrorContext(context.Background(), userID, projectID)
}

// BudgetErrorContext creates a BudgetExceededError describing the tightest
// budget, reading the stores with ctx.
func (e *BudgetEnforcer) BudgetErrorContext(ctx context.Context, userID, projectID string) *BudgetExceededError {
	key, currentSpend, limit := e.tightestBudget(ctx, userID, projectID)

	var resetAt time.Time
	if key != "" {
		resetAt = e.storeFor(key).GetResetTime(ctx, key)
	}

	return &BudgetExceededError{
		UserID:       userID,
		ProjectID:    projectID,
		CurrentSpend: currentSpend,
		Limit:        limit,
		ResetAt:      resetAt,
	}
}

// UserSpend returns user userID's budget: what they've spent in the window,
// their limit, and when it resets. If userID is "", it returns the budget
// that calls with no user share.
func (e *BudgetEnforcer) UserSpend(ctx context.Context, userID string) BudgetSpend {
	if userID == "" {
		return e.spend(ctx, unattributedKey, BudgetSpend{Limit: e.config.UnattributedLimit})
	}
	return e.spend(ctx, userKeyPrefix+userID, BudgetSpend{UserID: userID, Limit: e.config.userLimit()})
}

// ProjectSpend returns project projectID's budget: what it has spent in the
// window, its limit, and when it resets. A projectID of "" has no budget, so
// it returns a zero BudgetSpend.
func (e *BudgetEnforcer) ProjectSpend(ctx context.Context, projectID string) BudgetSpend {
	if projectID == "" {
		return BudgetSpend{}
	}
	return e.spend(ctx, projectKeyPrefix+projectID, BudgetSpend{ProjectID: projectID, Limit: e.config.projectLimit()})
}

// spend returns budget with the spend and reset time of key, read from the
// store that holds it.
func (e *BudgetEnforcer) spend(ctx context.Context, key string, budget BudgetSpend) BudgetSpend {
	store := e.storeFor(key)
	budget.Spend = store.GetSpend(ctx, key)
	budget.ResetAt = store.GetResetTime(ctx, key)
	return budget
}

// Spenders returns every budget with spend in its window, the highest spend
// first: each user's, each project's, and the one that calls with no user
// share. Use it to report on spend, such as to list the users who have spent
// most today.
//
// The budget's stores must implement BudgetLister. Spenders reads each
// budget from its store, so with the Redis store it makes two round trips
// per budget.
func (e *BudgetEnforcer) Spenders(ctx context.Context) ([]BudgetSpend, error) {
	userKeys, err := budgetKeys(ctx, e.userStore)
	if err != nil {
		return nil, err
	}
	projectKeys := userKeys
	if e.split {
		if projectKeys, err = budgetKeys(ctx, e.projectStore); err != nil {
			return nil, err
		}
	}

	var budgets []BudgetSpend
	for _, key := range userKeys {
		if key == unattributedKey {
			budgets = append(budgets, e.UserSpend(ctx, ""))
		} else if id, ok := strings.CutPrefix(key, userKeyPrefix); ok && id != "" {
			budgets = append(budgets, e.UserSpend(ctx, id))
		}
	}
	for _, key := range projectKeys {
		if id, ok := strings.CutPrefix(key, projectKeyPrefix); ok && id != "" {
			budgets = append(budgets, e.ProjectSpend(ctx, id))
		}
	}

	budgets = slices.DeleteFunc(budgets, func(b BudgetSpend) bool { return b.Spend <= 0 })
	slices.SortFunc(budgets, func(a, b BudgetSpend) int {
		return cmp.Or(
			cmp.Compare(b.Spend, a.Spend),
			cmp.Compare(a.UserID, b.UserID),
			cmp.Compare(a.ProjectID, b.ProjectID),
		)
	})
	return budgets, nil
}

// budgetKeys returns the keys that store holds spend under, without
// repeats, or an error if store can't list them.
func budgetKeys(ctx context.Context, store BudgetStore) ([]string, error) {
	lister, ok := store.(BudgetLister)
	if !ok {
		return nil, fmt.Errorf("otellix: the budget store, a %T, can't list the budgets it holds, because it doesn't implement otellix.BudgetLister", store)
	}
	keys, err := lister.BudgetKeys(ctx)
	if err != nil {
		return nil, err
	}
	slices.Sort(keys)
	return slices.Compact(keys), nil
}
