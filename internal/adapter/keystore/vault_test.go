package keystore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo"

	"flow-router/internal/ports"
)

const testVaultKey = "flow-router.test-origin.apikeys.v1"

func TestNewVaultForNamespaceValidation(t *testing.T) {
	backend := &fakeSecrets{}
	maxNamespace := maxSecretKeySize - len("flow-router."+apiKeysKeySuffix)
	for _, tc := range []struct {
		name      string
		secrets   Secrets
		namespace string
	}{
		{"nil-backend", nil, "origin"},
		{"empty-namespace", backend, ""},
		{"nul-namespace", backend, "bad\x00namespace"},
		{"long-namespace", backend, strings.Repeat("n", maxNamespace+1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := NewVaultForNamespace(tc.secrets, tc.namespace)
			if v == nil {
				t.Fatal("constructor returned nil")
			}
			ctx := context.Background()
			if _, err := v.Get(ctx, "key-1"); err == nil {
				t.Fatal("Get accepted invalid vault config")
			}
			if err := v.Put(ctx, "key-1", "secret"); err == nil {
				t.Fatal("Put accepted invalid vault config")
			}
			if err := v.Delete(ctx, "key-1"); err == nil {
				t.Fatal("Delete accepted invalid vault config")
			}
		})
	}
	if backend.callCount() != 0 {
		t.Fatal("invalid namespace reached backend")
	}
	maxVault := NewVaultForNamespace(backend, strings.Repeat("n", maxNamespace))
	if err := maxVault.Put(context.Background(), "key-1", "secret"); err != nil {
		t.Fatalf("maximum namespace rejected: %v", err)
	}
}

func TestVaultRoundTripDeleteAndNamespaces(t *testing.T) {
	ctx := context.Background()
	backend := &fakeSecrets{}
	v, errVault := NewVaultForNamespace(backend, "test-origin"), NewVaultForNamespace(backend, "other-origin")
	if err := v.Put(ctx, "key-1", "fk-secret-one"); err != nil {
		t.Fatal(err)
	}
	if err := v.Put(ctx, "key-2", "fk-secret-two"); err != nil {
		t.Fatal(err)
	}
	if backend.lastKey != testVaultKey {
		t.Fatalf("secret key = %q, want %q", backend.lastKey, testVaultKey)
	}
	var stored map[string]string
	if err := json.Unmarshal(backend.data[testVaultKey], &stored); err != nil || len(stored) != 2 || stored["key-1"] != "fk-secret-one" {
		t.Fatalf("stored JSON = %s, err = %v", backend.data[testVaultKey], err)
	}
	if _, err := errVault.Get(ctx, "key-1"); !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatalf("cross-namespace read = %v", err)
	}
	if got, err := v.Get(ctx, "key-2"); err != nil || got != "fk-secret-two" {
		t.Fatalf("Get key-2 = %q, %v", got, err)
	}
	if err := v.Put(ctx, "key-1", "fk-secret-one-rotated"); err != nil {
		t.Fatal(err)
	}
	if got, err := v.Get(ctx, "key-1"); err != nil || got != "fk-secret-one-rotated" {
		t.Fatalf("Get overwritten = %q, %v", got, err)
	}
	if err := v.Delete(ctx, "key-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get(ctx, "key-1"); !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatalf("deleted Get = %v", err)
	}
	if err := v.Delete(ctx, "key-1"); err != nil {
		t.Fatalf("idempotent Delete = %v", err)
	}
	if err := v.Delete(ctx, "key-2"); err != nil {
		t.Fatal(err)
	}
	if _, err := v.Get(ctx, "key-2"); !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatalf("empty map Get = %v", err)
	}
	if got, err := v.Get(ctx, "never-stored"); err == nil || got != "" || !errors.Is(err, ports.ErrNoKeySecret) {
		t.Fatalf("missing Get = %q, %v", got, err)
	}
}

func TestVaultLimitsAndValidation(t *testing.T) {
	ctx := context.Background()
	backend := &fakeSecrets{}
	v := NewVaultForNamespace(backend, "test-origin")

	for _, keyID := range []string{"", "bad\x00id"} {
		if err := v.Put(ctx, keyID, "secret"); !errors.Is(err, errInvalidKeyID) {
			t.Fatalf("Put keyID %q = %v", keyID, err)
		}
		if _, err := v.Get(ctx, keyID); !errors.Is(err, errInvalidKeyID) {
			t.Fatalf("Get keyID %q = %v", keyID, err)
		}
		if err := v.Delete(ctx, keyID); !errors.Is(err, errInvalidKeyID) {
			t.Fatalf("Delete keyID %q = %v", keyID, err)
		}
	}
	for _, secret := range []string{"", strings.Repeat("s", mygo.MaxSecretSize+1)} {
		if err := v.Put(ctx, "key-x", secret); !errors.Is(err, errInvalidKeySecret) {
			t.Fatalf("Put invalid secret length %d = %v", len(secret), err)
		}
	}
	if backend.callCount() != 0 {
		t.Fatal("invalid Put/Get/Delete reached backend")
	}
	boundary := strings.Repeat("s", mygo.MaxSecretSize)
	if err := v.Put(ctx, "max-secret", boundary); err != nil {
		t.Fatalf("MaxSecretSize secret rejected: %v", err)
	}
	if got, err := v.Get(ctx, "max-secret"); err != nil || got != boundary {
		t.Fatal("MaxSecretSize secret roundtrip failed")
	}
	if err := v.Delete(ctx, "max-secret"); err != nil {
		t.Fatal(err)
	}

	for i := 0; i < maxVaultEntries; i++ {
		if err := v.Put(ctx, fmt.Sprintf("key-%d", i), "secret"); err != nil {
			t.Fatalf("Put entry %d: %v", i, err)
		}
	}
	if err := v.Put(ctx, "key-overflow", "secret"); !errors.Is(err, errKeyVaultFull) {
		t.Fatalf("65th entry = %v", err)
	}
	if err := v.Put(ctx, "key-0", "updated-at-cap"); err != nil {
		t.Fatalf("overwrite at capacity rejected: %v", err)
	}
	if got, err := v.Get(ctx, "key-0"); err != nil || got != "updated-at-cap" {
		t.Fatalf("Get updated at capacity = %q, %v", got, err)
	}
	if err := v.Delete(ctx, "key-1"); err != nil {
		t.Fatal(err)
	}
	if err := v.Put(ctx, "key-after-free", "secret"); err != nil {
		t.Fatalf("Put after freeing slot: %v", err)
	}
}

