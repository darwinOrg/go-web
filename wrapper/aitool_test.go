package wrapper

import (
	"encoding/json"
	"sort"
	"sync"
	"testing"
	"time"

	dgctx "github.com/darwinOrg/go-common/context"
	"github.com/darwinOrg/go-web/schema"
	"github.com/gin-gonic/gin"
)

type aiInnerReq struct {
	Sex int `json:"sex" remark:"性别"`
}

type aiMockReq struct {
	Name  string      `json:"name" form:"name" binding:"required" remark:"名称"`
	Age   int         `json:"age" remark:"年龄"`
	Tags  []string    `json:"tags"`
	Inner *aiInnerReq `json:"inner"`
}

type aiMockResp struct {
	LogUrl string `json:"logUrl" remark:"日志地址"`
}

type aiEmbedded struct {
	Token string `json:"token" binding:"required" remark:"令牌" title:"Token"`
}

type aiSelfRef struct {
	Name    string         `json:"name"`
	Next    *aiSelfRef     `json:"next"`
	Meta    map[string]int `json:"meta"`
	At      time.Time      `json:"at"`
	private int
}

type aiEnhancedReq struct {
	aiEmbedded
	Code string `form:"code" json:"codeJson" remark:"编码"`
}

func resetAiToolStateForTest(t *testing.T) {
	t.Helper()
	oldApis := RequestApis
	RequestApis = nil
	aiToolMu.Lock()
	oldTools := ExportedAiTools
	ExportedAiTools = nil
	aiToolMu.Unlock()
	t.Cleanup(func() {
		RequestApis = oldApis
		aiToolMu.Lock()
		ExportedAiTools = oldTools
		aiToolMu.Unlock()
	})
}

func exportedAiTool(name string) (*AiTool, bool) {
	aiToolMu.RLock()
	defer aiToolMu.RUnlock()
	for _, tool := range ExportedAiTools {
		if tool != nil && tool.Name == name {
			return tool, true
		}
	}
	return nil, false
}

func exportedAiToolCount() int {
	aiToolMu.RLock()
	defer aiToolMu.RUnlock()
	return len(ExportedAiTools)
}

func TestExportAiToolPost(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{
		Method:         "POST",
		BasePath:       "/public",
		RelativePath:   "post/:id",
		Remark:         "测试post接口",
		RequestObject:  &aiMockReq{},
		ResponseObject: &aiMockResp{},
		ExportAiTool:   true,
	})

	tool, ok := exportedAiTool("public_post_id_post")
	if !ok {
		t.Fatalf("tool not exported, exported names: %v", ExportedAiTools)
	}
	if tool.Path != "/public/post/{id}" {
		t.Errorf("openapi path = %s", tool.Path)
	}
	if tool.Description != "测试post接口" {
		t.Errorf("description = %s", tool.Description)
	}

	var schema map[string]any
	if err := json.Unmarshal(tool.InputSchema, &schema); err != nil {
		t.Fatalf("inputSchema invalid json: %v", err)
	}
	props, _ := schema["properties"].(map[string]any)
	if _, ok := props["name"]; !ok {
		t.Errorf("missing property name, schema: %s", tool.InputSchema)
	}
	if required, _ := schema["required"].([]any); len(required) == 0 || required[0] != "name" {
		t.Errorf("missing required name")
	}
	if inner, ok := props["inner"].(map[string]any); !ok || inner["type"] != "object" {
		t.Errorf("inner nested schema wrong: %v", props["inner"])
	}

	var spec map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &spec); err != nil {
		t.Fatalf("openApiSpec invalid json: %v", err)
	}
	if _, ok := spec["requestBody"]; !ok {
		t.Errorf("POST should have requestBody, spec: %s", tool.OpenApiSpec)
	}
}

func TestExportAiToolGet(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{
		Method:         "GET",
		BasePath:       "/public",
		RelativePath:   "get",
		Remark:         "测试get接口",
		RequestObject:  &aiMockReq{},
		ResponseObject: &aiMockResp{},
		ExportAiTool:   true,
	})

	tool, ok := exportedAiTool("public_get_get")
	if !ok {
		t.Fatalf("tool not exported, exported names: %v", ExportedAiTools)
	}

	var spec map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &spec); err != nil {
		t.Fatalf("openApiSpec invalid json: %v", err)
	}
	params, ok := spec["parameters"].([]any)
	if !ok || len(params) == 0 {
		t.Fatalf("GET should have query parameters, spec: %s", tool.OpenApiSpec)
	}
	found := false
	for _, p := range params {
		if m, _ := p.(map[string]any); m != nil && m["name"] == "name" && m["required"] == true && m["in"] == "query" {
			found = true
		}
	}
	if !found {
		t.Errorf("missing required query param name, params: %v", params)
	}
}

