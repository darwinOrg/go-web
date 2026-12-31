package wrapper

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/darwinOrg/go-web/schema"
	"github.com/gin-gonic/gin"
)

// AiToolConfig 声明一个接口如何导出为 AI 工具。
//
// 用指针而不是平铺字段的原因：导出与否本身需要「未配置」这个状态，
// 用 nil 表达最直接；同时后续新增声明项不必再往 RequestHolder 上摊平字段。
type AiToolConfig struct {
	// Name 工具名，必填。需自行满足模型侧约束（如 ≤64 字符、[a-zA-Z0-9_-]）。
	// 为空（TrimSpace 后）时该接口不导出。
	Name string

	// Description 面向大模型的工具详细说明，可选，纯空白视为未配置。
	//
	// Remark 是简短接口备注，同时用于慢调用日志与 OpenAPI summary，不适合承载
	// 「何时调用、前置条件、副作用、与相邻工具的差异」这类引导模型选工具的说明；
	// 本字段专用于后者。未配置时回退使用 RequestHolder.Remark（即 api.Remark），
	// 保持与历史行为一致；显式配置时额外写入 OpenAPI operation.description，
	// summary 仍取 Remark。
	// 说明文本会直接进入模型上下文，建议简洁且长度可控（如 ≤ 1024 字符）。
	Description string

	// ReadOnly 声明该接口是否只读（无副作用），供 MCP 客户端做风险提示。
	//
	// 三态：nil = 未声明，消费方按 HTTP 方法推断（通常是 GET 视为只读）；
	// 非 nil = 业务方显式声明，因为只读与否无法从方法可靠推断——
	// POST 可能是纯查询，GET 也可能有副作用。
	ReadOnly *bool
}

// AiTool 描述一个导出给大模型调用的接口工具。
type AiTool struct {
	Name        string // 工具名，取自 RequestApi.AiTool.Name
	Description string // 工具说明，取自 RequestApi.AiTool.Description，未配置时回退为接口备注(RequestHolder.Remark)
	Method      string
	Path        string          // 完整路径，gin 风格参数(:id)已转为 OpenAPI 风格({id})
	OpenApiSpec json.RawMessage // 单接口的 OpenAPI operation 定义
	InputSchema json.RawMessage // 请求参数 JSON Schema，可直接作为 function tool / MCP 工具的 inputSchema

	// ReadOnly 表示该接口是否只读（无副作用），可直接映射到 MCP 的 annotations.readOnlyHint。
	// nil 表示业务方未声明，消费方应自行推断（通常按 HTTP 方法，GET 视为只读）。
	// 显式声明优先于推断：POST 可能是纯查询，GET 也可能有副作用。
	ReadOnly *bool

	// route 原始 gin 路径，作为接口身份的一部分：不同的 gin 路由可能规范化成同一个 OpenAPI 路径
	// （如 /a/:id 与 /a/{id}），不能据此判定为同一接口。
	route string
}

