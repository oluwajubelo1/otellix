package laravelgo_test

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	goredis "github.com/redis/go-redis/v9"
	laravel "go.laravel.com"
	"go.laravel.com/auth"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/redis"
	"go.opentelemetry.io/otel"

	"github.com/oluwajubelo1/otellix"
	otellixlaravel "github.com/oluwajubelo1/otellix/integrations/laravelgo"
	"github.com/oluwajubelo1/otellix/providers"
)

func TestServersSharingARedisConnectionShareTheBudget(t *testing.T) {
	prefix := newPrefix()
	env := laraveltest.Env(map[string]string{
		"OTELLIX_USER_LIMIT":   limit,
		"OTELLIX_BUDGET_STORE": "redis",
		"OTELLIX_REDIS_PREFIX": prefix,
	})
	// Two applications with the same settings stand for two servers.
	first := newApp(t, laravel.Options{}, nil, env)
	second := newApp(t, laravel.Options{}, nil, env)
	useRedis(t, first, "default", prefix)
	errs := captureErrors(t)

	first.as(1).Get("/user/call").AssertOK().AssertSee("called")
	// User 1 spent their budget on the first server, so the second refuses
	// them, and still serves user 2.
	second.as(1).Get("/user/call").AssertOK().AssertSee(`over budget for user "1"`)
	second.as(2).Get("/user/call").AssertOK().AssertSee("called")

	// The second server's refusal reports what user 1 spent on the first.
	_, err := otellixlaravel.Trace(auth.WithUser(second.Context(), &user{ID: 1}), second.llm, providers.CallParams{Model: "gpt-4o"})
	var exceeded *otellix.BudgetExceededError
	if !errors.As(err, &exceeded) {
		t.Fatalf("user 1's job on the second server was %s, want over budget", outcome(err))
	}
	if cost := otellix.CalculateCost("openai", "gpt-4o", expensive); exceeded.CurrentSpend < cost*0.999 || exceeded.CurrentSpend > cost*1.001 {
		t.Errorf("the refusal reports $%.4f spent, want the $%.4f of user 1's call", exceeded.CurrentSpend, cost)
	}
	if got := errs(); len(got) != 0 {
		t.Errorf("the OpenTelemetry error handler got %q, want nothing", got)
	}
}

func TestEachApplicationKeepsItsOwnBudgetInRedis(t *testing.T) {
	id := strings.ToLower(rand.Text()[:10])
	env := func(name string) laraveltest.Option {
		return laraveltest.Env(map[string]string{
			"APP_NAME":             name + " " + id,
			"OTELLIX_USER_LIMIT":   limit,
			"OTELLIX_BUDGET_STORE": "redis",
		})
	}
	shop := newApp(t, laravel.Options{}, nil, env("Shop"))
	blog := newApp(t, laravel.Options{}, nil, env("Blog"))
	useRedis(t, shop, "default", "shop_"+id+"_otellix_budget")
	useRedis(t, blog, "default", "blog_"+id+"_otellix_budget")

	shop.as(1).Get("/user/call").AssertOK().AssertSee("called")
	blog.as(1).Get("/user/call").AssertOK().AssertSee("called")
	shop.as(1).Get("/user/call").AssertOK().AssertSee(`over budget for user "1"`)

	// The keys start with the application's name, as Laravel's cache keys do.
	key := "shop_" + id + "_otellix_budget:user:1"
	if n, err := redis.Default(shop.Context()).Exists(shop.Context(), key).Result(); err != nil || n != 1 {
		t.Errorf("found %d keys named %s (err %v), want 1", n, key, err)
	}
}

func TestCallsWhoseContextLacksTheApplicationRunAndAreReported(t *testing.T) {
	a := newApp(t, laravel.Options{}, nil, laraveltest.Env(map[string]string{
		"OTELLIX_UNATTRIBUTED_LIMIT": limit,
		"OTELLIX_BUDGET_STORE":       "redis",
		"OTELLIX_REDIS_PREFIX":       newPrefix(),
	}))
	errs := captureErrors(t)

	// A context that doesn't carry the application, such as a goroutine's
	// context.Background, can't reach its Redis connections. Budgets treat
	// that as they treat a Redis server that's down: the calls run.
	for range 2 {
		_, err := otellixlaravel.From(a.Context()).Trace(context.Background(), a.llm, providers.CallParams{Model: "gpt-4o"})
		if got := outcome(err); got != "called" {
			t.Fatalf("a call whose context lacks the application was %s, want called", got)
		}
	}
	if got := errs(); !slices.ContainsFunc(got, func(err string) bool {
		return strings.Contains(err, "needs the context of a Laravel request, job or command")
	}) {
		t.Errorf("the OpenTelemetry error handler got %q, want an error saying the store needs the application's context", got)
	}
}

