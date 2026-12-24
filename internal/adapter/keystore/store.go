// Package keystore 是 ports.TokenStore 的 mygo.Secrets 适配器。
//
// 本包不自行访问系统存储；调用方必须显式传入 mygo.Secrets（或测试替身）。
// 不同网关 origin 使用不同命名空间，避免复用或清除其他 origin 的令牌。
package keystore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"

	"github.com/egoist/mygo"

	"flow-router/internal/ports"
)

const (
	sessionKeySuffix = ".session.v1"
	maxSecretKeySize = 256
)

var (
	errNoSecrets        = errors.New("未提供安全存储")
	errInvalidNamespace = errors.New("安全存储命名空间无效")
	errInvalidSession   = errors.New("安全存储中的登录会话无效或超出限制")
	errStorageFailure   = errors.New("安全存储暂时不可用")
	errEmptyTokens      = errors.New("令牌对不能为空")
)

// Secrets 是 mygo.SecretsModule 使用的最小接口，供测试替身替换。
type Secrets interface {
	Get(key string) ([]byte, error)
	Set(key string, value []byte) error
	Delete(key string) error
}

// Store 串行化对同一条安全存储记录的读写。零值不可用，须经 NewForNamespace 构造。
type Store struct {
	mu      sync.Mutex
	secrets Secrets
	key     string
}

var _ ports.TokenStore = (*Store)(nil)

// NewForNamespace 为显式命名空间构造独立存储；命名空间应源自规范化 origin。
// 同一后端下，不同命名空间不会复用或清除彼此的登录会话。
func NewForNamespace(secrets Secrets, namespace string) (*Store, error) {
	if secrets == nil {
		return nil, errNoSecrets
	}
	key := "flow-router." + namespace + sessionKeySuffix
	if namespace == "" || strings.ContainsRune(namespace, 0) || len(key) > maxSecretKeySize {
		return nil, errInvalidNamespace
	}
	return &Store{secrets: secrets, key: key}, nil
}

func (s *Store) Load(ctx context.Context) (ports.Tokens, error) {
	if err := checkContext(ctx); err != nil {
		return ports.Tokens{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkContext(ctx); err != nil {
		return ports.Tokens{}, err
	}
	data, err := s.secrets.Get(s.key)
	if err != nil {
		if errors.Is(err, mygo.ErrSecretNotFound) {
			return ports.Tokens{}, ports.ErrNoSession
		}
		return ports.Tokens{}, errStorageFailure
	}
	if err := checkContext(ctx); err != nil {
		return ports.Tokens{}, err
	}
	if len(data) == 0 {
		return ports.Tokens{}, ports.ErrNoSession
	}
	tokens, err := decodeTokens(data)
	if err != nil {
		return ports.Tokens{}, err
	}
	return tokens, nil
}

func (s *Store) Save(ctx context.Context, tokens ports.Tokens) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if tokens.Token == "" || tokens.RefreshToken == "" {
		return errEmptyTokens
	}
	data, err := json.Marshal(tokenPair{Token: tokens.Token, RefreshToken: tokens.RefreshToken})
	if err != nil || len(data) > mygo.MaxSecretSize {
		return errInvalidSession
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkContext(ctx); err != nil {
		return err
	}
	if err := s.secrets.Set(s.key, data); err != nil {
		return errStorageFailure
	}
	if err := checkContext(ctx); err != nil {
		return err
	}
	return nil
}

func (s *Store) Clear(ctx context.Context) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := checkContext(ctx); err != nil {
		return err
	}
	if err := s.secrets.Delete(s.key); err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
		return errStorageFailure
	}
	if err := checkContext(ctx); err != nil {
		return err
	}
	return nil
}

type tokenPair struct {
	Token        string `json:"token"`
	RefreshToken string `json:"refreshToken"`
}

func decodeTokens(data []byte) (ports.Tokens, error) {
	if len(data) == 0 || len(data) > mygo.MaxSecretSize {
		return ports.Tokens{}, errInvalidSession
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return ports.Tokens{}, errInvalidSession
	}
	var pair tokenPair
	seen := make(map[string]bool, 2)
	for dec.More() {
		keyToken, err := dec.Token()
		if err != nil {
			return ports.Tokens{}, errInvalidSession
		}
		key, ok := keyToken.(string)
		if !ok || seen[key] || (key != "token" && key != "refreshToken") {
			return ports.Tokens{}, errInvalidSession
		}
		seen[key] = true
		valueToken, err := dec.Token()
		if err != nil {
			return ports.Tokens{}, errInvalidSession
		}
		value, ok := valueToken.(string)
		if !ok {
			return ports.Tokens{}, errInvalidSession
		}
		if key == "token" {
			pair.Token = value
		} else {
			pair.RefreshToken = value
		}
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') {
		return ports.Tokens{}, errInvalidSession
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ports.Tokens{}, errInvalidSession
	}
	if !seen["token"] || !seen["refreshToken"] || pair.Token == "" || pair.RefreshToken == "" {
		return ports.Tokens{}, errInvalidSession
	}
	return ports.Tokens{Token: pair.Token, RefreshToken: pair.RefreshToken}, nil
}

func checkContext(ctx context.Context) error {
	if ctx == nil {
		return errors.New("上下文不能为空")
	}
	return ctx.Err()
}