var (
	aiToolMu sync.RWMutex

	// ExportedAiTools 已导出的 AI 工具列表，外部可直接读取。
	// 由 AiTool 非 nil 且 Name 非空的接口自动维护，写入采用 copy-on-write；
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

// AiToolSchemaPath 是引擎默认注册的 AI 工具 schema 接口路径。
const AiToolSchemaPath = "/api/aitool/schemas"

// registerAiToolSchemaRoute 注册 GET /api/aitool/schemas，
// 把当前已导出 AI 工具的 OpenAPI 3.0.3 文档原样返回（字节与 GetOpenApiSchema() 一致）。
//
// 该接口注册在引擎上而非 RequestHolder 处理链上，因此**不经过**登录 / 角色 / 产品校验，
// 任何能访问该服务的人都能拿到接口清单与入参结构。如需鉴权，请在业务侧自行加中间件
// 或改用 NewEngine 之外的引擎自行注册。
//
// 由 NewEngine 自动调用；业务方不要再注册同名路由，否则 gin 会因路由重复而 panic。
func registerAiToolSchemaRoute(e *gin.Engine) {
	e.GET(AiToolSchemaPath, func(c *gin.Context) {
		c.Data(http.StatusOK, "application/json; charset=utf-8", GetOpenApiSchema())
	})
}

// BuildOpenApiSchema 将 AiTool 列表组装为标准 OpenAPI 3.0.3 文档。
func BuildOpenApiSchema(tools []*AiTool) json.RawMessage {
	paths := map[string]map[string]json.RawMessage{}
	for _, tool := range tools {
		if tool == nil || tool.Path == "" || tool.Method == "" {
			continue
		}
		method := strings.ToLower(tool.Method)
		if !openApiOperations[method] {
			continue // 非 OpenAPI 3.0 允许的 operation 键，跳过以免生成非法文档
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
		paths[tool.Path][method] = op
	}
	doc := map[string]any{
		"openapi": "3.0.3",
		"info":    map[string]any{"title": "AI Tools API", "version": "1.0.0"},
		"paths":   paths,
	}
	raw, _ := json.Marshal(doc)
	return raw
}

// openApiOperations OpenAPI 3.0 允许的 operation 键。
var openApiOperations = map[string]bool{
	"get": true, "put": true, "post": true, "delete": true,
	"options": true, "head": true, "patch": true, "trace": true,
}

func exportAiTool(api *RequestApi) {
	if api == nil {
		return
	}
	// 配置即导出开关：未配置或未填名称的接口不导出。
	cfg := cloneAiToolConfig(api.AiTool)
	if cfg == nil {
		return
	}
	baseName := strings.TrimSpace(cfg.Name)
	if baseName == "" {
		return
	}

	// 统一方法大小写，保证接口身份(method+path)判定与导出文档稳定。
	method := strings.ToUpper(strings.TrimSpace(api.Method))
	fullPath := joinApiPath(api.BasePath, api.RelativePath)
	openApiPath, pathParamNames := ginPathToOpenApi(fullPath)
	// body 走 JSON 绑定（json tag），其余方法走 query/form 绑定（form tag）。
	bodyMethod := isBodyMethod(method)
	tagPriority := schema.TagFormFirst
	if bodyMethod {
		tagPriority = schema.TagJsonOnly
	}
	objectSchema := schema.BuildObjectSchemaWithTags(api.RequestObject, schema.DefaultDepth, tagPriority)

	// 工具详细说明：优先取 AiToolConfig.Description，未配置时回退 Remark，
	// 兼容未声明该字段的历史接口。
	description := strings.TrimSpace(cfg.Description)
	explicitDescription := description != ""
	if !explicitDescription {
		description = api.Remark
	}

	operation := map[string]any{
		"operationId": baseName,
		"summary":     api.Remark,
		"responses": map[string]any{
			"200": responseObj(api.ResponseObject),
		},
	}
	// 仅在显式配置时写入 description，保证未配置接口的既有导出文档字节不变。
	if explicitDescription {
		operation["description"] = description
	}

	// 只读声明用 OpenAPI 扩展字段承载（OpenAPI 3 没有 operation 级 readOnly）。
	// 未声明时**不写**该字段，保证既有导出文档字节不变。
	readOnly := cfg.ReadOnly
	if readOnly != nil {
		operation["x-readOnly"] = *readOnly
	}

	// OpenAPI 3 要求路径模板中的每个参数都必须声明；path 参数在前，query 参数在后。
	parameters := pathParameters(pathParamNames)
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
	inputBytes, _ := json.Marshal(inputSchema)

	tool := &AiTool{
		Description: description,
		Method:      method,
		Path:        openApiPath,
		route:       fullPath,
		InputSchema: inputBytes,
		ReadOnly:    readOnly,
	}

	// 名称消歧与去重写入须在同一写锁临界区内完成，避免并发导出同一新接口时重复追加。
	aiToolMu.Lock()
	tool.Name = uniqueToolNameLocked(baseName, tool)
	operation["operationId"] = tool.Name
	tool.OpenApiSpec, _ = json.Marshal(operation)
	upsertExportedAiTool(tool)
	aiToolMu.Unlock()
}

// sameApiIdentity 判断两个工具是否属于同一个接口：方法相同且原始 gin 路由相同。
// 外部构造的工具没有 route，退化到按 OpenAPI 路径比较。
func sameApiIdentity(a, b *AiTool) bool {
	if a == nil || b == nil || a.Method != b.Method {
		return false
	}
	if a.route != "" && b.route != "" {
		return a.route == b.route
	}
	return a.Path == b.Path
}

// uniqueToolNameLocked 在持有 aiToolMu 写锁时计算消歧工具名：
// 同一接口重复导出沿用原名，不同接口撞名时追加 _2、_3 序号。
func uniqueToolNameLocked(name string, tool *AiTool) string {
	used := make(map[string]bool, len(ExportedAiTools))
	for _, existing := range ExportedAiTools {
		if existing == nil {
			continue
		}
		if sameApiIdentity(existing, tool) {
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

// upsertExportedAiTool 按接口身份去重更新；调用方须持有 aiToolMu 写锁。
// 每次复制切片再替换，避免原地修改已暴露给外部的底层数组。
func upsertExportedAiTool(tool *AiTool) {
	updated := make([]*AiTool, len(ExportedAiTools))
	copy(updated, ExportedAiTools)
	for i, existing := range updated {
		if sameApiIdentity(existing, tool) {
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

// isBindableQueryProp 判断属性能否作为 query 参数被 gin 绑定：
// 嵌套对象、结构体数组与类型不确定（any / 自定义序列化）的属性均无法绑定，跳过。
func isBindableQueryProp(prop map[string]any) bool {
	if prop == nil {
		return false
	}
	propType, ok := prop["type"].(string)
	if !ok || propType == "" {
		return false
	}
	switch propType {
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

// cloneBoolPtr 复制三态布尔指针，避免导出工具与调用方共享同一变量：
// 调用方之后修改自己的变量不应影响已导出的工具。
// nil 原样返回，表示"未声明"。
func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

// cloneAiToolConfig 深拷贝 AI 工具配置，避免与调用方共享同一个结构体或指针：
// 业务方常把一份配置复用到多个接口，或注册后再改自己的变量，
// 这些都不应影响已登记的 RequestApi 与已导出的工具。
// nil 原样返回，表示"不导出"。
func cloneAiToolConfig(cfg *AiToolConfig) *AiToolConfig {
	if cfg == nil {
		return nil
	}
	copied := *cfg
	copied.ReadOnly = cloneBoolPtr(cfg.ReadOnly)
	return &copied
}

// ---- path helpers ----

// ginPathParamRe 匹配 gin 的 :param / *param。参数名一直延伸到下一个 '/'（gin 自身规则，
// 名称可含 - . 等字符），不能包含 ':' '*'（gin 注册时会 panic），也排除 '{' '}' 以免生成非法路径模板。
var ginPathParamRe = regexp.MustCompile(`[:*]([^/:*{}]+)`)

// pathParameters 为路径参数生成必填的 path 参数声明（OpenAPI 3 要求路径模板中的每个参数都必须声明）。
func pathParameters(names []string) []map[string]any {
	params := make([]map[string]any, 0, len(names))
	for _, name := range names {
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

// ginPathToOpenApi 把 gin 风格参数(:id、*filepath)转为 OpenAPI 风格({id})，
// 并返回路径参数名（按出现顺序去重）。参数只来自 gin 的通配符，路径中字面量花括号不会被当作参数。
func ginPathToOpenApi(path string) (string, []string) {
	var names []string
	seen := map[string]bool{}
	openApiPath := ginPathParamRe.ReplaceAllStringFunc(path, func(segment string) string {
		name := segment[1:]
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
		return "{" + name + "}"
	})
	return openApiPath, names
}

func isBodyMethod(method string) bool {
	switch strings.ToUpper(method) {
	case "POST", "PUT", "PATCH":
		return true
	}
	return false
}
