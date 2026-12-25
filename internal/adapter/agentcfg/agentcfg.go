// Package agentcfg 实现 jushu、workbuddy、codex、kimi-code、opencode、minimax-code、qoder 与 zcode
// 的全局配置同步。明文只来自调用方请求：落盘只写目标配置及 .bak 备份，预览仅在 Files[].Content
// 中携带将写入的原文，所有权状态仅存哈希。
package agentcfg

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"flow-router/internal/domain/catalog"
	"flow-router/internal/ports"
)

type Target struct {
	homeDir       func() (string, error)
	gatewayOrigin string
	stateDir      func() (string, error)

	writeState func(*os.Root, string, []byte) error
}

var _ ports.AgentTarget = (*Target)(nil)

func New(homeDir func() (string, error), gatewayOrigin string, stateDir func() (string, error)) *Target {
	return &Target{
		homeDir:       homeDir,
		gatewayOrigin: strings.TrimRight(strings.TrimSpace(gatewayOrigin), "/"),
		stateDir:      stateDir,
	}
}

type targetSpec struct {
	agent     ports.AgentKind
	dirParts  []string
	fileNames []string
	primary   string
	// altPrimary 是主文件不存在时的替代文件名（OpenCode 的 opencode.jsonc），须同时出现在 fileNames。
	altPrimary string
}

type targetSnapshot struct {
	files       map[string]targetFile
	targetHash  string
	stateBytes  []byte
	stateExists bool
	stored      storedOwnership
	owned       logicalOwnership
}

type mergeOutput struct {
	files            map[string]targetFile
	targetHash       string
	ownership        logicalOwnership
	added, updated   []string
	removed          []string
	conflicts        []string
	availableChanged bool
}

func specFor(agent ports.AgentKind) (targetSpec, error) {
	switch agent {
	case ports.AgentJushu:
		return targetSpec{agent: agent, dirParts: []string{".jushu"}, fileNames: []string{"models.json"}, primary: "models.json"}, nil
	case ports.AgentWorkbuddy:
		return targetSpec{agent: agent, dirParts: []string{".workbuddy"}, fileNames: []string{"models.json"}, primary: "models.json"}, nil
	case ports.AgentCodex:
		return targetSpec{agent: agent, dirParts: []string{".codex"}, fileNames: []string{"config.toml", "auth.json"}, primary: "config.toml"}, nil
	case ports.AgentKimiCode:
		return targetSpec{agent: agent, dirParts: []string{".kimi-code"}, fileNames: []string{"config.toml"}, primary: "config.toml"}, nil
	case ports.AgentOpenCode:
		return targetSpec{agent: agent, dirParts: []string{".config", "opencode"}, fileNames: []string{"opencode.json", "opencode.jsonc"}, primary: "opencode.json", altPrimary: "opencode.jsonc"}, nil
	case ports.AgentMinimaxCode:
		return targetSpec{agent: agent, dirParts: []string{".minimax"}, fileNames: []string{"config.yaml"}, primary: "config.yaml"}, nil
	case ports.AgentQoder:
		return targetSpec{agent: agent, dirParts: []string{".qoder"}, fileNames: []string{"settings.json"}, primary: "settings.json"}, nil
	case ports.AgentZCode:
		return targetSpec{agent: agent, dirParts: []string{".zcode", "v2"}, fileNames: []string{"provider_config.json"}, primary: "provider_config.json"}, nil
	default:
		return targetSpec{}, errors.New("未知目标 Agent")
	}
}

func stateDirParts(agent ports.AgentKind) []string {
	return []string{"agentcfg", string(agent)}
}

func primaryConfigPath(home string, spec targetSpec) string {
	parts := append([]string{home}, spec.dirParts...)
	parts = append(parts, spec.primary)
	return filepath.Join(parts...)
}

func backupConfigPath(home string, spec targetSpec, name string) string {
	parts := append([]string{home}, spec.dirParts...)
	parts = append(parts, name+".bak")
	return filepath.Join(parts...)
}

