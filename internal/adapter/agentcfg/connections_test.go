package agentcfg

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"flow-router/internal/ports"
)

func connectionForTest(agent ports.AgentKind) ports.AgentConnection {
	return ports.AgentConnection{
		Agent:      agent,
		KeyID:      "key-1",
		ModelIDs:   []string{"chat-g1", "chat-both"},
		Path:       "/home/u/.jushu/models.json",
		BackupPath: "/home/u/.jushu/models.json.bak",
		UpdatedAt:  time.Date(2026, 12, 25, 10, 30, 0, 0, time.UTC),
	}
}

func connectionsFileOf(home string) string {
	return filepath.Join(home, ".flow-router", connectionsFileName)
}

func TestConnectionsLoadMissingFileReturnsEmpty(t *testing.T) {
	target, home, _ := newTestTarget(t)
	conns, err := target.Load(context.Background())
	if err != nil {
		t.Fatalf("Load missing file must not error: %v", err)
	}
	if len(conns) != 0 {
		t.Fatalf("Load missing file must be empty: %+v", conns)
	}
	if _, err := os.Stat(connectionsFileOf(home)); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Load must not create the file: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".flow-router")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Load must not create the directory: %v", err)
	}
}

func TestConnectionsSaveLoadRoundTripAndReplace(t *testing.T) {
	target, home, _ := newTestTarget(t)
	ctx := context.Background()

	conn := connectionForTest(ports.AgentJushu)
	if err := target.Save(ctx, conn); err != nil {
		t.Fatalf("Save failed: %v", err)
	}
	info, err := os.Stat(connectionsFileOf(home))
	if err != nil {
		t.Fatalf("file missing after Save: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("file permission = %o, want 0600", info.Mode().Perm())
	}
	dirInfo, err := os.Stat(filepath.Join(home, ".flow-router"))
	if err != nil {
		t.Fatalf("dir missing after Save: %v", err)
	}
	if dirInfo.Mode().Perm() != 0o700 {
		t.Fatalf("dir permission = %o, want 0700", dirInfo.Mode().Perm())
	}

	if err := target.Save(ctx, connectionForTest(ports.AgentCodex)); err != nil {
		t.Fatalf("second Save failed: %v", err)
	}
	updated := connectionForTest(ports.AgentJushu)
	updated.KeyID = "key-2"
	updated.ModelIDs = []string{"chat-x"}
	if err := target.Save(ctx, updated); err != nil {
		t.Fatalf("replace Save failed: %v", err)
	}

	conns, err := target.Load(ctx)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if len(conns) != 2 {
		t.Fatalf("Save must replace same-agent record, got %d: %+v", len(conns), conns)
	}
	var jushu ports.AgentConnection
	for _, c := range conns {
		if c.Agent == ports.AgentJushu {
			jushu = c
		}
	}
	if jushu.KeyID != "key-2" || len(jushu.ModelIDs) != 1 || jushu.ModelIDs[0] != "chat-x" || !jushu.UpdatedAt.Equal(updated.UpdatedAt) {
		t.Fatalf("replaced record round trip mismatch: %+v", jushu)
	}
	// 明文边界：落盘 JSON 不得包含任何密钥明文样例。
	data, err := os.ReadFile(connectionsFileOf(home))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), testSecret) {
		t.Fatal("connections file must never contain key plaintext")
	}
	var decoded map[string]any
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("file must stay valid JSON: %v", err)
	}
	if decoded["version"] != float64(1) {
		t.Fatalf("version field = %v, want 1", decoded["version"])
	}
}

func TestConnectionsRemove(t *testing.T) {
	target, _, _ := newTestTarget(t)
	ctx := context.Background()
	if err := target.Remove(ctx, ports.AgentJushu); err != nil {
		t.Fatalf("Remove on missing file must succeed: %v", err)
	}
	if err := target.Save(ctx, connectionForTest(ports.AgentJushu)); err != nil {
		t.Fatal(err)
	}
	if err := target.Save(ctx, connectionForTest(ports.AgentCodex)); err != nil {
		t.Fatal(err)
	}
	if err := target.Remove(ctx, ports.AgentJushu); err != nil {
		t.Fatalf("Remove failed: %v", err)
	}
	conns, err := target.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(conns) != 1 || conns[0].Agent != ports.AgentCodex {
		t.Fatalf("Remove kept wrong records: %+v", conns)
	}
	if err := target.Remove(ctx, ports.AgentJushu); err != nil {
		t.Fatalf("repeated Remove must succeed: %v", err)
	}
}

