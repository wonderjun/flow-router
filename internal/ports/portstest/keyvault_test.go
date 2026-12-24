package portstest

import (
	"context"
	"errors"
	"testing"

	"flow-router/internal/ports"
)

func TestMemKeyVault(t *testing.T) {
	ctx := context.Background()
	v := &MemKeyVault{}
	if _, err := v.Get(ctx, "k"); !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatalf("missing Get = %v", err)
	}
	if err := v.Put(ctx, "k", "s1"); err != nil {
		t.Fatal(err)
	}
	if got, err := v.Get(ctx, "k"); err != nil || got != "s1" {
		t.Fatalf("Get = %q, %v", got, err)
	}
	if err := v.Delete(ctx, "k"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get(ctx, "k"); !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatalf("deleted Get = %v", err)
	}
}
