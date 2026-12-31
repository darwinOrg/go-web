package wrapper

import (
	"encoding/json"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/darwinOrg/go-web/schema"
)

// AiTool 描述一个导出给大模型调用的接口工具。
type AiTool struct {
	Name        string // 工具名，由 method + path 派生
	Description string // 接口备注(RequestHolder.Remark)
	Method      string
	Path        string          // 完整路径，gin 风格参数(:id)已转为 OpenAPI 风格({id})
	OpenApiSpec json.RawMessage // 单接口的 OpenAPI operation 定义
	InputSchema json.RawMessage // 请求参数 JSON Schema，可直接作为 function tool / MCP 工具的 inputSchema
}

var (
	aiToolMu sync.RWMutex

	// ExportedAiTools 已导出的 AI 工具列表，外部可直接读取。
	// 由 ExportAiTool=true 的接口自动维护，写入采用 copy-on-write；
	// 并发读取建议使用 GetOpenApiSchema（内部加锁）或自行同步。
	ExportedAiTools []*AiTool
)

// RegisterAiTools 补导出 RequestApis 中已标记 ExportAiTool 的接口，可重复调用（按名称去重）。
func RegisterAiTools() {
	for _, api := range RequestApis {
		exportAiTool(api)
	}
}

// GetOpenApiSchema 动态生成当前已导出 AI 工具的 OpenAPI 3.0.3 schema 文档。
// 数据源为内存中的导出工具集合；无导出工具时 paths 为空对象。
func GetOpenApiSchema() json.RawMessage {
	aiToolMu.RLock()
	tools := append([]*AiTool(nil), ExportedAiTools...)
	aiToolMu.RUnlock()
	return BuildOpenApiSchema(tools)
}

// BuildOpenApiSchema 将 AiTool 列表组装为标准 OpenAPI 3.0.3 文档。
func BuildOpenApiSchema(tools []*AiTool) json.RawMessage {
	paths := map[string]map[string]json.RawMessage{}
	for _, tool := range tools {
		if tool == nil || tool.Path == "" || tool.Method == "" {
			continue
		}
		op := tool.OpenApiSpec
		if len(op) == 0 || !json.Valid(op) {
			op, _ = json.Marshal(map[string]any{
				"operationId": tool.Name,
				"summary":     tool.Description,
				"responses":   map[string]any{"200": map[string]any{"description": "OK"}},
			})
		}
		if paths[tool.Path] == nil {
			paths[tool.Path] = map[string]json.RawMessage{}
		}
		paths[tool.Path][strings.ToLower(tool.Method)] = op
	}
	doc := map[string]any{
		"openapi": "3.0.3",
		"info":    map[string]any{"title": "AI Tools API", "version": "1.0.0"},
		"paths":   paths,
	}
	raw, _ := json.Marshal(doc)
	return raw
}

func exportAiTool(api *RequestApi) {
	if api == nil || !api.ExportAiTool {
		return
	}

	fullPath := joinApiPath(api.BasePath, api.RelativePath)
	openApiPath := ginPathToOpenApi(fullPath)
	name := toolName(api.Method, fullPath)
	objectSchema := schema.BuildObjectSchema(api.RequestObject, schema.DefaultDepth)

	operation := map[string]any{
		"operationId": name,
		"summary":     api.Remark,
		"responses": map[string]any{
			"200": responseObj(api.ResponseObject),
		},
	}
	if objectSchema != nil {
		if isBodyMethod(api.Method) {
			operation["requestBody"] = map[string]any{
				"required": true,
				"content":  map[string]any{"application/json": map[string]any{"schema": objectSchema}},
			}
		} else {
			operation["parameters"] = parametersFromSchema(objectSchema, "query")
		}
	}

	inputSchema := objectSchema
	if inputSchema == nil {
		inputSchema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	specBytes, _ := json.Marshal(operation)
	inputBytes, _ := json.Marshal(inputSchema)
	tool := &AiTool{
		Name:        name,
		Description: api.Remark,
		Method:      api.Method,
		Path:        openApiPath,
		OpenApiSpec: specBytes,
		InputSchema: inputBytes,
	}
	aiToolMu.Lock()
	upsertExportedAiTool(tool)
	aiToolMu.Unlock()
}

// upsertExportedAiTool 按工具名去重更新；调用方须持有 aiToolMu 写锁。
// 每次复制切片再替换，避免原地修改已暴露给外部的底层数组。
func upsertExportedAiTool(tool *AiTool) {
	updated := make([]*AiTool, len(ExportedAiTools))
	copy(updated, ExportedAiTools)
	for i, existing := range updated {
		if existing != nil && existing.Name == tool.Name {
			updated[i] = tool
			ExportedAiTools = updated
			return
		}
	}
	ExportedAiTools = append(updated, tool)
}

func responseObj(respObj any) map[string]any {
	resp := map[string]any{"description": "OK"}
	if respObj != nil {
		if objectSchema := schema.BuildObjectSchema(respObj, schema.DefaultDepth); objectSchema != nil {
			resp["content"] = map[string]any{"application/json": map[string]any{"schema": objectSchema}}
		}
	}
	return resp
}

func parametersFromSchema(schema map[string]any, in string) []map[string]any {
	props, _ := schema["properties"].(map[string]any)
	required := toStrSet(schema["required"])
	names := make([]string, 0, len(props))
	for name := range props {
		names = append(names, name)
	}
	sort.Strings(names) // 稳定输出，避免 map 遍历顺序导致 schema 字节漂移
	params := make([]map[string]any, 0, len(names))
	for _, name := range names {
		prop, _ := props[name].(map[string]any)
		if prop == nil {
			continue
		}
		if t, _ := prop["type"].(string); t == "object" {
			continue // 嵌套对象无法通过 query 绑定，跳过
		}
		param := map[string]any{"name": name, "in": in, "schema": prop}
		if required[name] {
			param["required"] = true
		}
		params = append(params, param)
	}
	return params
}

func toStrSet(v any) map[string]bool {
	list, _ := v.([]string)
	set := make(map[string]bool, len(list))
	for _, s := range list {
		set[s] = true
	}
	return set
}

// ---- path / name helpers ----

var (
	ginPathParamRe = regexp.MustCompile(`[:*]([a-zA-Z0-9_]+)`)
	toolNameRe     = regexp.MustCompile(`[^a-zA-Z0-9]+`)
)

func joinApiPath(base, rel string) string {
	p := strings.TrimSuffix(base, "/")
	if rel != "" {
		if !strings.HasPrefix(rel, "/") {
			p += "/"
		}
		p += rel
	}
	for strings.Contains(p, "//") {
		p = strings.ReplaceAll(p, "//", "/")
	}
	if p == "" {
		p = "/"
	}
	return p
}

// ginPathToOpenApi 把 gin 风格参数(:id、*filepath)转为 OpenAPI 风格({id})。
func ginPathToOpenApi(path string) string {
	return ginPathParamRe.ReplaceAllString(path, "{$1}")
}

func toolName(method, path string) string {
	// 只保留 [a-zA-Z0-9_]，其余转下划线，保证可作为 function tool / MCP 工具名
	return strings.ToLower(strings.Trim(toolNameRe.ReplaceAllString(path, "_"), "_") + "_" + strings.ToLower(method))
}

func isBodyMethod(method string) bool {
	switch strings.ToUpper(method) {
	case "POST", "PUT", "PATCH":
		return true
	}
	return false
}
