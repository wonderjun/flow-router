package agentcfg

import (
	"path/filepath"

	"flow-router/internal/ports"
)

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