func TestExportAiToolGetSkipsObjectQueryParams(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "query",
		RequestObject: &aiMockReq{},
		ExportAiTool:  true,
	})
	tool, ok := exportedAiTool("public_query_get")
	if !ok {
		t.Fatalf("tool not exported, got: %v", ExportedAiTools)
	}

	var spec map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &spec); err != nil {
		t.Fatalf("invalid spec: %v", err)
	}
	params, _ := spec["parameters"].([]any)
	var names []string
	for _, p := range params {
		if m, _ := p.(map[string]any); m != nil {
			names = append(names, m["name"].(string))
		}
	}
	for _, n := range names {
		if n == "inner" {
			t.Errorf("object-typed property should not become a query param, params: %v", names)
		}
	}
	if !containsStr(names, "name") || !containsStr(names, "tags") {
		t.Errorf("scalar and array query params should be kept, params: %v", names)
	}
}

func containsStr(list []string, target string) bool {
	for _, v := range list {
		if v == target {
			return true
		}
	}
	return false
}

func TestBuildObjectSchemaEnhancements(t *testing.T) {
	objSchema := schema.BuildObjectSchema(&aiEnhancedReq{}, 3)
	props := objSchema["properties"].(map[string]any)

	// 匿名嵌入展平，required 合并
	token, ok := props["token"].(map[string]any)
	if !ok || token["type"] != "string" || token["description"] != "令牌" || token["title"] != "Token" {
		t.Errorf("embedded token schema wrong: %v", props["token"])
	}
	if required, _ := objSchema["required"].([]string); len(required) != 1 || required[0] != "token" {
		t.Errorf("embedded required not merged: %v", objSchema["required"])
	}
	// form tag 优先于 json tag
	if _, ok := props["code"]; !ok {
		t.Errorf("form tag should win over json tag: %v", props)
	}

	self := schema.BuildObjectSchema(&aiSelfRef{}, 3)
	sp := self["properties"].(map[string]any)
	if next, ok := sp["next"].(map[string]any); !ok || next["type"] != "object" {
		t.Errorf("self reference should stop recursion: %v", sp["next"])
	}
	if meta, ok := sp["meta"].(map[string]any); !ok || meta["type"] != "object" {
		t.Errorf("map schema wrong: %v", sp["meta"])
	} else if ap, ok := meta["additionalProperties"].(map[string]any); !ok || ap["type"] != "integer" {
		t.Errorf("map additionalProperties wrong: %v", meta)
	}
	if at, ok := sp["at"].(map[string]any); !ok || at["format"] != "date-time" {
		t.Errorf("time.Time schema wrong: %v", sp["at"])
	}
	if _, ok := sp["private"]; ok {
		t.Errorf("unexported field should be skipped")
	}
}

type aiDeepLeaf struct {
	Value string `json:"value" remark:"深层值"`
}

type aiDeepL5 struct {
	Leaf *aiDeepLeaf `json:"leaf"`
}

type aiDeepL4 struct {
	L5 aiDeepL5 `json:"l5"`
}

type aiDeepL3 struct {
	L4 []aiDeepL4 `json:"l4"`
}

type aiDeepL2 struct {
	L3 *aiDeepL3 `json:"l3"`
}

type aiDeepL1 struct {
	L2 aiDeepL2 `json:"l2"`
}

func nestedSchemaProperty(t *testing.T, root map[string]any, path ...string) map[string]any {
	t.Helper()
	cur := root
	for _, key := range path {
		props, _ := cur["properties"].(map[string]any)
		next, ok := props[key].(map[string]any)
		if !ok {
			t.Fatalf("missing property %q along %v, current schema: %v", key, path, cur)
		}
		if items, ok := next["items"].(map[string]any); ok {
			next = items
		}
		cur = next
	}
	return cur
}

func TestExportAiToolDeepNestedSchema(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{
		Method:         "POST",
		BasePath:       "/public",
		RelativePath:   "deep",
		RequestObject:  &aiDeepL1{},
		ResponseObject: &aiDeepL1{},
		ExportAiTool:   true,
	})

	tool, ok := exportedAiTool("public_deep_post")
	if !ok {
		t.Fatalf("tool not exported, got: %v", ExportedAiTools)
	}

	path := []string{"l2", "l3", "l4", "l5", "leaf", "value"}
	var inputSchema map[string]any
	if err := json.Unmarshal(tool.InputSchema, &inputSchema); err != nil {
		t.Fatalf("inputSchema invalid json: %v", err)
	}
	if leaf := nestedSchemaProperty(t, inputSchema, path...); leaf["type"] != "string" || leaf["description"] != "深层值" {
		t.Errorf("deep request property wrong: %v", leaf)
	}

	var op map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &op); err != nil {
		t.Fatalf("openApiSpec invalid json: %v", err)
	}
	if leaf := deepResponseProperty(t, op, path...); leaf["type"] != "string" || leaf["description"] != "深层值" {
		t.Errorf("deep response property wrong: %v", leaf)
	}
}