func TestVaultMalformedDataErrorsWithoutOverwriteOrEcho(t *testing.T) {
	secret := "sensitive-stored-plaintext"
	oversized := strings.Repeat("x", mygo.MaxSecretSize+1)
	tooMany := make(map[string]string, maxVaultEntries+1)
	for i := 0; i <= maxVaultEntries; i++ {
		tooMany[fmt.Sprintf("k%d", i)] = "v"
	}
	tooManyJSON, err := json.Marshal(tooMany)
	if err != nil {
		t.Fatal(err)
	}
	cases := [][]byte{
		[]byte(`not-json ` + secret),
		[]byte(`null`),
		[]byte(`[]`),
		[]byte(`{} {}`),
		[]byte(`{"k":7}`),
		[]byte(`{"":"` + secret + `"}`),
		[]byte(`{"k":""}`),
		[]byte(`{"k":"` + secret + `","k":"dup"}`),
		[]byte(`{"k":"` + oversized + `"}`),
		tooManyJSON,
	}
	for i, data := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			backend := &fakeSecrets{data: map[string][]byte{testVaultKey: append([]byte(nil), data...)}}
			v := NewVaultForNamespace(backend, "test-origin")
			ctx := context.Background()
			if _, err := v.Get(ctx, "k"); err == nil || errors.Is(err, ports.ErrNoKeySecret) {
				t.Fatalf("malformed Get = %v", err)
			} else if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), string(data)) {
				t.Fatalf("Get error echoed stored input: %v", err)
			}
			if err := v.Put(ctx, "new", "new-secret"); err == nil {
				t.Fatal("Put overwrote malformed vault")
			}
			if err := v.Delete(ctx, "k"); err == nil {
				t.Fatal("Delete succeeded on malformed vault")
			}
			if got := string(backend.data[testVaultKey]); got != string(data) {
				t.Fatal("malformed vault data was modified")
			}
		})
	}
}

func TestVaultBackendErrorsSanitizedAndContextRespected(t *testing.T) {
	secret := "do-not-leak-this-secret"
	backend := &fakeSecrets{
		getErr: errors.New("backend read failed: " + secret),
		setErr: errors.New("backend write failed: " + secret),
	}
	v := NewVaultForNamespace(backend, "test-origin")
	ctx := context.Background()
	checks := []func() error{
		func() error { _, err := v.Get(ctx, "k"); return err },
		func() error { return v.Put(ctx, "k", secret) },
		func() error { return v.Delete(ctx, "k") },
	}
	backend.setErr = nil
	for _, check := range checks {
		if err := check(); !errors.Is(err, errStorageFailure) || strings.Contains(err.Error(), secret) {
			t.Fatalf("unsafe backend error: %v", err)
		}
	}
	backend.getErr = nil
	backend.setErr = errors.New("write failed: " + secret)
	if err := v.Put(ctx, "k", secret); !errors.Is(err, errStorageFailure) || strings.Contains(err.Error(), secret) {
		t.Fatalf("unsafe Put write error: %v", err)
	}
	backend.data = map[string][]byte{testVaultKey: []byte(`{"k":"existing"}`)}
	if err := v.Delete(ctx, "k"); !errors.Is(err, errStorageFailure) || strings.Contains(err.Error(), secret) {
		t.Fatalf("unsafe Delete write error: %v", err)
	}

	backend.setErr = nil
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	before := backend.callCount()
	if _, err := v.Get(canceled, "k"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Get = %v", err)
	}
	if err := v.Put(canceled, "k", "s"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Put = %v", err)
	}
	if err := v.Delete(canceled, "k"); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled Delete = %v", err)
	}
	if err := v.Put(nil, "k", "s"); err == nil {
		t.Fatal("nil context accepted")
	}
	if backend.callCount() != before {
		t.Fatal("canceled/nil context reached backend")
	}
}

func TestVaultConcurrentReadWrite(t *testing.T) {
	backend := &fakeSecrets{}
	v := NewVaultForNamespace(backend, "test-origin")
	ctx := context.Background()
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			key := fmt.Sprintf("key-%d", i%maxVaultEntries)
			for j := 0; j < 10; j++ {
				if err := v.Put(ctx, key, fmt.Sprintf("secret-%d-%d", i, j)); err != nil {
					t.Error(err)
				}
				if _, err := v.Get(ctx, key); err != nil {
					t.Error(err)
				}
				if j%3 == 0 {
					if err := v.Delete(ctx, key); err != nil {
						t.Error(err)
					}
				}
			}
		}(i)
	}
	wg.Wait()
}
