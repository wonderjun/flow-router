package agentcfg

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"flow-router/internal/ports"
)

// connectionsTimeFormat 记录 UpdatedAt 的序列化口径。
const connectionsTimeFormat = time.RFC3339Nano

func parseConnectionsTime(raw string) (time.Time, error) {
	return time.Parse(connectionsTimeFormat, raw)
}

// connectionsFileName 是开关状态文件名；live 即 ~/.flow-router/agent-sync.json，
// demo 落在隔离 agent-home 内。文件只存连接记录（Agent/KeyID/模型 ID/路径），
// 不含密钥明文与配置原文。
const connectionsFileName = "agent-sync.json"

const maxConnectionsBytes = 256 * 1024

var connectionsDirParts = []string{".flow-router"}

var _ ports.AgentConnections = (*Target)(nil)

type storedConnections struct {
	Version     int `json:"version"`
	Connections []struct {
		Agent      string   `json:"agent"`
		KeyID      string   `json:"keyId"`
		ModelIDs   []string `json:"modelIds"`
		Path       string   `json:"path"`
		BackupPath string   `json:"backupPath,omitempty"`
		UpdatedAt  string   `json:"updatedAt"`
	} `json:"connections"`
}

// Load 读取全部连接记录；文件不存在返回空切片无错误，版本不是 1 返回错误。
func (s *Target) Load(ctx context.Context) ([]ports.AgentConnection, error) {
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	root, err := s.connectionsRoot(ctx, false)
	if err != nil {
		return nil, err
	}
	if root != nil {
		defer root.Close()
	}
	data, exists, err := readRegularFile(ctx, root, connectionsFileName, maxConnectionsBytes)
	if err != nil {
		return nil, err
	}
	if !exists {
		return []ports.AgentConnection{}, nil
	}
	var stored storedConnections
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, errors.New("开关状态文件损坏：不是有效 JSON")
	}
	if stored.Version != 1 {
		return nil, fmt.Errorf("开关状态文件损坏：版本 %d 不受支持", stored.Version)
	}
	out := make([]ports.AgentConnection, 0, len(stored.Connections))
	seen := make(map[ports.AgentKind]bool, len(stored.Connections))
	for _, raw := range stored.Connections {
		kind := ports.AgentKind(raw.Agent)
		if !slices.Contains(ports.AgentOrder, kind) {
			return nil, fmt.Errorf("开关状态文件损坏：未知 Agent %q", raw.Agent)
		}
		if seen[kind] {
			return nil, fmt.Errorf("开关状态文件损坏：Agent %q 有重复记录", raw.Agent)
		}
		seen[kind] = true
		if raw.KeyID == "" {
			return nil, fmt.Errorf("开关状态文件损坏：Agent %q 缺少 KeyID", raw.Agent)
		}
		updatedAt, err := parseConnectionsTime(raw.UpdatedAt)
		if err != nil || updatedAt.IsZero() {
			return nil, fmt.Errorf("开关状态文件损坏：Agent %q 时间无效", raw.Agent)
		}
		out = append(out, ports.AgentConnection{
			Agent:      kind,
			KeyID:      raw.KeyID,
			ModelIDs:   append([]string(nil), raw.ModelIDs...),
			Path:       raw.Path,
			BackupPath: raw.BackupPath,
			UpdatedAt:  updatedAt,
		})
	}
	return out, checkContext(ctx)
}

// Save 追加或按 Agent 替换一条连接记录；每次写入都是整体原子重写。
func (s *Target) Save(ctx context.Context, conn ports.AgentConnection) error {
	conns, err := s.loadForWrite(ctx, conn.Agent)
	if err != nil {
		return err
	}
	replaced := false
	for i := range conns {
		if conns[i].Agent == conn.Agent {
			conns[i] = conn
			replaced = true
			break
		}
	}
	if !replaced {
		conns = append(conns, conn)
	}
	return s.writeConnections(ctx, conns)
}

// Remove 删除一个 Agent 的连接记录；记录不存在视为成功。
func (s *Target) Remove(ctx context.Context, agent ports.AgentKind) error {
	conns, err := s.loadForWrite(ctx, agent)
	if err != nil {
		return err
	}
	kept := slices.DeleteFunc(slices.Clone(conns), func(c ports.AgentConnection) bool { return c.Agent == agent })
	return s.writeConnections(ctx, kept)
}

// loadForWrite 为写路径读取既有记录；文件缺失或空切片同样继续。
func (s *Target) loadForWrite(ctx context.Context, agent ports.AgentKind) ([]ports.AgentConnection, error) {
	if agent == "" {
		return nil, errors.New("Agent 不能为空")
	}
	if err := checkContext(ctx); err != nil {
		return nil, err
	}
	conns, err := s.Load(ctx)
	if err != nil {
		return nil, err
	}
	return conns, nil
}

func (s *Target) writeConnections(ctx context.Context, conns []ports.AgentConnection) error {
	stored := storedConnections{Version: 1}
	for _, conn := range conns {
		stored.Connections = append(stored.Connections, struct {
			Agent      string   `json:"agent"`
			KeyID      string   `json:"keyId"`
			ModelIDs   []string `json:"modelIds"`
			Path       string   `json:"path"`
			BackupPath string   `json:"backupPath,omitempty"`
			UpdatedAt  string   `json:"updatedAt"`
		}{
			Agent:      string(conn.Agent),
			KeyID:      conn.KeyID,
			ModelIDs:   append([]string(nil), conn.ModelIDs...),
			Path:       conn.Path,
			BackupPath: conn.BackupPath,
			UpdatedAt:  conn.UpdatedAt.UTC().Format(connectionsTimeFormat),
		})
	}
	data, err := json.MarshalIndent(stored, "", "  ")
	if err != nil {
		return errors.New("编码开关状态失败")
	}
	data = append(data, '\n')
	if len(data) > maxConnectionsBytes {
		return errors.New("开关状态超出大小限制")
	}
	root, err := s.connectionsRoot(ctx, true)
	if err != nil {
		return err
	}
	defer root.Close()
	return atomicWriteFile(ctx, root, connectionsFileName, data)
}

// connectionsRoot 打开 <homeDir>/.flow-router；writable 时逐段创建并收紧 0700，
// 逐段拒绝 symlink；只读时目录不存在返回 nil。
func (s *Target) connectionsRoot(ctx context.Context, writable bool) (*os.Root, error) {
	home, err := cleanAbsDir(s.homeDir, "用户目录")
	if err != nil {
		return nil, err
	}
	if writable {
		if err := os.MkdirAll(home, 0o700); err != nil {
			return nil, errors.New("创建用户目录失败")
		}
	}
	homeRoot, err := openRootIfExists(home)
	if err != nil {
		return nil, errors.New("打开用户目录失败")
	}
	if homeRoot == nil {
		return nil, nil
	}
	defer homeRoot.Close()
	if writable {
		return openWritableDir(ctx, homeRoot, connectionsDirParts)
	}
	return openReadOnlyDir(ctx, homeRoot, connectionsDirParts)
}