func (s *Target) Inspect(ctx context.Context, location ports.AgentLocation) (ports.AgentTargetStatus, error) {
	if err := checkContext(ctx); err != nil {
		return ports.AgentTargetStatus{}, err
	}
	spec, err := specFor(location.Agent)
	if err != nil {
		return ports.AgentTargetStatus{}, err
	}
	home, err := cleanAbsDir(s.homeDir, "用户目录")
	if err != nil {
		return ports.AgentTargetStatus{}, err
	}
	snap, err := s.readSnapshot(ctx, spec)
	if err != nil {
		return ports.AgentTargetStatus{}, err
	}
	name := spec.primary
	if spec.altPrimary != "" && !snap.files[spec.primary].Exists && snap.files[spec.altPrimary].Exists {
		name = spec.altPrimary
	}
	return ports.AgentTargetStatus{Path: primaryConfigPath(home, spec.withPrimary(name)), Exists: snap.files[name].Exists}, nil
}

func (s targetSpec) withPrimary(name string) targetSpec {
	s.primary = name
	return s
}

func (s targetSpec) outputPrimary(files map[string]targetFile) string {
	if s.altPrimary != "" && !files[s.primary].Exists && files[s.altPrimary].Exists {
		return s.altPrimary
	}
	return s.primary
}

func (s *Target) Plan(ctx context.Context, request ports.AgentSyncRequest) (ports.AgentPreview, error) {
	home, spec, snap, rev, err := s.prepare(ctx, request)
	if err != nil {
		return ports.AgentPreview{}, err
	}
	out, err := s.mergeSnapshot(spec, snap, request)
	if err != nil {
		return ports.AgentPreview{}, err
	}
	if err := validateOutputSizes(spec, out); err != nil {
		return ports.AgentPreview{}, err
	}
	files := previewFiles(spec, out.files)
	cfgDir := filepath.Join(append([]string{home}, spec.dirParts...)...)
	for i := range files {
		files[i].Path = filepath.Join(cfgDir, files[i].Path)
	}
	return ports.AgentPreview{
		Path: primaryConfigPath(home, spec.withPrimary(spec.outputPrimary(out.files))), Revision: rev,
		Added: out.added, Updated: out.updated, Removed: out.removed,
		Conflicts: out.conflicts, AvailableModelsChanged: out.availableChanged, Files: files,
	}, nil
}

