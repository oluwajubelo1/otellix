package laravelgo

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.laravel.com/redis"
	"go.opentelemetry.io/otel"

	"github.com/oluwajubelo1/otellix"
	otellixredis "github.com/oluwajubelo1/otellix/stores/redis"
)

// errNoApplication is the error of a Redis budget store asked for spend
// with a context that doesn't carry the application.
var errNoApplication = errors.New("otellix: the Redis budget store needs the context of a Laravel request, job or command, such as one from otellixlaravel.Context, to find the application's Redis connection")

// redisStore keeps spend in one of the application's Redis connections, in
// Otellix's Redis budget store.
//
// A package can't reach the application's Redis connections while it
// registers, so redisStore finds the connection's client in the context of
// each call, and keeps an Otellix store for each client it finds. A
// connection's client stays the same unless the application replaces the
// connection.
type redisStore struct {
	connection string
	prefix     string
	window     otellix.BudgetWindow

	// stores maps each client to its Otellix store.
	stores sync.Map
}

// store returns the Otellix store for the connection's client in ctx's
// application.
func (s *redisStore) store(ctx context.Context) (*otellixredis.RedisBudgetStore, error) {
	client, err := s.client(ctx)
	if err != nil {
		return nil, err
	}
	if store, ok := s.stores.Load(client); ok {
		return store.(*otellixredis.RedisBudgetStore), nil
	}
	store, _ := s.stores.LoadOrStore(client, otellixredis.NewUniversalRedisBudgetStore(client, s.prefix, s.window))

	return store.(*otellixredis.RedisBudgetStore), nil
}

// client returns the client for the connection in ctx's application. With a
// context that doesn't carry the application, such as context.Background,
// redis.From panics. That's an error here, which budgets treat as they treat
// a Redis server they can't reach: they let the call run and report it.
func (s *redisStore) client(ctx context.Context) (client redis.Client, err error) {
	defer func() {
		if recover() != nil {
			client, err = nil, errNoApplication
		}
	}()

	return redis.From(ctx).Client(s.connection)
}

// GetSpend returns the spend under key, or 0 if the store can't be reached.
func (s *redisStore) GetSpend(ctx context.Context, key string) float64 {
	store, err := s.store(ctx)
	if err != nil {
		otel.Handle(err)
		return 0
	}

	return store.GetSpend(ctx, key)
}

// AddSpend records amount under key.
func (s *redisStore) AddSpend(ctx context.Context, key string, amount float64) {
	store, err := s.store(ctx)
	if err != nil {
		otel.Handle(err)
		return
	}
	store.AddSpend(ctx, key, amount)
}

// GetResetTime returns when spend under key next drops.
func (s *redisStore) GetResetTime(ctx context.Context, key string) time.Time {
	store, err := s.store(ctx)
	if err != nil {
		otel.Handle(err)
		return s.window.ResetAt(time.Now(), time.Time{})
	}

	return store.GetResetTime(ctx, key)
}

// Reserve holds amount against every key in limits if each has room for it.
func (s *redisStore) Reserve(ctx context.Context, amount float64, limits []otellix.BudgetLimit) (string, bool, error) {
	store, err := s.store(ctx)
	if err != nil {
		return "", false, err
	}

	return store.Reserve(ctx, amount, limits)
}

// Release drops the hold id from keys.
func (s *redisStore) Release(ctx context.Context, id string, keys []string) {
	store, err := s.store(ctx)
	if err != nil {
		otel.Handle(err)
		return
	}
	store.Release(ctx, id, keys)
}

// BudgetKeys returns the keys that hold spend.
func (s *redisStore) BudgetKeys(ctx context.Context) ([]string, error) {
	store, err := s.store(ctx)
	if err != nil {
		return nil, err
	}

	return store.BudgetKeys(ctx)
}

// ping checks that the store's Redis connection can be reached. GetSpend
// returns 0 when it can't, which a report would show as nothing spent.
func (s *redisStore) ping(ctx context.Context) error {
	client, err := s.client(ctx)
	if err != nil {
		return err
	}

	return client.Ping(ctx).Err()
}

var (
	_ otellix.BudgetStore    = (*redisStore)(nil)
	_ otellix.BudgetReserver = (*redisStore)(nil)
	_ otellix.BudgetLister   = (*redisStore)(nil)
)
