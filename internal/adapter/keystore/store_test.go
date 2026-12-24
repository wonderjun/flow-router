package keystore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo"

	"flow-router/internal/ports"
)

const testSessionKey = "flow-router.test-origin.session.v1"

type fakeSecrets struct {
	mu        sync.Mutex
	data      map[string][]byte
	getErr    error
	setErr    error
	deleteErr error
	calls     int
	lastKey   string
}

func (f *fakeSecrets) Get(key string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastKey = key
	if f.getErr != nil {
		return nil, f.getErr
	}
	data, ok := f.data[key]
	if !ok {
		return nil, mygo.ErrSecretNotFound
	}
	return append([]byte(nil), data...), nil
}

func (f *fakeSecrets) Set(key string, value []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastKey = key
	if f.setErr != nil {
		return f.setErr
	}
	if f.data == nil {
		f.data = make(map[string][]byte)
	}
	f.data[key] = append([]byte(nil), value...)
	return nil
}

func (f *fakeSecrets) Delete(key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.lastKey = key
	if f.deleteErr != nil {
		return f.deleteErr
	}
	if _, ok := f.data[key]; !ok {
		return mygo.ErrSecretNotFound
	}
	delete(f.data, key)
	return nil
}

func (f *fakeSecrets) callCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// 编译期确认真实 mygo.SecretsModule 能满足接口；测试不调用它。
var _ Secrets = mygo.SecretsModule{}

func TestNewForNamespaceValidation(t *testing.T) {
	if _, err := NewForNamespace(nil, "origin"); !errors.Is(err, errNoSecrets) {
		t.Fatalf("nil backend = %v", err)
	}
	backend := &fakeSecrets{}
	maxNamespace := maxSecretKeySize - len("flow-router."+sessionKeySuffix)
	for _, namespace := range []string{"", "bad\x00namespace", strings.Repeat("n", maxNamespace+1)} {
		if _, err := NewForNamespace(backend, namespace); !errors.Is(err, errInvalidNamespace) {
			t.Fatalf("namespace %q accepted: %v", namespace, err)
		}
	}
	if _, err := NewForNamespace(backend, strings.Repeat("n", maxNamespace)); err != nil {
		t.Fatalf("maximum namespace rejected: %v", err)
	}
	if backend.callCount() != 0 {
		t.Fatal("invalid namespace reached backend")
	}
}

func TestNamespacesIsolateSessions(t *testing.T) {
	ctx := context.Background()
	oneTokens := ports.Tokens{Token: "one", RefreshToken: "one-refresh"}
	twoTokens := ports.Tokens{Token: "two", RefreshToken: "two-refresh"}
	backend := &fakeSecrets{}
	one, err := NewForNamespace(backend, "origin-one")
	if err != nil {
		t.Fatal(err)
	}
	two, err := NewForNamespace(backend, "origin-two")
	if err != nil {
		t.Fatal(err)
	}
	if err := one.Save(ctx, oneTokens); err != nil {
		t.Fatal(err)
	}
	if _, err := two.Load(ctx); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("second namespace reused first session: %v", err)
	}
	if err := two.Save(ctx, twoTokens); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		store *Store
		want  ports.Tokens
		key   string
	}{
		{one, oneTokens, "flow-router.origin-one.session.v1"},
		{two, twoTokens, "flow-router.origin-two.session.v1"},
	} {
		got, err := tc.store.Load(ctx)
		if err != nil || got != tc.want {
			t.Fatalf("Load(%q) = %+v, %v", tc.key, got, err)
		}
		if _, ok := backend.data[tc.key]; !ok {
			t.Fatalf("missing independent key %q", tc.key)
		}
	}
	if err := one.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := one.Load(ctx); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("cleared namespace = %v", err)
	}
	if got, err := two.Load(ctx); err != nil || got != twoTokens {
		t.Fatalf("Clear crossed namespaces: %+v, %v", got, err)
	}
}

func TestSaveLoadOverwriteAndClear(t *testing.T) {
	backend := &fakeSecrets{}
	store, err := NewForNamespace(backend, "test-origin")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if _, err := store.Load(ctx); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("missing session = %v", err)
	}
	first := ports.Tokens{Token: "access-one", RefreshToken: "refresh-one"}
	if err := store.Save(ctx, first); err != nil {
		t.Fatal(err)
	}
	if backend.lastKey != testSessionKey {
		t.Fatalf("secret key = %q", backend.lastKey)
	}
	wantJSON := `{"token":"access-one","refreshToken":"refresh-one"}`
	if got := string(backend.data[backend.lastKey]); got != wantJSON {
		t.Fatalf("stored JSON = %s", got)
	}
	second := ports.Tokens{Token: "access-two", RefreshToken: "refresh-two"}
	if err := store.Save(ctx, second); err != nil {
		t.Fatal(err)
	}
	got, err := store.Load(ctx)
	if err != nil || got != second {
		t.Fatalf("Load = %+v, %v", got, err)
	}
	if err := store.Clear(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Load(ctx); !errors.Is(err, ports.ErrNoSession) {
		t.Fatalf("cleared session = %v", err)
	}
	if err := store.Clear(ctx); err != nil {
		t.Fatalf("second Clear = %v", err)
	}
}