func (s *Target) Apply(ctx context.Context, request ports.AgentSyncRequest, revision string, allowOverwrite bool) (ports.AgentSyncResult, error) {
	home, spec, snap, rev, err := s.prepare(ctx, request)
	if err != nil {
		return ports.AgentSyncResult{}, err
	}
	if revision == "" || revision != rev {
		return ports.AgentSyncResult{}, ports.ErrAgentConfigChanged
	}
	out, err := s.mergeSnapshot(spec, snap, request)
	if err != nil {
		return ports.AgentSyncResult{}, err
	}
	if len(out.conflicts) > 0 && !allowOverwrite {
		return ports.AgentSyncResult{}, errors.New("存在未托管的配置项，必须显式确认覆盖")
	}
	if err := validateOutputSizes(spec, out); err != nil {
		return ports.AgentSyncResult{}, err
	}

	latest, err := s.readSnapshot(ctx, spec)
	if err != nil {
		return ports.AgentSyncResult{}, err
	}
	if revision != previewRevision(s.gatewayOrigin, primaryConfigPath(home, spec), request, latest) {
		return ports.AgentSyncResult{}, ports.ErrAgentConfigChanged
	}
	snap = latest
	out, err = s.mergeSnapshot(spec, snap, request)
	if err != nil {
		return ports.AgentSyncResult{}, err
	}
	if len(out.conflicts) > 0 && !allowOverwrite {
		return ports.AgentSyncResult{}, errors.New("存在未托管的配置项，必须显式确认覆盖")
	}
	if err := validateOutputSizes(spec, out); err != nil {
		return ports.AgentSyncResult{}, err
	}

	result := ports.AgentSyncResult{
		Path: primaryConfigPath(home, spec.withPrimary(spec.outputPrimary(out.files))), Added: len(out.added), Updated: len(out.updated), Removed: len(out.removed),
	}
	if sameTargetFiles(spec, snap.files, out.files) && sameOwnership(snap.owned, out.ownership) && snap.stored.Pending == nil {
		return result, nil
	}
	if err := checkContext(ctx); err != nil {
		return ports.AgentSyncResult{}, err
	}
	stateDir, err := cleanAbsDir(s.stateDir, "应用数据目录")
	if err != nil {
		return ports.AgentSyncResult{}, err
	}
	if err := os.MkdirAll(home, 0o700); err != nil {
		return ports.AgentSyncResult{}, errors.New("创建用户目录失败")
	}
	if err := os.MkdirAll(stateDir, 0o700); err != nil {
		return ports.AgentSyncResult{}, errors.New("创建应用数据目录失败")
	}

	homeRoot, err := os.OpenRoot(home)
	if err != nil {
		return ports.AgentSyncResult{}, errors.New("打开用户目录失败")
	}
	defer homeRoot.Close()
	cfgRoot, err := openWritableDir(ctx, homeRoot, spec.dirParts)
	if err != nil {
		return ports.AgentSyncResult{}, err
	}
	defer cfgRoot.Close()

	stateBase, err := os.OpenRoot(stateDir)
	if err != nil {
		return ports.AgentSyncResult{}, errors.New("打开应用数据目录失败")
	}
	defer stateBase.Close()
	stRoot, err := openWritableDir(ctx, stateBase, stateDirParts(spec.agent))
	if err != nil {
		return ports.AgentSyncResult{}, err
	}
	defer stRoot.Close()

	for _, name := range spec.fileNames {
		current := snap.files[name]
		// 只备份本次会写入的文件；备用文件名（如 opencode.jsonc）未被选中时不产生噪音备份。
		if !current.Exists || !out.files[name].Exists {
			continue
		}
		if err := atomicWriteFile(ctx, cfgRoot, name+".bak", current.Data); err != nil {
			return ports.AgentSyncResult{}, errors.New("备份旧配置失败")
		}
		if result.BackupPath == "" {
			result.BackupPath = backupConfigPath(home, spec, name)
		}
	}

	pending := &pendingOwnership{
		TargetBefore:    snap.targetHash,
		TargetAfter:     out.targetHash,
		UnitsBefore:     cloneStringMap(snap.owned.Units),
		AvailableBefore: cloneAvailableOwnership(snap.owned.Available),
	}
	transitional, err := marshalOwnership(out.ownership, pending)
	if err != nil {
		return ports.AgentSyncResult{}, err
	}
	if err := s.writeStateFile(ctx, stRoot, transitional); err != nil {
		return ports.AgentSyncResult{}, errors.New("写入过渡所有权状态失败，配置尚未修改")
	}
	if err := checkContext(ctx); err != nil {
		return ports.AgentSyncResult{}, err
	}
	for _, name := range spec.fileNames {
		desired := out.files[name]
		if !desired.Exists {
			continue
		}
		current := snap.files[name]
		if current.Exists && bytes.Equal(current.Data, desired.Data) {
			continue
		}
		if err := atomicWriteFile(ctx, cfgRoot, name, desired.Data); err != nil {
			return ports.AgentSyncResult{}, errors.New("写入目标配置失败，旧所有权保护仍有效")
		}
	}
	if err := checkContext(ctx); err != nil {
		return ports.AgentSyncResult{}, errors.New("配置已写入，提交所有权状态前已取消")
	}
	committed, err := marshalOwnership(out.ownership, nil)
	if err != nil {
		return ports.AgentSyncResult{}, err
	}
	if err := s.writeStateFile(ctx, stRoot, committed); err != nil {
		return ports.AgentSyncResult{}, errors.New("配置已写入但所有权状态未提交，请重新预览后重试")
	}
	return result, nil
}

