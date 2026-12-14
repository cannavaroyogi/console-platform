// Package kv provides a small cache / counter abstraction backed by Redis
// (shared between replicas) or, when REDIS_URL is unset, process memory.
package kv

import (
	"context"
	"sync"
	"time"

	"github.com/redis/go-redis/v9"
)

type KV interface {
	// Incr increments key and sets its TTL on first use; returns the new value.
	Incr(ctx context.Context, key string, ttl time.Duration) (int64, error)
	Get(ctx context.Context, key string) ([]byte, bool, error)
	Set(ctx context.Context, key string, val []byte, ttl time.Duration) error
	Del(ctx context.Context, key string) error
	Ping(ctx context.Context) error
	Name() string
}

// ---- Redis ----

type Redis struct{ c *redis.Client }

func NewRedis(url string) (*Redis, error) {
	opt, err := redis.ParseURL(url)
	if err != nil {
		return nil, err
	}
	return &Redis{c: redis.NewClient(opt)}, nil
}

func (r *Redis) Name() string { return "redis" }

func (r *Redis) Incr(ctx context.Context, key string, ttl time.Duration) (int64, error) {
	p := r.c.TxPipeline()
	incr := p.Incr(ctx, key)
	p.ExpireNX(ctx, key, ttl)
	if _, err := p.Exec(ctx); err != nil {
		return 0, err
	}
	return incr.Val(), nil
}

func (r *Redis) Get(ctx context.Context, key string) ([]byte, bool, error) {
	b, err := r.c.Get(ctx, key).Bytes()
	if err == redis.Nil {
		return nil, false, nil
	}
	return b, err == nil, err
}

func (r *Redis) Set(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	return r.c.Set(ctx, key, val, ttl).Err()
}

func (r *Redis) Del(ctx context.Context, key string) error { return r.c.Del(ctx, key).Err() }
func (r *Redis) Ping(ctx context.Context) error            { return r.c.Ping(ctx).Err() }

// ---- Memory ----

type item struct {
	val []byte
	n   int64
	exp time.Time
}

type Memory struct {
	mu sync.Mutex
	m  map[string]*item
}

func NewMemory() *Memory {
	m := &Memory{m: map[string]*item{}}
	go func() {
		for range time.Tick(time.Minute) {
			now := time.Now()
			m.mu.Lock()
			for k, v := range m.m {
				if now.After(v.exp) {
					delete(m.m, k)
				}
			}
			m.mu.Unlock()
		}
	}()
	return m
}

func (m *Memory) Name() string { return "memory" }

func (m *Memory) live(key string) *item {
	it, ok := m.m[key]
	if !ok || time.Now().After(it.exp) {
		return nil
	}
	return it
}

func (m *Memory) Incr(_ context.Context, key string, ttl time.Duration) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	it := m.live(key)
	if it == nil {
		it = &item{exp: time.Now().Add(ttl)}
		m.m[key] = it
	}
	it.n++
	return it.n, nil
}

func (m *Memory) Get(_ context.Context, key string) ([]byte, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if it := m.live(key); it != nil {
		return it.val, true, nil
	}
	return nil, false, nil
}

func (m *Memory) Set(_ context.Context, key string, val []byte, ttl time.Duration) error {
	m.mu.Lock()
	m.m[key] = &item{val: val, exp: time.Now().Add(ttl)}
	m.mu.Unlock()
	return nil
}

func (m *Memory) Del(_ context.Context, key string) error {
	m.mu.Lock()
	delete(m.m, key)
	m.mu.Unlock()
	return nil
}

func (m *Memory) Ping(context.Context) error { return nil }
