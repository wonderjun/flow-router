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
	apiKeysKeySuffix = ".apikeys.v1"
	maxVaultEntries  = 64
)

var (
	errInvalidVaultData = errors.New("安全存储中的密钥保险库数据无效")
	errInvalidKeyID     = errors.New("密钥 ID 不能为空或包含 NUL")
	errInvalidKeySecret = errors.New("密钥明文为空或超出长度上限")
	errKeyVaultFull     = errors.New("密钥保险库已达条目上限")
)

// Vault 把本应用创建过的 API Key 明文（keyID → 明文 JSON map）存入 mygo.Secrets。
// 零值不可用，须经 NewVaultForNamespace 构造；互斥锁串行化 read-modify-write。
type Vault struct {
	mu      sync.Mutex
	secrets Secrets
	key     string
	initErr error
}

var _ ports.KeyVault = (*Vault)(nil)

// NewVaultForNamespace 为与登录会话相同的 origin 命名空间构造密钥明文保险库。
// 后端或命名空间非法时返回的实例在方法调用时返回对应错误，绝不访问后端。
func NewVaultForNamespace(secrets Secrets, namespace string) *Vault {
	v := &Vault{secrets: secrets}
	if secrets == nil {
		v.initErr = errNoSecrets
		return v
	}
	key := "flow-router." + namespace + apiKeysKeySuffix
	if namespace == "" || strings.ContainsRune(namespace, 0) || len(key) > maxSecretKeySize {
		v.initErr = errInvalidNamespace
		return v
	}
	v.key = key
	return v
}

func (v *Vault) Get(ctx context.Context, keyID string) (string, error) {
	if err := checkContext(ctx); err != nil {
		return "", err
	}
	if v.initErr != nil {
		return "", v.initErr
	}
	if !validVaultKeyID(keyID) {
		return "", errInvalidKeyID
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := checkContext(ctx); err != nil {
		return "", err
	}
	m, err := v.loadLocked()
	if err != nil {
		return "", err
	}
	secret, ok := m[keyID]
	if !ok {
		return "", ports.ErrNoKeySecret
	}
	return secret, nil
}

func (v *Vault) Put(ctx context.Context, keyID, secret string) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if v.initErr != nil {
		return v.initErr
	}
	if !validVaultKeyID(keyID) {
		return errInvalidKeyID
	}
	if secret == "" || len(secret) > mygo.MaxSecretSize {
		return errInvalidKeySecret
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := checkContext(ctx); err != nil {
		return err
	}
	m, err := v.loadLocked()
	if err != nil {
		return err
	}
	if _, exists := m[keyID]; !exists && len(m) >= maxVaultEntries {
		return errKeyVaultFull
	}
	m[keyID] = secret
	if err := v.saveLocked(m); err != nil {
		return err
	}
	return checkContext(ctx)
}

func (v *Vault) Delete(ctx context.Context, keyID string) error {
	if err := checkContext(ctx); err != nil {
		return err
	}
	if v.initErr != nil {
		return v.initErr
	}
	if !validVaultKeyID(keyID) {
		return errInvalidKeyID
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if err := checkContext(ctx); err != nil {
		return err
	}
	m, err := v.loadLocked()
	if err != nil {
		return err
	}
	if _, ok := m[keyID]; !ok {
		return nil
	}
	delete(m, keyID)
	if err := v.saveLocked(m); err != nil {
		return err
	}
	return checkContext(ctx)
}

func (v *Vault) loadLocked() (map[string]string, error) {
	data, err := v.secrets.Get(v.key)
	if err != nil {
		if errors.Is(err, mygo.ErrSecretNotFound) {
			return make(map[string]string), nil
		}
		return nil, errStorageFailure
	}
	if len(data) == 0 {
		return make(map[string]string), nil
	}
	return decodeVaultSecrets(data)
}

func (v *Vault) saveLocked(m map[string]string) error {
	data, err := json.Marshal(m)
	if err != nil {
		return errInvalidVaultData
	}
	if err := v.secrets.Set(v.key, data); err != nil {
		return errStorageFailure
	}
	return nil
}

func validVaultKeyID(keyID string) bool {
	return keyID != "" && !strings.ContainsRune(keyID, 0)
}

// decodeVaultSecrets 严格解析 JSON map；坏 JSON 报错而不视为空，避免下次 Put 覆盖已有数据，
// 且所有错误均使用静态哨兵，绝不回显明文或后端输入片段。
func decodeVaultSecrets(data []byte) (map[string]string, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return nil, errInvalidVaultData
	}
	out := make(map[string]string)
	for dec.More() {
		keyToken, err := dec.Token()
		if err != nil {
			return nil, errInvalidVaultData
		}
		key, ok := keyToken.(string)
		if !ok || !validVaultKeyID(key) {
			return nil, errInvalidVaultData
		}
		if _, dup := out[key]; dup {
			return nil, errInvalidVaultData
		}
		valueToken, err := dec.Token()
		if err != nil {
			return nil, errInvalidVaultData
		}
		value, ok := valueToken.(string)
		if !ok || value == "" || len(value) > mygo.MaxSecretSize {
			return nil, errInvalidVaultData
		}
		out[key] = value
		if len(out) > maxVaultEntries {
			return nil, errInvalidVaultData
		}
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') {
		return nil, errInvalidVaultData
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errInvalidVaultData
	}
	return out, nil
}
