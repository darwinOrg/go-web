package wrapper

import (
	"encoding/json"
	"maps"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"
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
	aiToolExportEnabled bool
	aiToolMu            sync.RWMutex

	// ExportedAiTools 已导出的 AI 工具列表，外部可直接读取。
	// 由 RegisterAiTools 开启导出后自动维护，写入采用 copy-on-write；
	// 并发读取建议使用 GetOpenApiSchema（内部加锁）或自行同步。
	ExportedAiTools []*AiTool
)

// RegisterAiTools 开启 AI 工具导出，并补导出已标记 ExportAiTool 的接口。
// 重复调用会按当前 RequestApis 重建 ExportedAiTools。
func RegisterAiTools() {
	aiToolMu.Lock()
	aiToolExportEnabled = true
	ExportedAiTools = nil
	aiToolMu.Unlock()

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
		if len(op) == 0 {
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
	if api == nil || !api.ExportAiTool || api.RequestObject == nil {
		return
	}
	aiToolMu.RLock()
	enabled := aiToolExportEnabled
	aiToolMu.RUnlock()
	if !enabled {
		return
	}

	fullPath := joinApiPath(api.BasePath, api.RelativePath)
	openApiPath := ginPathToOpenApi(fullPath)
	name := toolName(api.Method, fullPath)
	schema := buildObjectSchema(api.RequestObject, 3)

	operation := map[string]any{
		"operationId": name,
		"summary":     api.Remark,
		"responses": map[string]any{
			"200": responseObj(api.ResponseObject),
		},
	}
	if schema != nil {
		if isBodyMethod(api.Method) {
			operation["requestBody"] = map[string]any{
				"required": true,
				"content":  map[string]any{"application/json": map[string]any{"schema": schema}},
			}
		} else {
			operation["parameters"] = parametersFromSchema(schema, "query")
		}
	}

	specBytes, _ := json.Marshal(operation)
	inputBytes, _ := json.Marshal(schema)
	tool := &AiTool{
		Name:        name,
		Description: api.Remark,
		Method:      api.Method,
		Path:        openApiPath,
		OpenApiSpec: specBytes,
		InputSchema: inputBytes,
	}
	aiToolMu.Lock()
	if aiToolExportEnabled {
		upsertExportedAiTool(tool)
	}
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
		if schema := buildObjectSchema(respObj, 3); schema != nil {
			resp["content"] = map[string]any{"application/json": map[string]any{"schema": schema}}
		}
	}
	return resp
}

func parametersFromSchema(schema map[string]any, in string) []map[string]any {
	props, _ := schema["properties"].(map[string]any)
	required := toStrSet(schema["required"])
	params := make([]map[string]any, 0, len(props))
	for name, prop := range props {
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

var ginPathParamRe = regexp.MustCompile(`:([a-zA-Z0-9_]+)`)

func joinApiPath(base, rel string) string {
	p := strings.TrimSuffix(base, "/")
	if rel != "" {
		p += "/" + rel
	}
	if p == "" {
		p = "/"
	}
	return p
}

func ginPathToOpenApi(path string) string {
	return ginPathParamRe.ReplaceAllString(path, "{$1}")
}

func toolName(method, path string) string {
	// 只保留 [a-zA-Z0-9_]，其余转下划线，保证可作为 function tool / MCP 工具名
	re := regexp.MustCompile(`[^a-zA-Z0-9]+`)
	return strings.ToLower(strings.Trim(re.ReplaceAllString(path, "_"), "_") + "_" + strings.ToLower(method))
}

func isBodyMethod(method string) bool {
	switch strings.ToUpper(method) {
	case "POST", "PUT", "PATCH":
		return true
	}
	return false
}

// ---- schema builder ----

var timeType = reflect.TypeOf(time.Time{})

// buildObjectSchema 把请求/响应对象构建为 JSON Schema（{"type":"object", ...}）。
func buildObjectSchema(obj any, depth int) map[string]any {
	t := reflect.TypeOf(obj)
	for t != nil && t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct || t == timeType {
		return nil
	}
	return structSchema(t, depth, map[reflect.Type]bool{})
}

// structSchema 构建结构体 schema；visiting 记录递归路径上的类型，防止自引用无限递归。
func structSchema(t reflect.Type, depth int, visiting map[reflect.Type]bool) map[string]any {
	properties := map[string]any{}
	var required []string

	visiting[t] = true
	defer delete(visiting, t)

	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)

		// 匿名嵌入的结构体字段展平到当前层，required 一并合并。
		// 需在 IsExported 判断前处理：嵌入类型本身可能未导出，但其导出字段会被 JSON 提升。
		ft := field.Type
		for ft.Kind() == reflect.Ptr {
			ft = ft.Elem()
		}
		if field.Anonymous && ft.Kind() == reflect.Struct && ft != timeType {
			if !visiting[ft] && depth > 0 {
				embed := structSchema(ft, depth, visiting)
				maps.Copy(properties, embed["properties"].(map[string]any))
				if req, ok := embed["required"].([]string); ok {
					required = append(required, req...)
				}
			}
			continue
		}

		if !field.IsExported() {
			continue
		}

		name := fieldName(field)
		if name == "" || name == "-" {
			continue
		}
		prop := fieldSchema(field.Type, depth, visiting)
		if remark := field.Tag.Get("remark"); remark != "" {
			prop["description"] = remark
		}
		if title := field.Tag.Get("title"); title != "" {
			prop["title"] = title
		}
		properties[name] = prop
		if binding := field.Tag.Get("binding"); strings.Contains(binding, "required") {
			required = append(required, name)
		}
	}

	schema := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

func fieldName(field reflect.StructField) string {
	if tag := field.Tag.Get("form"); tag != "" && tag != "-" {
		return strings.Split(tag, ",")[0]
	}
	if tag := field.Tag.Get("json"); tag != "" && tag != "-" {
		return strings.Split(tag, ",")[0]
	}
	return field.Name
}

func fieldSchema(t reflect.Type, depth int, visiting map[reflect.Type]bool) map[string]any {
	if depth <= 0 {
		return map[string]any{"type": "object"}
	}
	for t.Kind() == reflect.Ptr {
		t = t.Elem()
	}
	if t == timeType {
		return map[string]any{"type": "string", "format": "date-time"}
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		return map[string]any{"type": "array", "items": fieldSchema(t.Elem(), depth-1, visiting)}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": fieldSchema(t.Elem(), depth-1, visiting)}
	case reflect.Struct:
		if visiting[t] { // 自引用：停止递归，留空对象
			return map[string]any{"type": "object"}
		}
		return structSchema(t, depth-1, visiting)
	default:
		return map[string]any{"type": "object"}
	}
}