func deepResponseProperty(t *testing.T, op map[string]any, path ...string) map[string]any {
	t.Helper()
	responses, _ := op["responses"].(map[string]any)
	resp200, _ := responses["200"].(map[string]any)
	content, _ := resp200["content"].(map[string]any)
	jsonContent, _ := content["application/json"].(map[string]any)
	root, _ := jsonContent["schema"].(map[string]any)
	return nestedSchemaProperty(t, root, path...)
}

func TestExportAiToolWithoutRequestObject(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{
		Method:       "GET",
		BasePath:     "/public",
		RelativePath: "health",
		Remark:       "健康检查",
		ExportAiTool: true,
	})

	tool, ok := exportedAiTool("public_health_get")
	if !ok {
		t.Fatalf("tool without RequestObject should be exported, got: %v", ExportedAiTools)
	}
	var inputSchema map[string]any
	if err := json.Unmarshal(tool.InputSchema, &inputSchema); err != nil {
		t.Fatalf("inputSchema invalid json: %v", err)
	}
	if inputSchema["type"] != "object" {
		t.Errorf("empty input schema wrong: %v", inputSchema)
	}
	var op map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &op); err != nil {
		t.Fatalf("openApiSpec invalid json: %v", err)
	}
	if _, ok := op["parameters"]; ok {
		t.Errorf("no request object should not produce parameters: %v", op)
	}
}

func TestExportAiToolPathNormalizationAndCatchAll(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/api/",
		RelativePath:  "/user/:id",
		RequestObject: &aiMockReq{},
		ExportAiTool:  true,
	})
	tool, ok := exportedAiTool("api_user_id_get")
	if !ok {
		t.Fatalf("normalized path tool not exported, got: %v", ExportedAiTools)
	}
	if tool.Path != "/api/user/{id}" {
		t.Errorf("normalized path = %s", tool.Path)
	}

	exportAiTool(&RequestApi{
		Method:       "GET",
		BasePath:     "/api",
		RelativePath: "files/*filepath",
		ExportAiTool: true,
	})
	tool, ok = exportedAiTool("api_files_filepath_get")
	if !ok {
		t.Fatalf("catch-all tool not exported, got: %v", ExportedAiTools)
	}
	if tool.Path != "/api/files/{filepath}" {
		t.Errorf("catch-all path = %s", tool.Path)
	}
}

func TestExportAiToolQueryParameterOrderStable(t *testing.T) {
	resetAiToolStateForTest(t)

	api := &RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "ordered",
		RequestObject: &aiMockReq{},
		ExportAiTool:  true,
	}
	exportAiTool(api)
	first, ok := exportedAiTool("public_ordered_get")
	if !ok {
		t.Fatalf("tool not exported")
	}
	firstSpec := string(first.OpenApiSpec)
	for i := 0; i < 20; i++ {
		exportAiTool(api)
		cur, _ := exportedAiTool("public_ordered_get")
		if string(cur.OpenApiSpec) != firstSpec {
			t.Fatalf("OpenApiSpec bytes drift on iteration %d:\n%s\n%s", i, firstSpec, cur.OpenApiSpec)
		}
	}

	var spec map[string]any
	if err := json.Unmarshal(first.OpenApiSpec, &spec); err != nil {
		t.Fatalf("invalid spec: %v", err)
	}
	params, _ := spec["parameters"].([]any)
	if len(params) < 2 {
		t.Fatalf("expected multiple query params, got: %v", params)
	}
	var names []string
	for _, p := range params {
		if m, ok := p.(map[string]any); ok {
			names = append(names, m["name"].(string))
		}
	}
	if !sort.StringsAreSorted(names) {
		t.Errorf("query parameter order should be sorted, got: %v", names)
	}
}

func TestExportAiToolOnlyFlaggedAndDedup(t *testing.T) {
	resetAiToolStateForTest(t)
	flagged := &RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "enabled",
		RequestObject: &aiMockReq{},
		ExportAiTool:  true,
	}
	RequestApis = []*RequestApi{
		{Method: "GET", BasePath: "/public", RelativePath: "private", RequestObject: &aiMockReq{}},
		flagged,
	}

	exportAiTool(RequestApis[0])
	if exportedAiToolCount() != 0 {
		t.Fatalf("unflagged api should not be exported, got: %v", ExportedAiTools)
	}

	exportAiTool(flagged)
	if exportedAiToolCount() != 1 {
		t.Fatalf("flagged api should be exported, got: %v", ExportedAiTools)
	}
	if _, ok := exportedAiTool("public_enabled_get"); !ok {
		t.Fatalf("flagged api should be exported, got: %v", ExportedAiTools)
	}

	// 重复导出与 RegisterAiTools 补导出均不产生重复项
	exportAiTool(flagged)
	RegisterAiTools()
	if exportedAiToolCount() != 1 {
		t.Fatalf("expected deduplicated tools, got: %v", ExportedAiTools)
	}
}

