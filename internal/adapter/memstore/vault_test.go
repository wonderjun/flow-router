package memstore

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"

	"flow-router/internal/ports"
)

func TestVaultRoundTripAndMissing(t *testing.T) {
	ctx := context.Background()
	var v Vault
	if _, err := v.Get(ctx, "missing"); !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatalf("missing Get = %v", err)
	}
	if err := v.Put(ctx, "key-1", "fk-first"); err != nil {
		t.Fatal(err)
	}
	if got, err := v.Get(ctx, "key-1"); err != nil || got != "fk-first" {
		t.Fatalf("Get = %q, %v", got, err)
	}
	if err := v.Put(ctx, "key-1", "fk-second"); err != nil {
		t.Fatal(err)
	}
	if got, err := v.Get(ctx, "key-1"); err != nil || got != "fk-second" {
		t.Fatalf("Get overwritten = %q, %v", got, err)
	}
	if err := v.Delete(ctx, "key-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get(ctx, "key-1"); !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatalf("deleted Get = %v", err)
	}
	if err := v.Delete(ctx, "key-1"); err != nil {
		t.Fatalf("Delete missing = %v", err)
	}
}

func TestVaultConcurrentAccess(t *testing.T) {
	v := &Vault{}
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", i)
			for j := 0; j < 20; j++ {
				if err := v.Put(ctx, key, fmt.Sprintf("s-%d-%d", i, j)); err != nil {
					t.Error(err)
				}
				if _, err := v.Get(ctx, key); err != nil {
					t.Error(err)
				}
			}
			if err := v.Delete(ctx, key); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	for i := 0; i < 16; i++ {
		if _, err := v.Get(ctx, fmt.Sprintf("key-%d", i)); !errors.Is(err, ports.ErrNoKeySecret) {
			t.Fatalf("key-%d still present after concurrent Delete: %v", i, err)
		}
	}
}
