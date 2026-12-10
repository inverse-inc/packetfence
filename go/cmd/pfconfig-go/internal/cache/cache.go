// Package cache implement a simple but very efficient sharded cache in memory.
// It is a general purpose cache that delivers great performance on both read and write at scale.
package cache

import (
	"context"
	"math/bits"
	"sync"
	"time"
)

type CacheItem[V any] struct {
	Value      V
	InsertedAt time.Time
}

type shard[K comparable, V any] struct {
	items map[K]CacheItem[V]
	sync.RWMutex
}

type (
	HashFunc[K comparable]            func(key K) uint64
	ShardedCache[K comparable, V any] struct {
		stopCh    chan struct{}
		hashFunc  HashFunc[K]
		shards    []*shard[K, V]
		stopOnce  sync.Once
		numShards uint32
	}
)

func HashString(key string) uint64 {
	h := uint64(14695981039346656037) // FNV-1a
	for i := 0; i < len(key); i++ {
		h = (h ^ uint64(key[i])) * 1099511628211
	}
	return h
}

func nextPowerOfTwo(v uint32) uint32 {
	if v == 0 {
		return 1
	}
	return 1 << bits.Len32(v-1)
}

func NewShardedCache[K comparable, V any](numShards int, hashFunc HashFunc[K]) *ShardedCache[K, V] {
	if numShards <= 0 {
		numShards = 1
	} else if numShards > 256 { // above 256 is not worth it
		numShards = 256
	} else { // use only power of 2
		numShards = int(nextPowerOfTwo(uint32(numShards)))
	}
	cache := &ShardedCache[K, V]{
		shards:    make([]*shard[K, V], numShards),
		numShards: uint32(numShards),
		stopCh:    make(chan struct{}),
		hashFunc:  hashFunc,
	}
	for i := 0; i < numShards; i++ {
		s := &shard[K, V]{
			items: make(map[K]CacheItem[V], 32),
		}
		cache.shards[i] = s
	}
	return cache
}

func (c *ShardedCache[K, V]) getShardIndex(key K) uint64 {
	return c.hashFunc(key) & uint64(c.numShards-1)
}

func (c *ShardedCache[K, V]) Set(ctx context.Context, key K, value V) error {
	s := c.shards[c.getShardIndex(key)]
	s.Lock()
	defer s.Unlock()
	s.items[key] = CacheItem[V]{Value: value, InsertedAt: time.Now()}
	return nil
}

func (c *ShardedCache[K, V]) SetWithTime(ctx context.Context, key K, value V, insertedAt time.Time) error {
	s := c.shards[c.getShardIndex(key)]
	s.Lock()
	defer s.Unlock()
	s.items[key] = CacheItem[V]{Value: value, InsertedAt: insertedAt}
	return nil
}

func (c *ShardedCache[K, V]) Delete(ctx context.Context, key K) error {
	s := c.shards[c.getShardIndex(key)]
	s.Lock()
	defer s.Unlock()
	delete(s.items, key)
	return nil
}

func (c *ShardedCache[K, V]) Get(key K) (CacheItem[V], bool) {
	s := c.shards[c.getShardIndex(key)]
	s.RLock()
	defer s.RUnlock()
	var zero CacheItem[V]
	item, exists := s.items[key]
	if !exists {
		return zero, false
	}
	return item, true
}

func (c *ShardedCache[K, V]) Reset() {
	var wg sync.WaitGroup
	defer wg.Wait()
	for _, s := range c.shards {
		wg.Go(func() {
			s.Lock()
			defer s.Unlock()
			clear(s.items)
		})
	}
}

func (c *ShardedCache[K, V]) Close() {
	c.stopOnce.Do(func() {
		close(c.stopCh)
	})
}