func (s *Target) writeStateFile(ctx context.Context, root *os.Root, data []byte) error {
	if s.writeState != nil {
		return s.writeState(root, stateFileName, data)
	}
	return atomicWriteFile(ctx, root, stateFileName, data)
}

func (s *Target) prepare(ctx context.Context, request ports.AgentSyncRequest) (string, targetSpec, targetSnapshot, string, error) {
	if err := checkContext(ctx); err != nil {
		return "", targetSpec{}, targetSnapshot{}, "", err
	}
	spec, err := specFor(request.Location.Agent)
	if err != nil {
		return "", targetSpec{}, targetSnapshot{}, "", err
	}
	if request.APIKey == "" && len(request.Models) > 0 {
		return "", targetSpec{}, targetSnapshot{}, "", errors.New("API Key 明文为空")
	}
	// 空模型请求是显式清理：只删除仍托管的单元，合并逻辑不渲染 provider、
	// 不写 apiKey（codex auth 原样保留），因此允许空明文通过。
	if s.gatewayOrigin == "" {
		return "", targetSpec{}, targetSnapshot{}, "", errors.New("网关 origin 为空")
	}
	if err := validateRequestModels(request.Models); err != nil {
		return "", targetSpec{}, targetSnapshot{}, "", err
	}
	home, err := cleanAbsDir(s.homeDir, "用户目录")
	if err != nil {
		return "", targetSpec{}, targetSnapshot{}, "", err
	}
	snap, err := s.readSnapshot(ctx, spec)
	if err != nil {
		return "", targetSpec{}, targetSnapshot{}, "", err
	}
	path := primaryConfigPath(home, spec)
	return home, spec, snap, previewRevision(s.gatewayOrigin, path, request, snap), nil
}

func validateRequestModels(models []catalog.Model) error {
	if len(models) > maxModelEntries {
		return errInvalidConfig
	}
	seen := make(map[string]bool, len(models))
	for _, model := range models {
		id := model.ModelKey
		if strings.TrimSpace(id) == "" || seen[id] {
			return errors.New("模型 ID 为空或重复")
		}
		seen[id] = true
	}
	return nil
}

func (s *Target) readSnapshot(ctx context.Context, spec targetSpec) (targetSnapshot, error) {
	if err := checkContext(ctx); err != nil {
		return targetSnapshot{}, err
	}
	home, err := cleanAbsDir(s.homeDir, "用户目录")
	if err != nil {
		return targetSnapshot{}, err
	}
	stateDir, err := cleanAbsDir(s.stateDir, "应用数据目录")
	if err != nil {
		return targetSnapshot{}, err
	}
	snap := targetSnapshot{
		files:  make(map[string]targetFile, len(spec.fileNames)),
		stored: storedOwnership{Version: 1, Units: make(map[string]string)},
	}

	homeBase, err := openRootIfExists(home)
	if err != nil {
		return targetSnapshot{}, errors.New("打开用户目录失败")
	}
	if homeBase != nil {
		defer homeBase.Close()
	}
	cfgRoot, err := openReadOnlyDir(ctx, homeBase, spec.dirParts)
	if err != nil {
		return targetSnapshot{}, err
	}
	if cfgRoot != nil {
		defer cfgRoot.Close()
	}
	for _, name := range spec.fileNames {
		data, exists, err := readRegularFile(ctx, cfgRoot, name, maxConfigBytes)
		if err != nil {
			return targetSnapshot{}, err
		}
		snap.files[name] = targetFile{Data: data, Exists: exists}
	}
	snap.targetHash = fingerprintFiles(snap.files, spec.fileNames)

	stateBase, err := openRootIfExists(stateDir)
	if err != nil {
		return targetSnapshot{}, errors.New("打开应用数据目录失败")
	}
	if stateBase != nil {
		defer stateBase.Close()
	}
	stRoot, err := openReadOnlyDir(ctx, stateBase, stateDirParts(spec.agent))
	if err != nil {
		return targetSnapshot{}, err
	}
	if stRoot != nil {
		defer stRoot.Close()
	}
	snap.stateBytes, snap.stateExists, err = readRegularFile(ctx, stRoot, stateFileName, maxStateBytes)
	if err != nil {
		return targetSnapshot{}, err
	}
	if snap.stateExists {
		snap.stored, err = parseOwnership(snap.stateBytes)
		if err != nil {
			return targetSnapshot{}, err
		}
	}
	snap.owned, err = resolveOwnership(snap.stored, snap.targetHash)
	if err != nil {
		return targetSnapshot{}, err
	}
	return snap, nil
}