func TestConnectionsLoadRejectsBadVersionAndBadJSON(t *testing.T) {
	target, home, _ := newTestTarget(t)
	ctx := context.Background()
	if err := os.MkdirAll(filepath.Join(home, ".flow-router"), 0o700); err != nil {
		t.Fatal(err)
	}
	file := connectionsFileOf(home)

	if err := os.WriteFile(file, []byte(`{"version":2,"connections":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := target.Load(ctx); err == nil {
		t.Fatal("version 2 must be rejected")
	}

	if err := os.WriteFile(file, []byte(`not json`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := target.Load(ctx); err == nil {
		t.Fatal("invalid JSON must be rejected")
	}
}

func writeCorruptConnections(t *testing.T, home, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(home, ".flow-router"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(connectionsFileOf(home), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// TestConnectionsLoadRejectsCorruptRecords 逐条校验：非法 Agent、重复记录、
// 空 KeyID、零/无效时间、版本不符都必须报错且文件不被改写——Save/Remove 内部
// 走同一 Load，天然禁止用坏数据覆盖原文件。
func TestConnectionsLoadRejectsCorruptRecords(t *testing.T) {
	valid := `{"version":1,"connections":[{"agent":"jushu","keyId":"key-1","modelIds":["chat-g1"],"path":"/x","updatedAt":"2026-12-25T10:30:00Z"}]}`
	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{name: "unknown agent", body: `{"version":1,"connections":[{"agent":"not-an-agent","keyId":"key-1","updatedAt":"2026-12-25T10:30:00Z"}]}`, want: "未知 Agent"},
		{name: "duplicate agent", body: `{"version":1,"connections":[{"agent":"jushu","keyId":"key-1","updatedAt":"2026-12-25T10:30:00Z"},{"agent":"jushu","keyId":"key-2","updatedAt":"2026-12-25T10:30:00Z"}]}`, want: "重复记录"},
		{name: "empty key id", body: `{"version":1,"connections":[{"agent":"jushu","keyId":"","updatedAt":"2026-12-25T10:30:00Z"}]}`, want: "缺少 KeyID"},
		{name: "missing time", body: `{"version":1,"connections":[{"agent":"jushu","keyId":"key-1"}]}`, want: "时间无效"},
		{name: "unparseable time", body: `{"version":1,"connections":[{"agent":"jushu","keyId":"key-1","updatedAt":"not-a-time"}]}`, want: "时间无效"},
		{name: "zero time", body: `{"version":1,"connections":[{"agent":"jushu","keyId":"key-1","updatedAt":"0001-01-01T00:00:00Z"}]}`, want: "时间无效"},
		{name: "bad version", body: `{"version":2,"connections":[]}`, want: "版本 2 不受支持"},
		{name: "bad json", body: `not json`, want: "不是有效 JSON"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			target, home, _ := newTestTarget(t)
			ctx := context.Background()
			writeCorruptConnections(t, home, tc.body)
			before, err := os.ReadFile(connectionsFileOf(home))
			if err != nil {
				t.Fatal(err)
			}

			_, err = target.Load(ctx)
			if err == nil || !strings.Contains(err.Error(), tc.want) || !strings.HasPrefix(err.Error(), "开关状态文件损坏：") {
				t.Fatalf("corrupt load error wrong: %v", err)
			}
			if err := target.Save(ctx, connectionForTest(ports.AgentJushu)); err == nil {
				t.Fatal("Save must not overwrite a corrupt file")
			}
			if err := target.Remove(ctx, ports.AgentJushu); err == nil {
				t.Fatal("Remove must not overwrite a corrupt file")
			}
			after, err := os.ReadFile(connectionsFileOf(home))
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Fatal("corrupt file was rewritten by failed Load/Save/Remove")
			}

			// 修复文件后读写恢复。
			if err := os.WriteFile(connectionsFileOf(home), []byte(valid), 0o600); err != nil {
				t.Fatal(err)
			}
			conns, err := target.Load(ctx)
			if err != nil || len(conns) != 1 {
				t.Fatalf("repaired file must load: conns=%v err=%v", conns, err)
			}
		})
	}
}

func TestConnectionsRespectContextCancellation(t *testing.T) {
	target, _, _ := newTestTarget(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := target.Load(ctx); err == nil {
		t.Fatal("canceled Load must error")
	}
	if err := target.Save(ctx, connectionForTest(ports.AgentJushu)); err == nil {
		t.Fatal("canceled Save must error")
	}
	if err := target.Remove(ctx, ports.AgentJushu); err == nil {
		t.Fatal("canceled Remove must error")
	}
}

func TestConnectionsRejectsSymlinkedStateDir(t *testing.T) {
	target, home, _ := newTestTarget(t)
	ctx := context.Background()
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(home, ".flow-router")); err != nil {
		if err := os.MkdirAll(home, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(home, ".flow-router")); err != nil {
			t.Fatal(err)
		}
	}
	if err := target.Save(ctx, connectionForTest(ports.AgentJushu)); err == nil {
		t.Fatal("symlinked .flow-router must be rejected on write")
	}
	if _, err := os.Stat(filepath.Join(outside, connectionsFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("write escaped home through symlink")
	}
}