func TestLoadMissingNilAndBackendNotFound(t *testing.T) {
	for _, tc := range []struct {
		name   string
		exists bool
		data   []byte
		getErr error
	}{
		{"not-found", false, nil, mygo.ErrSecretNotFound},
		{"nil", true, nil, nil},
		{"empty", true, []byte{}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			backend := &fakeSecrets{getErr: tc.getErr}
			if tc.exists {
				backend.data = map[string][]byte{testSessionKey: tc.data}
			}
			store, err := NewForNamespace(backend, "test-origin")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := store.Load(context.Background()); !errors.Is(err, ports.ErrNoSession) {
				t.Fatalf("Load = %v", err)
			}
		})
	}
}

func TestMalformedAndOversizedSessionsDoNotEchoInput(t *testing.T) {
	secret := "sensitive-original-input"
	cases := [][]byte{
		[]byte(`not-json ` + secret),
		[]byte(`{}`),
		[]byte(`null`),
		[]byte(`{"token":"a","token":"b","refreshToken":"r"}`),
		[]byte(`{"Token":"a","refreshToken":"r"}`),
		[]byte(`{"token":"a","refreshToken":"r","extra":"` + secret + `"}`),
		[]byte(`{"token":7,"refreshToken":"r"}`),
		[]byte(`{"token":"","refreshToken":"r"}`),
		[]byte(`{"token":"a","refreshToken":"r"} {}`),
		bytes.Repeat([]byte("x"), mygo.MaxSecretSize+1),
	}
	for i, data := range cases {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			backend := &fakeSecrets{data: map[string][]byte{testSessionKey: data}}
			store, err := NewForNamespace(backend, "test-origin")
			if err != nil {
				t.Fatal(err)
			}
			_, err = store.Load(context.Background())
			if err == nil || errors.Is(err, ports.ErrNoSession) {
				t.Fatalf("malformed session accepted: %v", err)
			}
			if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), string(data)) {
				t.Fatalf("error echoed stored input: %v", err)
			}
		})
	}
}

func TestStorageFailuresDoNotEchoTokens(t *testing.T) {
	secret := "do-not-echo-this-token"
	backend := &fakeSecrets{
		getErr:    errors.New("backend read: " + secret),
		setErr:    errors.New("backend write: " + secret),
		deleteErr: errors.New("backend delete: " + secret),
	}
	store, err := NewForNamespace(backend, "test-origin")
	if err != nil {
		t.Fatal(err)
	}
	checks := []func() error{
		func() error { _, err := store.Load(context.Background()); return err },
		func() error {
			return store.Save(context.Background(), ports.Tokens{Token: secret, RefreshToken: secret})
		},
		func() error { return store.Clear(context.Background()) },
	}
	for _, check := range checks {
		err := check()
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Fatalf("unsafe storage error: %v", err)
		}
	}
	backend.getErr = nil
	backend.data = map[string][]byte{
		testSessionKey: []byte(`{"token":"` + secret + `","refreshToken":"r"}`),
	}
	got, err := store.Load(context.Background())
	if err != nil || got.Token != secret {
		t.Fatalf("valid session after reset = %+v, %v", got, err)
	}
}

func TestSaveRejectsEmptyAndOversizedPairs(t *testing.T) {
	backend := &fakeSecrets{}
	store, err := NewForNamespace(backend, "test-origin")
	if err != nil {
		t.Fatal(err)
	}
	for _, tokens := range []ports.Tokens{
		{Token: "a"}, {RefreshToken: "r"},
		{Token: strings.Repeat("a", mygo.MaxSecretSize), RefreshToken: "r"},
	} {
		if err := store.Save(context.Background(), tokens); err == nil {
			t.Fatal("invalid token pair accepted")
		}
	}
	if backend.callCount() != 0 {
		t.Fatal("invalid token pair reached backend")
	}
}

func TestClearTreatsNotFoundAsSuccess(t *testing.T) {
	backend := &fakeSecrets{deleteErr: mygo.ErrSecretNotFound}
	store, err := NewForNamespace(backend, "test-origin")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Clear(context.Background()); err != nil {
		t.Fatalf("Clear = %v", err)
	}
}

func TestCanceledContextDoesNotCallBackend(t *testing.T) {
	backend := &fakeSecrets{}
	store, err := NewForNamespace(backend, "test-origin")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	tokens := ports.Tokens{Token: "a", RefreshToken: "r"}
	if _, err := store.Load(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Load = %v", err)
	}
	if err := store.Save(ctx, tokens); !errors.Is(err, context.Canceled) {
		t.Fatalf("Save = %v", err)
	}
	if err := store.Clear(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("Clear = %v", err)
	}
	if backend.callCount() != 0 {
		t.Fatal("canceled operation reached backend")
	}
}

func TestConcurrentCallsAreSerialized(t *testing.T) {
	backend := &fakeSecrets{}
	store, err := NewForNamespace(backend, "test-origin")
	if err != nil {
		t.Fatal(err)
	}
	tokens := ports.Tokens{Token: "a", RefreshToken: "r"}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := store.Save(context.Background(), tokens); err != nil {
				t.Error(err)
			}
			if _, err := store.Load(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
}
