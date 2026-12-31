package wrapper

import (
	"encoding/json"
	"fmt"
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
	baseName := toolName(api.Method, fullPath)
	// body 走 JSON 绑定（json tag），其余方法走 query/form 绑定（form tag）。
	bodyMethod := isBodyMethod(api.Method)
	tagPriority := schema.TagFormFirst
	if bodyMethod {
		tagPriority = schema.TagJsonOnly
	}
	objectSchema := schema.BuildObjectSchemaWithTags(api.RequestObject, schema.DefaultDepth, tagPriority)

	operation := map[string]any{
		"operationId": baseName,
		"summary":     api.Remark,
		"responses": map[string]any{
			"200": responseObj(api.ResponseObject),
		},
	}

	// OpenAPI 3 要求路径模板中的每个参数都必须声明；path 参数在前，query 参数在后。
	parameters := pathParameters(openApiPath)
	if objectSchema != nil {
		if bodyMethod {
			operation["requestBody"] = map[string]any{
				"required": true,
				"content":  map[string]any{"application/json": map[string]any{"schema": objectSchema}},
			}
		} else {
			parameters = append(parameters, parametersFromSchema(objectSchema, "query")...)
		}
	}
	if len(parameters) > 0 {
		operation["parameters"] = parameters
	}

	// InputSchema 是模型实际填写的入参，需包含路径参数，且 query 方法只保留可绑定的字段。
	inputSchema := buildInputSchema(objectSchema, bodyMethod, parameters)
	specBytes, _ := json.Marshal(operation)
	inputBytes, _ := json.Marshal(inputSchema)

	// 名称消歧与去重写入须在同一写锁临界区内完成，避免并发导出同一新接口时重复追加。
	aiToolMu.Lock()
	name := uniqueToolNameLocked(baseName, api.Method, openApiPath)
	operation["operationId"] = name
	specBytes, _ = json.Marshal(operation)
	tool := &AiTool{
		Name:        name,
		Description: api.Remark,
		Method:      api.Method,
		Path:        openApiPath,
		OpenApiSpec: specBytes,
		InputSchema: inputBytes,
	}
	upsertExportedAiTool(tool)
	aiToolMu.Unlock()
}

// uniqueToolNameLocked 在持有 aiToolMu 写锁时计算消歧工具名：
// 同一接口(method+path)沿用原名，不同接口撞名时追加 _2、_3 序号。
func uniqueToolNameLocked(name, method, path string) string {
	used := make(map[string]bool, len(ExportedAiTools))
	for _, existing := range ExportedAiTools {
		if existing == nil {
			continue
		}
		if existing.Method == method && existing.Path == path {
			return existing.Name // 同一接口重复导出：保持名称稳定
		}
		used[existing.Name] = true
	}
	candidate := name
	for i := 2; used[candidate]; i++ {
		candidate = fmt.Sprintf("%s_%d", name, i)
	}
	return candidate
}

// upsertExportedAiTool 按 method + path 判定接口身份并去重更新；调用方须持有 aiToolMu 写锁。
// 每次复制切片再替换，避免原地修改已暴露给外部的底层数组。
func upsertExportedAiTool(tool *AiTool) {
	updated := make([]*AiTool, len(ExportedAiTools))
	copy(updated, ExportedAiTools)
	for i, existing := range updated {
		if existing != nil && existing.Method == tool.Method && existing.Path == tool.Path {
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
		// 响应始终是 JSON，字段名按 json tag 解析。
		if objectSchema := schema.BuildObjectSchemaWithTags(respObj, schema.DefaultDepth, schema.TagJsonOnly); objectSchema != nil {
			resp["content"] = map[string]any{"application/json": map[string]any{"schema": objectSchema}}
		}
	}
	return resp
}

// buildInputSchema 生成模型填写入参用的 JSON Schema：body 方法合并 body 字段与路径参数，
// 其余方法只包含路径参数与可绑定的 query 字段（与 operation 的参数声明保持一致）。
func buildInputSchema(objectSchema map[string]any, bodyMethod bool, parameters []map[string]any) map[string]any {
	properties := map[string]any{}
	requiredSet := map[string]bool{}
	var required []string

	if objectSchema != nil {
		props, _ := objectSchema["properties"].(map[string]any)
		for name, raw := range props {
			prop, _ := raw.(map[string]any)
			if bodyMethod || isBindableQueryProp(prop) {
				properties[name] = prop
			}
		}
		if requiredNames, ok := objectSchema["required"].([]string); ok {
			for _, name := range requiredNames {
				if _, ok := properties[name]; ok {
					requiredSet[name] = true
					required = append(required, name)
				}
			}
		}
	}

	// 路径参数对模型必填；与 body / query 字段重名时以路径参数为准
	for _, param := range parameters {
		if param["in"] != "path" {
			continue
		}
		name, _ := param["name"].(string)
		if name == "" {
			continue
		}
		properties[name] = param["schema"]
		if !requiredSet[name] {
			requiredSet[name] = true
			required = append(required, name)
		}
	}

	inputSchema := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		inputSchema["required"] = required
	}
	return inputSchema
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
		if !isBindableQueryProp(prop) {
			continue
		}
		param := map[string]any{"name": name, "in": in, "schema": prop}
		if required[name] {
			param["required"] = true
		}
		params = append(params, param)
	}
	return params
}

// isBindableQueryProp 判断属性能否作为 query 参数被 gin 绑定：嵌套对象与结构体数组无法绑定，跳过。
func isBindableQueryProp(prop map[string]any) bool {
	if prop == nil {
		return false
	}
	switch propType, _ := prop["type"].(string); propType {
	case "object":
		return false
	case "array":
		items, _ := prop["items"].(map[string]any)
		it, _ := items["type"].(string)
		return it != "object"
	default:
		return true
	}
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
	ginPathParamRe     = regexp.MustCompile(`[:*]([a-zA-Z0-9_]+)`)
	openApiPathParamRe = regexp.MustCompile(`\{([a-zA-Z0-9_]+)\}`)
	toolNameRe         = regexp.MustCompile(`[^a-zA-Z0-9]+`)
)

// pathParameters 为路径模板中的 {name} 生成必填的 path 参数声明（OpenAPI 3 要求）。
func pathParameters(openApiPath string) []map[string]any {
	var params []map[string]any
	seen := map[string]bool{}
	for _, match := range openApiPathParamRe.FindAllStringSubmatch(openApiPath, -1) {
		name := match[1]
		if seen[name] {
			continue
		}
		seen[name] = true
		params = append(params, map[string]any{
			"name":     name,
			"in":       "path",
			"required": true,
			"schema":   map[string]any{"type": "string"},
		})
	}
	return params
}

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