func TestAppendRequestApiPropagatesExportAiTool(t *testing.T) {
	resetAiToolStateForTest(t)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("/api")

	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "hidden",
		Remark:       "不导出",
		ExportAiTool: false,
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "exposed",
		Remark:       "导出",
		ExportAiTool: true,
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})

	if len(RequestApis) != 2 {
		t.Fatalf("RequestApis len = %d", len(RequestApis))
	}
	if RequestApis[0].ExportAiTool || !RequestApis[1].ExportAiTool {
		t.Fatalf("ExportAiTool not propagated: %v, %v", RequestApis[0].ExportAiTool, RequestApis[1].ExportAiTool)
	}
	if exportedAiToolCount() != 1 {
		t.Fatalf("expected only 1 exported tool, got: %v", ExportedAiTools)
	}
	if _, ok := exportedAiTool("api_exposed_post"); !ok {
		t.Fatalf("expected api_exposed_post, got: %v", ExportedAiTools)
	}
}

func TestRegisterAiToolsBackfillOnlyFlagged(t *testing.T) {
	resetAiToolStateForTest(t)

	RequestApis = []*RequestApi{
		{Method: "GET", BasePath: "/public", RelativePath: "a", RequestObject: &aiMockReq{}, ExportAiTool: false},
		{Method: "GET", BasePath: "/public", RelativePath: "b", RequestObject: &aiMockReq{}, ExportAiTool: true},
	}
	RegisterAiTools()
	if exportedAiToolCount() != 1 {
		t.Fatalf("expected only flagged tool backfilled, got: %v", ExportedAiTools)
	}
	if _, ok := exportedAiTool("public_b_get"); !ok {
		t.Fatalf("expected public_b_get, got: %v", ExportedAiTools)
	}
}

func TestGetOpenApiSchema(t *testing.T) {
	resetAiToolStateForTest(t)

	raw := GetOpenApiSchema()
	var empty struct {
		Paths map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(raw, &empty); err != nil || len(empty.Paths) != 0 {
		t.Fatalf("expected empty paths, schema: %s, err: %v", raw, err)
	}

	exportAiTool(&RequestApi{
		Method:        "POST",
		BasePath:      "/public",
		RelativePath:  "post/:id",
		Remark:        "测试post接口",
		RequestObject: &aiMockReq{},
		ExportAiTool:  true,
	})
	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "hidden",
		RequestObject: &aiMockReq{},
	})

	raw = GetOpenApiSchema()
	var doc struct {
		OpenAPI string                                `json:"openapi"`
		Paths   map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid openapi schema json: %v", err)
	}
	if doc.OpenAPI != "3.0.3" {
		t.Errorf("openapi = %s", doc.OpenAPI)
	}
	if len(doc.Paths) != 1 {
		t.Fatalf("expected only 1 exported path, schema: %s", raw)
	}
	op, ok := doc.Paths["/public/post/{id}"]["post"]
	if !ok {
		t.Fatalf("missing exported operation, schema: %s", raw)
	}
	var spec map[string]any
	if err := json.Unmarshal(op, &spec); err != nil || spec["operationId"] != "public_post_id_post" {
		t.Errorf("operation wrong: %s, err: %v", op, err)
	}
}

func TestBuildOpenApiSchemaToleratesInvalidSpec(t *testing.T) {
	raw := BuildOpenApiSchema([]*AiTool{
		{Name: "bad", Method: "GET", Path: "/bad", OpenApiSpec: json.RawMessage(`{invalid`)},
	})
	var doc struct {
		OpenAPI string                                `json:"openapi"`
		Paths   map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("schema should stay valid json, got: %s, err: %v", raw, err)
	}
	op, ok := doc.Paths["/bad"]["get"]
	if !ok || !json.Valid(op) {
		t.Fatalf("invalid spec should fall back to default operation, got: %s", raw)
	}
}

func TestAiToolExportConcurrentAccess(t *testing.T) {
	resetAiToolStateForTest(t)
	api := &RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "concurrent",
		RequestObject: &aiMockReq{},
		ExportAiTool:  true,
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				RegisterAiTools()
				exportAiTool(api)
				_ = GetOpenApiSchema()
			}
		}()
	}
	wg.Wait()
}
