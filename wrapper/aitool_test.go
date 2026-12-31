package wrapper

import (
	"encoding/json"
	"sync"
	"testing"
	"time"

	dgctx "github.com/darwinOrg/go-common/context"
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

type memAiToolStore struct {
	mu    sync.Mutex
	tools map[string]*AiTool
}

func (s *memAiToolStore) Save(tool *AiTool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tools == nil {
		s.tools = map[string]*AiTool{}
	}
	s.tools[tool.Name] = tool
	return nil
}

func resetAiToolStateForTest(t *testing.T) {
	t.Helper()
	oldStore, oldApis := aiToolStore, RequestApis
	aiToolStore = nil
	RequestApis = nil
	aiToolMu.Lock()
	oldTools := exportedAiTools
	exportedAiTools = map[string]*AiTool{}
	aiToolMu.Unlock()
	t.Cleanup(func() {
		aiToolStore = oldStore
		RequestApis = oldApis
		aiToolMu.Lock()
		exportedAiTools = oldTools
		aiToolMu.Unlock()
	})
}

func TestExportAiToolPost(t *testing.T) {
	resetAiToolStateForTest(t)
	store := &memAiToolStore{}
	RegisterAiToolStore(store)

	exportAiTool(&RequestApi{
		Method:         "POST",
		BasePath:       "/public",
		RelativePath:   "post/:id",
		Remark:         "测试post接口",
		RequestObject:  &aiMockReq{},
		ResponseObject: &aiMockResp{},
		ExportAiTool:   true,
	})

	tool, ok := store.tools["public_post_id_post"]
	if !ok {
		t.Fatalf("tool not saved, saved names: %v", store.tools)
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
	store := &memAiToolStore{}
	RegisterAiToolStore(store)

	exportAiTool(&RequestApi{
		Method:         "GET",
		BasePath:       "/public",
		RelativePath:   "get",
		Remark:         "测试get接口",
		RequestObject:  &aiMockReq{},
		ResponseObject: &aiMockResp{},
		ExportAiTool:   true,
	})

	tool, ok := store.tools["public_get_get"]
	if !ok {
		t.Fatalf("tool not saved, saved names: %v", store.tools)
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

func TestBuildObjectSchemaEnhancements(t *testing.T) {
	schema := buildObjectSchema(&aiEnhancedReq{}, 3)
	props := schema["properties"].(map[string]any)

	// 匿名嵌入展平，required 合并
	token, ok := props["token"].(map[string]any)
	if !ok || token["type"] != "string" || token["description"] != "令牌" || token["title"] != "Token" {
		t.Errorf("embedded token schema wrong: %v", props["token"])
	}
	if required, _ := schema["required"].([]string); len(required) != 1 || required[0] != "token" {
		t.Errorf("embedded required not merged: %v", schema["required"])
	}
	// form tag 优先于 json tag
	if _, ok := props["code"]; !ok {
		t.Errorf("form tag should win over json tag: %v", props)
	}

	self := buildObjectSchema(&aiSelfRef{}, 3)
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

func TestExportAiToolRequiresRegistration(t *testing.T) {
	resetAiToolStateForTest(t)
	store := &memAiToolStore{}

	// 未调用 RegisterAiToolStore 时，即使 ExportAiTool=true 也不导出
	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "disabled",
		RequestObject: &aiMockReq{},
		ExportAiTool:  true,
	})
	var before struct {
		Paths map[string]any `json:"paths"`
	}
	_ = json.Unmarshal(GetOpenApiSchema(), &before)
	if len(store.tools) != 0 || len(before.Paths) != 0 {
		t.Fatalf("export should be disabled before registration, tools=%v schema=%s", store.tools, GetOpenApiSchema())
	}

	// 注册 store 后开启导出，但仅导出 ExportAiTool=true 的接口
	RegisterAiToolStore(store)
	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "private",
		RequestObject: &aiMockReq{},
	})
	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "enabled",
		RequestObject: &aiMockReq{},
		ExportAiTool:  true,
	})
	if len(store.tools) != 1 {
		t.Fatalf("expected only flagged tool exported, got: %v", store.tools)
	}
	if _, ok := store.tools["public_enabled_get"]; !ok {
		t.Fatalf("flagged api should be exported, got: %v", store.tools)
	}

	// 传入 nil 关闭导出，并清空已导出的内存 schema
	RegisterAiToolStore(nil)
	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "after_disable",
		RequestObject: &aiMockReq{},
		ExportAiTool:  true,
	})
	if len(store.tools) != 1 {
		t.Fatalf("export should be disabled after RegisterAiToolStore(nil), got: %v", store.tools)
	}
	var after struct {
		Paths map[string]any `json:"paths"`
	}
	_ = json.Unmarshal(GetOpenApiSchema(), &after)
	if len(after.Paths) != 0 {
		t.Fatalf("schema should be cleared after disabling export, got: %s", GetOpenApiSchema())
	}
}

func TestAppendRequestApiPropagatesExportAiTool(t *testing.T) {
	resetAiToolStateForTest(t)
	store := &memAiToolStore{}
	RegisterAiToolStore(store)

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
	if len(store.tools) != 1 {
		t.Fatalf("expected only 1 exported tool, got: %v", store.tools)
	}
	if _, ok := store.tools["api_exposed_post"]; !ok {
		t.Fatalf("expected api_exposed_post, got: %v", store.tools)
	}
}

func TestRegisterAiToolStoreBackfillOnlyFlagged(t *testing.T) {
	resetAiToolStateForTest(t)

	RequestApis = []*RequestApi{
		{Method: "GET", BasePath: "/public", RelativePath: "a", RequestObject: &aiMockReq{}, ExportAiTool: false},
		{Method: "GET", BasePath: "/public", RelativePath: "b", RequestObject: &aiMockReq{}, ExportAiTool: true},
	}
	store := &memAiToolStore{}
	RegisterAiToolStore(store)
	if len(store.tools) != 1 {
		t.Fatalf("expected only flagged tool backfilled, got: %v", store.tools)
	}
	if _, ok := store.tools["public_b_get"]; !ok {
		t.Fatalf("expected public_b_get, got: %v", store.tools)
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

	RegisterAiToolStore(&memAiToolStore{})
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

func TestAiToolExportConcurrentAccess(t *testing.T) {
	resetAiToolStateForTest(t)
	store := &memAiToolStore{}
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
				RegisterAiToolStore(store)
				exportAiTool(api)
				_ = GetOpenApiSchema()
				RegisterAiToolStore(nil)
			}
		}()
	}
	wg.Wait()
}
