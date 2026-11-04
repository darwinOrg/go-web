package wrapper

import (
	"encoding/json"
	"log"
	"os"
	"reflect"
	"regexp"
	"strings"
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

// AiToolStore 存储层抽象，由外部接入方实现（DB、配置中心、MCP 注册中心等）。
type AiToolStore interface {
	Save(tool *AiTool) error
}

// EnableAiToolExport 导出开关：默认读环境变量 ENABLE_AI_TOOL_EXPORT(true/1 时开启)，也可在代码中直接赋值。
var EnableAiToolExport = func() bool {
	v := os.Getenv("ENABLE_AI_TOOL_EXPORT")
	return v == "true" || v == "1"
}()

var aiToolStore AiToolStore

// RegisterAiToolStore 注册存储层实现；若开关已开启，会补导出已注册的接口。
func RegisterAiToolStore(store AiToolStore) {
	aiToolStore = store
	if EnableAiToolExport {
		for _, api := range RequestApis {
			exportAiTool(api)
		}
	}
}

func exportAiTool(api *RequestApi) {
	if aiToolStore == nil || api == nil || api.RequestObject == nil {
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
	if err := aiToolStore.Save(tool); err != nil {
		log.Printf("save ai tool %s to store error: %v", name, err)
	}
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
	return structSchema(t, depth)
}

func structSchema(t reflect.Type, depth int) map[string]any {
	properties := map[string]any{}
	var required []string

	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)
		if !field.IsExported() {
			continue
		}
		name := fieldName(field)
		if name == "" || name == "-" {
			continue
		}
		prop := fieldSchema(field.Type, depth)
		if remark := field.Tag.Get("remark"); remark != "" {
			prop["description"] = remark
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

func fieldSchema(t reflect.Type, depth int) map[string]any {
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
		return map[string]any{"type": "array", "items": fieldSchema(t.Elem(), depth-1)}
	case reflect.Struct:
		return structSchema(t, depth-1)
	default: // map 等：不展开，留空对象
		return map[string]any{"type": "object"}
	}
}
