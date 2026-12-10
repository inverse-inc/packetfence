package cache

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestNextPowerOfTwo(t *testing.T) {
	for in, want := range map[uint32]uint32{0: 1, 1: 1, 2: 2, 3: 4, 4: 4, 5: 8, 33: 64, 128: 128, 129: 256} {
		if got := nextPowerOfTwo(in); got != want {
			t.Errorf("nextPowerOfTwo(%d)=%d want %d", in, got, want)
		}
	}
}

func TestNumShards(t *testing.T) {
	for in, want := range map[int]uint32{-5: 1, 0: 1, 1: 1, 3: 4, 64: 64, 100: 128, 256: 256, 1000: 256} {
		c := NewShardedCache[string, int](in, HashString)
		if c.numShards != want || uint32(len(c.shards)) != want {
			t.Errorf("shards(%d)=%d want %d", in, c.numShards, want)
		}
	}
}

func TestHashStringDeterministic(t *testing.T) {
	if HashString("abc") != HashString("abc") {
		t.Fatal("hash not deterministic")
	}
	if HashString("abc") == HashString("abd") {
		t.Fatal("unexpected collision")
	}
	if HashString("") != 14695981039346656037 {
		t.Fatal("empty string must be FNV offset basis")
	}
}

func TestSetGetDelete(t *testing.T) {
	ctx := context.Background()
	c := NewShardedCache[string, string](8, HashString)
	if _, ok := c.Get("k"); ok {
		t.Fatal("empty cache returned an item")
	}
	before := time.Now()
	if err := c.Set(ctx, "k", "v"); err != nil {
		t.Fatal(err)
	}
	it, ok := c.Get("k")
	if !ok || it.Value != "v" {
		t.Fatalf("got %v %v", it, ok)
	}
	if it.InsertedAt.Before(before) {
		t.Error("InsertedAt not set to now")
	}
	_ = c.Set(ctx, "k", "v2")
	if it, _ := c.Get("k"); it.Value != "v2" {
		t.Error("overwrite failed")
	}
	_ = c.Delete(ctx, "k")
	if _, ok := c.Get("k"); ok {
		t.Error("delete failed")
	}
	if err := c.Delete(ctx, "missing"); err != nil {
		t.Error("deleting a missing key must not fail")
	}
}

func TestSetWithTime(t *testing.T) {
	c := NewShardedCache[string, int](4, HashString)
	ts := time.Date(2020, 1, 2, 3, 4, 5, 0, time.UTC)
	_ = c.SetWithTime(context.Background(), "a", 1, ts)
	it, ok := c.Get("a")
	if !ok || !it.InsertedAt.Equal(ts) {
		t.Fatalf("got %v", it)
	}
}

func TestResetAndClose(t *testing.T) {
	ctx := context.Background()
	c := NewShardedCache[string, int](16, HashString)
	for i := 0; i < 200; i++ {
		_ = c.Set(ctx, fmt.Sprint(i), i)
	}
	c.Reset()
	for i := 0; i < 200; i++ {
		if _, ok := c.Get(fmt.Sprint(i)); ok {
			t.Fatalf("key %d survived Reset", i)
		}
	}
	c.Close()
	c.Close() // idempotent
}

func TestIntKeyCustomHash(t *testing.T) {
	c := NewShardedCache[int, string](4, func(k int) uint64 { return uint64(k) })
	_ = c.Set(context.Background(), 7, "x")
	if it, ok := c.Get(7); !ok || it.Value != "x" {
		t.Fatal("int key failed")
	}
}

func TestConcurrent(t *testing.T) {
	ctx := context.Background()
	c := NewShardedCache[string, int](32, HashString)
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 500; i++ {
				k := fmt.Sprint(i % 50)
				_ = c.Set(ctx, k, i)
				c.Get(k)
				if i%10 == 0 {
					_ = c.Delete(ctx, k)
				}
			}
		}()
	}
	wg.Wait()
}