func TestBudgetsInARedisClusterHoldEachCallAgainstEveryLimit(t *testing.T) {
	prefix := newPrefix()
	a := newApp(t, laravel.Options{Config: clusterConfig(t)}, func(cfg *otellixlaravel.Config) {
		cfg.Project = teamOf
	}, laraveltest.Env(map[string]string{
		"OTELLIX_USER_LIMIT":       limit,
		"OTELLIX_PROJECT_LIMIT":    limit,
		"OTELLIX_BUDGET_STORE":     "redis",
		"OTELLIX_REDIS_CONNECTION": "budgets",
		"OTELLIX_REDIS_PREFIX":     prefix,
	}))
	// In a cluster, the store puts the prefix in a hash tag.
	useRedis(t, a, "budgets", "{"+prefix+"}")
	errs := captureErrors(t)

	// Each call is held against its user's and its project's budget at once.
	// If the cluster refused that, the calls would all run.
	a.as(1).Get("/user/call").AssertOK().AssertSee("called")
	a.as(2).Get("/user/call").AssertOK().AssertSee(`over budget for user "2" project "a"`)
	a.as(3).Get("/user/call").AssertOK().AssertSee("called")
	if got := errs(); len(got) != 0 {
		t.Errorf("the OpenTelemetry error handler got %q, want nothing", got)
	}
}

// clusterConfig returns the tests' configuration with a Redis connection
// named budgets to the Redis Cluster whose nodes
// OTELLIX_TEST_REDIS_CLUSTER_ADDRS lists, such as
// localhost:7101,localhost:7102. It skips the test if that isn't set.
func clusterConfig(t *testing.T) *config.Config {
	t.Helper()
	addrs := os.Getenv("OTELLIX_TEST_REDIS_CLUSTER_ADDRS")
	if addrs == "" {
		t.Skip("OTELLIX_TEST_REDIS_CLUSTER_ADDRS isn't set")
	}
	cfg := laraveltest.Config()
	var nodes []string
	for addr := range strings.SplitSeq(addrs, ",") {
		nodes = append(nodes, "redis://"+addr)
	}
	cfg.Redis.Connections["budgets"] = config.RedisConnection{Cluster: nodes}

	return cfg
}

// newPrefix returns a Redis key prefix that no other test uses.
func newPrefix() string {
	return "otellix_test_" + strings.ToLower(rand.Text()[:10])
}

// useRedis skips the test if a's Redis connection can't be reached, or fails
// it in CI, whose workflow runs a Redis server. When the test ends, it deletes
// the keys under prefix.
func useRedis(t *testing.T, a *app, connection, prefix string) {
	t.Helper()
	client := redis.Connection(a.Context(), connection)
	ctx, cancel := context.WithTimeout(a.Context(), 2*time.Second)
	defer cancel()
	if err := client.Ping(ctx).Err(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("CI runs a Redis server, but the %s connection can't reach it: %v", connection, err)
		}
		t.Skipf("the %s Redis connection can't be reached: %v", connection, err)
	}
	// The application's context ends before cleanups run.
	t.Cleanup(func() {
		if err := forget(context.Background(), client, prefix); err != nil {
			t.Errorf("deleting the keys under %s: %v", prefix, err)
		}
	})
}

// forget deletes the keys under prefix from client, one server or a cluster.
func forget(ctx context.Context, client redis.Client, prefix string) error {
	forgetOn := func(ctx context.Context, node *goredis.Client) error {
		keys, err := node.Keys(ctx, prefix+":*").Result()
		if err != nil {
			return err
		}
		for _, key := range keys {
			if err := node.Del(ctx, key).Err(); err != nil {
				return err
			}
		}
		return nil
	}
	switch client := client.(type) {
	case *goredis.ClusterClient:
		return client.ForEachMaster(ctx, forgetOn)
	case *goredis.Client:
		return forgetOn(ctx, client)
	}
	return fmt.Errorf("can't list the keys of a %T", client)
}

// captureErrors collects the errors reported through the OpenTelemetry error
// handler for the rest of the test.
func captureErrors(t *testing.T) func() []string {
	t.Helper()
	var mu sync.Mutex
	var errs []string
	previous := otel.GetErrorHandler()
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) {
		mu.Lock()
		defer mu.Unlock()
		errs = append(errs, err.Error())
	}))
	t.Cleanup(func() { otel.SetErrorHandler(previous) })

	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(errs)
	}
}