func (s *Target) mergeSnapshot(spec targetSpec, snap targetSnapshot, request ports.AgentSyncRequest) (mergeOutput, error) {
	var out mergeOutput
	var err error
	switch spec.agent {
	case ports.AgentJushu:
		out, err = mergeJushu(snap, s.gatewayOrigin, request.APIKey, request.Models)
	case ports.AgentWorkbuddy:
		out, err = mergeWorkbuddy(snap, s.gatewayOrigin, request.APIKey, request.Models)
	case ports.AgentCodex:
		out, err = mergeCodex(snap, s.gatewayOrigin, request.APIKey, request.Models)
	case ports.AgentKimiCode:
		out, err = mergeKimiCode(snap, s.gatewayOrigin, request.APIKey, request.Models)
	case ports.AgentOpenCode:
		out, err = mergeOpenCode(snap, s.gatewayOrigin, request.APIKey, request.Models)
	case ports.AgentMinimaxCode:
		out, err = mergeMiniMax(snap, s.gatewayOrigin, request.APIKey, request.Models)
	case ports.AgentQoder:
		out, err = mergeQoder(snap, s.gatewayOrigin, request.APIKey, request.Models)
	case ports.AgentZCode:
		out, err = mergeZCode(snap, s.gatewayOrigin, request.APIKey, request.Models)
	default:
		err = errors.New("未知目标 Agent")
	}
	if err != nil {
		return mergeOutput{}, err
	}
	out.targetHash = fingerprintFiles(out.files, spec.fileNames)
	out.added = nonNilStrings(out.added)
	out.updated = nonNilStrings(out.updated)
	out.removed = nonNilStrings(out.removed)
	out.conflicts = nonNilStrings(out.conflicts)
	return out, nil
}

func validateOutputSizes(spec targetSpec, out mergeOutput) error {
	for _, name := range spec.fileNames {
		if out.files[name].Exists {
			if err := limitedWrite(out.files[name].Data, maxConfigBytes); err != nil {
				return err
			}
		}
	}
	return nil
}

func nonNilStrings(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

// previewFiles 渲染本次将写入的文件原文：Content 与 Apply 写入字节完全一致
// （含 apiKey 明文，不做重排），只含 Exists==true 的文件并按 spec.fileNames
// 顺序（与 Apply 遍历写入顺序一致）。Path 先填目标目录内文件名，由 Plan 解析为绝对路径。
func previewFiles(spec targetSpec, files map[string]targetFile) []ports.AgentPreviewFile {
	out := make([]ports.AgentPreviewFile, 0, len(spec.fileNames))
	for _, name := range spec.fileNames {
		f := files[name]
		if !f.Exists {
			continue
		}
		lang := ""
		switch filepath.Ext(name) {
		case ".json":
			lang = "json"
		case ".toml":
			lang = "toml"
		case ".yaml", ".yml":
			lang = "yaml"
		}
		out = append(out, ports.AgentPreviewFile{Path: name, Language: lang, Content: string(f.Data)})
	}
	return out
}
