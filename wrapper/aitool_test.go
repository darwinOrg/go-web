package wrapper

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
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
		AiTool:         &AiToolConfig{Name: "public_post_id_post"},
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
		AiTool:         &AiToolConfig{Name: "public_get_get"},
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

type aiTagPriorityReq struct {
	Code string `form:"codeForm" json:"codeJson"`
}

type aiTagPriorityResp struct {
	Out string `form:"outForm" json:"outJson"`
}

func TestExportAiToolSchemaTagsMatchBinding(t *testing.T) {
	resetAiToolStateForTest(t)

	// POST：body 与响应均为 JSON 绑定，应使用 json tag 名
	exportAiTool(&RequestApi{
		Method:         "POST",
		BasePath:       "/public",
		RelativePath:   "tag",
		RequestObject:  &aiTagPriorityReq{},
		ResponseObject: &aiTagPriorityResp{},
		AiTool:         &AiToolConfig{Name: "public_tag_post"},
	})
	tool, ok := exportedAiTool("public_tag_post")
	if !ok {
		t.Fatalf("tool not exported, got: %v", ExportedAiTools)
	}
	var input map[string]any
	if err := json.Unmarshal(tool.InputSchema, &input); err != nil {
		t.Fatalf("invalid input schema: %v", err)
	}
	props, _ := input["properties"].(map[string]any)
	if _, ok := props["codeJson"]; !ok {
		t.Errorf("body schema should use json tag name: %s", tool.InputSchema)
	}
	if _, ok := props["codeForm"]; ok {
		t.Errorf("body schema should not use form tag name: %s", tool.InputSchema)
	}
	var op map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &op); err != nil {
		t.Fatalf("invalid spec: %v", err)
	}
	if leaf := deepResponseProperty(t, op, "outJson"); leaf["type"] != "string" {
		t.Errorf("response schema should use json tag name: %s", tool.OpenApiSpec)
	}

	// GET：query 走 form 绑定，应使用 form tag 名
	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "tag",
		RequestObject: &aiTagPriorityReq{},
		AiTool:        &AiToolConfig{Name: "public_tag_get"},
	})
	getTool, ok := exportedAiTool("public_tag_get")
	if !ok {
		t.Fatalf("get tool not exported, got: %v", ExportedAiTools)
	}
	var getSpec map[string]any
	if err := json.Unmarshal(getTool.OpenApiSpec, &getSpec); err != nil {
		t.Fatalf("invalid spec: %v", err)
	}
	if findParamMap(t, getSpec, "codeForm", "query") == nil {
		t.Errorf("query param should use form tag name: %s", getTool.OpenApiSpec)
	}
	if findParamMap(t, getSpec, "codeJson", "query") != nil {
		t.Errorf("query param should not use json tag name: %s", getTool.OpenApiSpec)
	}
}

func TestExportAiToolDeclaresPathParameters(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{
		Method:        "POST",
		BasePath:      "/public",
		RelativePath:  "post/:id",
		RequestObject: &aiMockReq{},
		AiTool:        &AiToolConfig{Name: "public_post_id_post"},
	})
	tool, ok := exportedAiTool("public_post_id_post")
	if !ok {
		t.Fatalf("tool not exported, got: %v", ExportedAiTools)
	}

	var spec map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &spec); err != nil {
		t.Fatalf("invalid spec: %v", err)
	}
	if _, ok := spec["requestBody"]; !ok {
		t.Errorf("body method should keep requestBody, spec: %s", tool.OpenApiSpec)
	}
	idParam := findParamMap(t, spec, "id", "path")
	if idParam == nil || idParam["required"] != true {
		t.Errorf("path param id should be declared as required, spec: %s", tool.OpenApiSpec)
	}

	// GET 同时包含 path 参数与 query 参数
	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "detail/:id/sub/:subId",
		RequestObject: &aiMockReq{},
		AiTool:        &AiToolConfig{Name: "public_detail_id_sub_subid_get"},
	})
	detailTool, ok := exportedAiTool("public_detail_id_sub_subid_get")
	if !ok {
		t.Fatalf("detail tool not exported, got: %v", ExportedAiTools)
	}
	var detailSpec map[string]any
	if err := json.Unmarshal(detailTool.OpenApiSpec, &detailSpec); err != nil {
		t.Fatalf("invalid spec: %v", err)
	}
	for _, name := range []string{"id", "subId"} {
		if p := findParamMap(t, detailSpec, name, "path"); p == nil || p["required"] != true {
			t.Errorf("path param %s missing or not required, spec: %s", name, detailTool.OpenApiSpec)
		}
	}
	if findParamMap(t, detailSpec, "name", "query") == nil {
		t.Errorf("query params should be kept alongside path params: %s", detailTool.OpenApiSpec)
	}
}

func findParamMap(t *testing.T, spec map[string]any, name, in string) map[string]any {
	t.Helper()
	params, _ := spec["parameters"].([]any)
	for _, p := range params {
		m, _ := p.(map[string]any)
		if m != nil && m["name"] == name && m["in"] == in {
			return m
		}
	}
	return nil
}

func TestExportAiToolInputSchemaCoversBindableInput(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{
		Method:        "POST",
		BasePath:      "/public",
		RelativePath:  "post/:id",
		RequestObject: &aiMockReq{},
		AiTool:        &AiToolConfig{Name: "public_post_id_post"},
	})
	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "detail/:id/sub/:subId",
		RequestObject: &aiMockReq{},
		AiTool:        &AiToolConfig{Name: "public_detail_id_sub_subid_get"},
	})
	exportAiTool(&RequestApi{
		Method:        "DELETE",
		BasePath:      "/public",
		RelativePath:  "item/:id",
		RequestObject: nil,
		AiTool:        &AiToolConfig{Name: "public_item_id_delete"},
	})

	cases := []struct {
		name     string
		tool     string
		props    map[string]bool // 应出现的属性
		absent   []string        // 不应出现的属性
		required []string
	}{
		{"body 方法合并 body 字段与路径参数", "public_post_id_post",
			map[string]bool{"id": true, "name": true, "inner": true}, nil, []string{"name", "id"}},
		{"query 方法只保留可绑定字段并包含路径参数", "public_detail_id_sub_subid_get",
			map[string]bool{"id": true, "subId": true, "name": true, "tags": true}, []string{"inner"}, []string{"name", "id", "subId"}},
		{"无请求体接口仅含路径参数", "public_item_id_delete",
			map[string]bool{"id": true}, []string{"name"}, []string{"id"}},
	}
	for _, c := range cases {
		tool, ok := exportedAiTool(c.tool)
		if !ok {
			t.Fatalf("%s: tool not exported, got: %v", c.name, ExportedAiTools)
		}
		var input struct {
			Properties map[string]any `json:"properties"`
			Required   []string       `json:"required"`
		}
		if err := json.Unmarshal(tool.InputSchema, &input); err != nil {
			t.Fatalf("%s: invalid input schema: %v", c.name, err)
		}
		for name := range c.props {
			if _, ok := input.Properties[name]; !ok {
				t.Errorf("%s: input schema missing %q: %s", c.name, name, tool.InputSchema)
			}
		}
		for _, name := range c.absent {
			if _, ok := input.Properties[name]; ok {
				t.Errorf("%s: input schema should not contain %q: %s", c.name, name, tool.InputSchema)
			}
		}
		if strings.Join(input.Required, ",") != strings.Join(c.required, ",") {
			t.Errorf("%s: required = %v, want %v", c.name, input.Required, c.required)
		}
		// 路径参数为必填字符串
		if p, ok := input.Properties["id"].(map[string]any); !ok || p["type"] != "string" {
			t.Errorf("%s: path param should be a string property: %s", c.name, tool.InputSchema)
		}
	}
}

func TestExportAiToolNameCollisionKeepsBothApis(t *testing.T) {
	resetAiToolStateForTest(t)

	dashApi := &RequestApi{Method: "GET", BasePath: "/user-info", AiTool: &AiToolConfig{Name: "user_info_get"}}
	underscoreApi := &RequestApi{Method: "GET", BasePath: "/user_info", AiTool: &AiToolConfig{Name: "user_info_get"}}
	exportAiTool(dashApi)
	exportAiTool(underscoreApi)

	if exportedAiToolCount() != 2 {
		t.Fatalf("colliding names should not drop an api, got: %v", ExportedAiTools)
	}
	first, ok := exportedAiTool("user_info_get")
	if !ok {
		t.Fatalf("first tool missing, got: %v", ExportedAiTools)
	}
	second, ok := exportedAiTool("user_info_get_2")
	if !ok {
		t.Fatalf("second tool should get a disambiguated name, got: %v", ExportedAiTools)
	}
	if first.Path != "/user-info" || second.Path != "/user_info" {
		t.Errorf("paths wrong: %s, %s", first.Path, second.Path)
	}

	// 重复导出同名接口时名称保持稳定，且不新增条目
	exportAiTool(dashApi)
	exportAiTool(underscoreApi)
	if exportedAiToolCount() != 2 {
		t.Fatalf("re-export should not duplicate tools, got: %v", ExportedAiTools)
	}
	if _, ok := exportedAiTool("user_info_get"); !ok {
		t.Errorf("name should stay stable on re-export, got: %v", ExportedAiTools)
	}

	raw := GetOpenApiSchema()
	var doc struct {
		Paths map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid schema: %v", err)
	}
	if len(doc.Paths) != 2 {
		t.Errorf("both paths should be present in schema: %s", raw)
	}
}

type aiArrayReq struct {
	InnerList []aiInnerReq `json:"innerList"`
	Name      string       `json:"name"`
}

func TestExportAiToolGetSkipsStructArrayQueryParams(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "array",
		RequestObject: &aiArrayReq{},
		AiTool:        &AiToolConfig{Name: "public_array_get"},
	})
	tool, ok := exportedAiTool("public_array_get")
	if !ok {
		t.Fatalf("tool not exported, got: %v", ExportedAiTools)
	}
	var spec map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &spec); err != nil {
		t.Fatalf("invalid spec: %v", err)
	}
	if findParamMap(t, spec, "innerList", "query") != nil {
		t.Errorf("struct array should not become a query param, spec: %s", tool.OpenApiSpec)
	}
	if findParamMap(t, spec, "name", "query") == nil {
		t.Errorf("scalar query param should be kept, spec: %s", tool.OpenApiSpec)
	}
}

func TestExportAiToolGetSkipsObjectQueryParams(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "query",
		RequestObject: &aiMockReq{},
		AiTool:        &AiToolConfig{Name: "public_query_get"},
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
		AiTool:         &AiToolConfig{Name: "public_deep_post"},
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
		AiTool:       &AiToolConfig{Name: "public_health_get"},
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
		AiTool:        &AiToolConfig{Name: "api_user_id_get"},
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
		AiTool:       &AiToolConfig{Name: "api_files_filepath_get"},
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
		AiTool:        &AiToolConfig{Name: "public_ordered_get"},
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

func TestExportAiToolOnlyNamedAndDedup(t *testing.T) {
	resetAiToolStateForTest(t)
	named := &RequestApi{
		Method:        "GET",
		BasePath:      "/public",
		RelativePath:  "enabled",
		RequestObject: &aiMockReq{},
		AiTool:        &AiToolConfig{Name: "public_enabled_get"},
	}
	RequestApis = []*RequestApi{
		{Method: "GET", BasePath: "/public", RelativePath: "private", RequestObject: &aiMockReq{}},
		named,
	}

	exportAiTool(RequestApis[0])
	if exportedAiToolCount() != 0 {
		t.Fatalf("api without tool name should not be exported, got: %v", ExportedAiTools)
	}

	exportAiTool(named)
	if exportedAiToolCount() != 1 {
		t.Fatalf("named api should be exported, got: %v", ExportedAiTools)
	}
	if _, ok := exportedAiTool("public_enabled_get"); !ok {
		t.Fatalf("named api should be exported, got: %v", ExportedAiTools)
	}

	// 重复导出不产生重复项
	exportAiTool(named)
	if exportedAiToolCount() != 1 {
		t.Fatalf("expected deduplicated tools, got: %v", ExportedAiTools)
	}
}

func TestAppendRequestApiPropagatesAiToolConfig(t *testing.T) {
	resetAiToolStateForTest(t)

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("/api")

	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "hidden",
		Remark:       "不导出",

		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "exposed",
		Remark:       "导出",
		AiTool:       &AiToolConfig{Name: "api_exposed_post"},
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})

	if len(RequestApis) != 2 {
		t.Fatalf("RequestApis len = %d", len(RequestApis))
	}
	if RequestApis[0].AiTool != nil {
		t.Fatalf("未配置的接口不应带 AiTool: %+v", RequestApis[0].AiTool)
	}
	if got := RequestApis[1].AiTool; got == nil || got.Name != "api_exposed_post" {
		t.Fatalf("AiTool 未透传: %+v", got)
	}
	if exportedAiToolCount() != 1 {
		t.Fatalf("expected only 1 exported tool, got: %v", ExportedAiTools)
	}
	if _, ok := exportedAiTool("api_exposed_post"); !ok {
		t.Fatalf("expected api_exposed_post, got: %v", ExportedAiTools)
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
		AiTool:        &AiToolConfig{Name: "public_post_id_post"},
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
		AiTool:        &AiToolConfig{Name: "public_concurrent_get"},
	}

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 50; j++ {
				exportAiTool(api)
				_ = GetOpenApiSchema()
			}
		}()
	}
	wg.Wait()

	// 并发导出同一接口应去重为 1 个工具（名称消歧与写入在同一临界区内）
	if got := exportedAiToolCount(); got != 1 {
		t.Fatalf("concurrent export of the same API should dedupe to 1, got: %d", got)
	}
}

// ---- gin 参数名 / 字面花括号 / 方法大小写 / query 可绑定性 ----

func TestExportAiToolGinParamNamesWithSpecialChars(t *testing.T) {
	resetAiToolStateForTest(t)

	// gin 的参数名一直延伸到下一个 '/'，可包含 - . 等字符
	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/api",
		RelativePath:  "users/:user-id/roles/:role.id",
		RequestObject: &aiMockReq{},
		AiTool:        &AiToolConfig{Name: "api_users_user_id_roles_role_id_get"},
	})

	tool, ok := exportedAiTool("api_users_user_id_roles_role_id_get")
	if !ok {
		t.Fatalf("tool not exported, got: %v", ExportedAiTools)
	}
	if tool.Path != "/api/users/{user-id}/roles/{role.id}" {
		t.Errorf("path = %s, want /api/users/{user-id}/roles/{role.id}", tool.Path)
	}

	var spec map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &spec); err != nil {
		t.Fatalf("invalid spec: %v", err)
	}
	for _, name := range []string{"user-id", "role.id"} {
		if p := findParamMap(t, spec, name, "path"); p == nil || p["required"] != true {
			t.Errorf("path param %q missing or not required, spec: %s", name, tool.OpenApiSpec)
		}
	}
}

func TestExportAiToolIgnoresLiteralBraces(t *testing.T) {
	resetAiToolStateForTest(t)

	// gin 不把 {id} 当作路径参数，导出时也不应声明
	exportAiTool(&RequestApi{
		Method:       "GET",
		BasePath:     "/api",
		RelativePath: "lit/{id}",
		AiTool:       &AiToolConfig{Name: "api_lit_id_get"},
	})

	tool, ok := exportedAiTool("api_lit_id_get")
	if !ok {
		t.Fatalf("tool not exported, got: %v", ExportedAiTools)
	}
	if tool.Path != "/api/lit/{id}" {
		t.Errorf("path = %s", tool.Path)
	}
	var spec map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &spec); err != nil {
		t.Fatalf("invalid spec: %v", err)
	}
	if _, ok := spec["parameters"]; ok {
		t.Errorf("literal braces must not produce path parameters, spec: %s", tool.OpenApiSpec)
	}
}

func TestExportAiToolMethodCaseNormalized(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{Method: "get", BasePath: "/api", RelativePath: "case", AiTool: &AiToolConfig{Name: "api_case_get"}})
	exportAiTool(&RequestApi{Method: "GET", BasePath: "/api", RelativePath: "case", AiTool: &AiToolConfig{Name: "api_case_get"}})

	if got := exportedAiToolCount(); got != 1 {
		t.Fatalf("same api with different method case should dedupe, got %d", got)
	}
	tool, ok := exportedAiTool("api_case_get")
	if !ok {
		t.Fatalf("tool not exported, got: %v", ExportedAiTools)
	}
	if tool.Method != "GET" {
		t.Errorf("method should be normalized to upper case, got %s", tool.Method)
	}
}

type aiUnconstrainedReq struct {
	Any   any             `json:"any"`
	Raw   json.RawMessage `json:"raw"`
	Plain string          `json:"plain"`
}

func TestExportAiToolSkipsUnconstrainedQueryProps(t *testing.T) {
	resetAiToolStateForTest(t)

	exportAiTool(&RequestApi{
		Method:        "GET",
		BasePath:      "/api",
		RelativePath:  "unconstrained",
		RequestObject: &aiUnconstrainedReq{},
		AiTool:        &AiToolConfig{Name: "api_unconstrained_get"},
	})

	tool, ok := exportedAiTool("api_unconstrained_get")
	if !ok {
		t.Fatalf("tool not exported, got: %v", ExportedAiTools)
	}
	var spec map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &spec); err != nil {
		t.Fatalf("invalid spec: %v", err)
	}
	for _, name := range []string{"any", "raw"} {
		if findParamMap(t, spec, name, "query") != nil {
			t.Errorf("unconstrained prop %q should not become a query param, spec: %s", name, tool.OpenApiSpec)
		}
	}
	if findParamMap(t, spec, "plain", "query") == nil {
		t.Errorf("typed query param should be kept, spec: %s", tool.OpenApiSpec)
	}

	var input map[string]any
	if err := json.Unmarshal(tool.InputSchema, &input); err != nil {
		t.Fatalf("invalid input schema: %v", err)
	}
	props, _ := input["properties"].(map[string]any)
	for _, name := range []string{"any", "raw"} {
		if _, ok := props[name]; ok {
			t.Errorf("input schema should not expose unbindable query prop %q: %s", name, tool.InputSchema)
		}
	}
}

func TestExportAiToolUsesExplicitNameVerbatim(t *testing.T) {
	resetAiToolStateForTest(t)

	// 工具名完全由 AiTool.Name 决定：不受路径 / 方法派生影响，也不会被改写大小写或字符
	exportAiTool(&RequestApi{
		Method:       "GET",
		BasePath:     "/api",
		RelativePath: "a/very/long/path/that/would/exceed/the/provider/tool/name/limit/:id",
		AiTool:       &AiToolConfig{Name: "Get-User-Profile"},
	})

	tool, ok := exportedAiTool("Get-User-Profile")
	if !ok {
		t.Fatalf("explicit tool name should be used verbatim, got: %v", ExportedAiTools)
	}
	if tool.Path != "/api/a/very/long/path/that/would/exceed/the/provider/tool/name/limit/{id}" {
		t.Errorf("path = %s", tool.Path)
	}
	var spec map[string]any
	if err := json.Unmarshal(tool.OpenApiSpec, &spec); err != nil {
		t.Fatalf("invalid spec: %v", err)
	}
	if spec["operationId"] != "Get-User-Profile" {
		t.Errorf("operationId = %v, want Get-User-Profile", spec["operationId"])
	}

	// 根路径同样按显式名称导出
	exportAiTool(&RequestApi{Method: "GET", AiTool: &AiToolConfig{Name: "root"}})
	if root, ok := exportedAiTool("root"); !ok || root.Path != "/" {
		t.Fatalf("root path tool wrong: %v", ExportedAiTools)
	}
}

func TestExportAiToolSkipsBlankName(t *testing.T) {
	resetAiToolStateForTest(t)

	// 空白名称视为未指定，不导出
	exportAiTool(&RequestApi{Method: "GET", BasePath: "/api", RelativePath: "blank"})
	exportAiTool(&RequestApi{Method: "GET", BasePath: "/api", RelativePath: "blank2", AiTool: &AiToolConfig{Name: "   "}})

	if got := exportedAiToolCount(); got != 0 {
		t.Fatalf("blank tool name should not export, got %d: %v", got, ExportedAiTools)
	}

	// 名称首尾空白会被去掉
	exportAiTool(&RequestApi{Method: "GET", BasePath: "/api", RelativePath: "trim", AiTool: &AiToolConfig{Name: "  trimmed  "}})
	if _, ok := exportedAiTool("trimmed"); !ok {
		t.Fatalf("tool name should be trimmed, got: %v", ExportedAiTools)
	}
}

func TestBuildOpenApiSchemaSkipsInvalidMethod(t *testing.T) {
	raw := BuildOpenApiSchema([]*AiTool{
		{Name: "bad", Method: "FOO", Path: "/bad"},
		{Name: "ok", Method: "GET", Path: "/ok"},
	})
	var doc struct {
		Paths map[string]map[string]json.RawMessage `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("invalid schema: %v, %s", err, raw)
	}
	if _, ok := doc.Paths["/bad"]; ok {
		t.Errorf("invalid method should not produce an operation key: %s", raw)
	}
	if _, ok := doc.Paths["/ok"]["get"]; !ok {
		t.Errorf("valid method should be kept: %s", raw)
	}
}

func TestExportAiToolKeepsDistinctRoutesWithSameOpenApiPath(t *testing.T) {
	resetAiToolStateForTest(t)

	// gin 允许参数路由与字面花括号路由共存，但两者规范化后的 OpenAPI 路径相同
	paramApi := &RequestApi{Method: "GET", BasePath: "/a", RelativePath: ":id", AiTool: &AiToolConfig{Name: "a_id_get"}}
	litApi := &RequestApi{Method: "GET", BasePath: "/a", RelativePath: "{id}", AiTool: &AiToolConfig{Name: "a_id_get"}}
	exportAiTool(paramApi)
	exportAiTool(litApi)

	if got := exportedAiToolCount(); got != 2 {
		t.Fatalf("distinct gin routes must not overwrite each other, got %d: %v", got, ExportedAiTools)
	}
	paramTool, ok := exportedAiTool("a_id_get")
	if !ok {
		t.Fatalf("param route tool missing, got: %v", ExportedAiTools)
	}
	if paramTool.Path != "/a/{id}" {
		t.Errorf("param route path = %s", paramTool.Path)
	}
	litTool, ok := exportedAiTool("a_id_get_2")
	if !ok {
		t.Fatalf("literal route tool should be disambiguated, got: %v", ExportedAiTools)
	}
	if litTool.Path != "/a/{id}" {
		t.Errorf("literal route path = %s", litTool.Path)
	}

	// 重复导出仍按原始路由去重
	exportAiTool(paramApi)
	exportAiTool(litApi)
	if got := exportedAiToolCount(); got != 2 {
		t.Fatalf("re-export should not duplicate, got %d", got)
	}
}

// ---- 默认 schema 接口：GET /api/aitool/schemas ----

func TestNewEngineRegistersAiToolSchemaRoute(t *testing.T) {
	resetAiToolStateForTest(t)
	gin.SetMode(gin.TestMode)

	// 不带中间件构造，避免依赖 monitor 等外部初始化。
	engine := NewEngine()

	// 无导出工具时 paths 应为空对象。
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, AiToolSchemaPath, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Errorf("Content-Type = %q", ct)
	}
	var empty struct {
		OpenAPI string         `json:"openapi"`
		Paths   map[string]any `json:"paths"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &empty); err != nil {
		t.Fatalf("响应不是合法 JSON: %v (%s)", err, w.Body.String())
	}
	if empty.OpenAPI != "3.0.3" || len(empty.Paths) != 0 {
		t.Errorf("无工具时应返回空 paths: %s", w.Body.String())
	}

	// 导出工具后，接口内容必须与 GetOpenApiSchema() 字节一致。
	group := engine.Group("/api")
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "exposed",
		Remark:       "导出",
		AiTool:       &AiToolConfig{Name: "route_exposed_post"},
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})

	w = httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, AiToolSchemaPath, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if got, want := w.Body.String(), string(GetOpenApiSchema()); got != want {
		t.Errorf("响应与 GetOpenApiSchema() 不一致:\n got: %s\nwant: %s", got, want)
	}
	if !strings.Contains(w.Body.String(), "/api/exposed") {
		t.Errorf("响应未包含已导出接口: %s", w.Body.String())
	}

	// 只注册 GET：其它方法应命中 NoMethod(405)，而不是被当作合法路由。
	w = httptest.NewRecorder()
	engine.ServeHTTP(w, httptest.NewRequest(http.MethodPost, AiToolSchemaPath, nil))
	if w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST 状态码 = %d, want 405", w.Code)
	}
}

func TestDefaultEngineRegistersAiToolSchemaRoute(t *testing.T) {
	resetAiToolStateForTest(t)
	gin.SetMode(gin.TestMode)

	// DefaultEngine 会带上默认中间件（含 Monitor），此处只验证路由已注册。
	engine := DefaultEngine()
	var found bool
	for _, r := range engine.Routes() {
		if r.Method == http.MethodGet && r.Path == AiToolSchemaPath {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("DefaultEngine 未注册 %s %s，实际路由: %v", http.MethodGet, AiToolSchemaPath, engine.Routes())
	}
}

// ---- AI 工具配置：AiToolConfig ----

func TestAiToolReadOnlyPropagation(t *testing.T) {
	resetAiToolStateForTest(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("/api")

	readOnlyTrue := true
	readOnlyFalse := false

	// 1) 显式声明只读
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "ro_true",
		Remark:       "只读",
		AiTool:       &AiToolConfig{Name: "ro_true_post", ReadOnly: &readOnlyTrue},
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})
	// 2) 显式声明非只读
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "ro_false",
		Remark:       "非只读",
		AiTool:       &AiToolConfig{Name: "ro_false_post", ReadOnly: &readOnlyFalse},
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})
	// 3) 配置了工具名但未声明只读
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "ro_unset",
		Remark:       "未声明",
		AiTool:       &AiToolConfig{Name: "ro_unset_post"},
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})

	// RequestApi 侧应原样透传三态。
	if got := RequestApis[0].AiTool; got == nil || got.ReadOnly == nil || *got.ReadOnly != true {
		t.Errorf("RequestApi[0] ReadOnly = %+v, want true", got)
	}
	if got := RequestApis[1].AiTool; got == nil || got.ReadOnly == nil || *got.ReadOnly != false {
		t.Errorf("RequestApi[1] ReadOnly = %+v, want false", got)
	}
	if got := RequestApis[2].AiTool; got == nil || got.ReadOnly != nil {
		t.Errorf("RequestApi[2] ReadOnly = %+v, want nil", got)
	}

	// AiTool 侧同样保留三态。
	for name, want := range map[string]*bool{
		"ro_true_post":  &readOnlyTrue,
		"ro_false_post": &readOnlyFalse,
		"ro_unset_post": nil,
	} {
		tool, ok := exportedAiTool(name)
		if !ok {
			t.Fatalf("工具 %s 未导出", name)
		}
		if want == nil {
			if tool.ReadOnly != nil {
				t.Errorf("%s ReadOnly = %v, want nil", name, *tool.ReadOnly)
			}
			continue
		}
		if tool.ReadOnly == nil || *tool.ReadOnly != *want {
			t.Errorf("%s ReadOnly = %v, want %v", name, tool.ReadOnly, *want)
		}
	}

	// OpenApiSpec：声明时写 x-readOnly，未声明时完全不写（保证既有文档字节不变）。
	specTrue, _ := exportedAiTool("ro_true_post")
	if !strings.Contains(string(specTrue.OpenApiSpec), `"x-readOnly":true`) {
		t.Errorf("显式只读应写入 x-readOnly: %s", specTrue.OpenApiSpec)
	}
	specFalse, _ := exportedAiTool("ro_false_post")
	if !strings.Contains(string(specFalse.OpenApiSpec), `"x-readOnly":false`) {
		t.Errorf("显式非只读应写入 x-readOnly: %s", specFalse.OpenApiSpec)
	}
	specUnset, _ := exportedAiTool("ro_unset_post")
	if strings.Contains(string(specUnset.OpenApiSpec), "x-readOnly") {
		t.Errorf("未声明时不应出现 x-readOnly: %s", specUnset.OpenApiSpec)
	}
}

func TestAiToolConfigNotAliasedWithCaller(t *testing.T) {
	resetAiToolStateForTest(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()

	flag := true
	cfg := &AiToolConfig{Name: "alias_post", ReadOnly: &flag}
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  engine.Group("/api"),
		RelativePath: "alias",
		Remark:       "别名测试",
		AiTool:       cfg,
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})

	// 调用方注册后修改自己的变量与结构体字段，不应影响已登记的 RequestApi 与已导出的工具。
	flag = false
	cfg.Name = "mutated_post"
	cfg.ReadOnly = &flag

	tool, ok := exportedAiTool("alias_post")
	if !ok {
		t.Fatal("工具未导出")
	}
	if tool.ReadOnly == nil || *tool.ReadOnly != true {
		t.Errorf("ReadOnly 被调用方变量污染: %v", tool.ReadOnly)
	}
	if got := RequestApis[0].AiTool; got == nil || got.Name != "alias_post" || got.ReadOnly == nil || *got.ReadOnly != true {
		t.Errorf("RequestApi 被调用方变量污染: %+v", got)
	}
	if _, ok := exportedAiTool("mutated_post"); ok {
		t.Error("调用方修改配置不应产生新工具")
	}
}

func TestAiToolConfigSharedAcrossApisIsIndependent(t *testing.T) {
	resetAiToolStateForTest(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("/api")

	// 同一份配置复用到多个接口时必须各自独立，否则改一个会串到另一个。
	cfg := &AiToolConfig{Name: "shared_post"}
	for _, p := range []string{"s1", "s2"} {
		Post(&RequestHolder[aiMockReq, *aiMockResp]{
			RouterGroup:  group,
			RelativePath: p,
			Remark:       "共享配置",
			AiTool:       cfg,
			BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
				return &aiMockResp{}
			},
		})
	}

	if len(RequestApis) != 2 {
		t.Fatalf("RequestApis len = %d", len(RequestApis))
	}
	if RequestApis[0].AiTool == RequestApis[1].AiTool {
		t.Fatal("两个接口不应共享同一个配置指针")
	}
	RequestApis[0].AiTool.Name = "changed"
	if RequestApis[1].AiTool.Name != "shared_post" {
		t.Errorf("修改一个接口的配置影响了另一个: %q", RequestApis[1].AiTool.Name)
	}
}

func TestAiToolConfigNilMeansNotExported(t *testing.T) {
	resetAiToolStateForTest(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("/api")

	// AiTool 为 nil：不导出。
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "nil_cfg",
		Remark:       "不导出",
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})
	// AiTool 非 nil 但 Name 为空：同样不导出。
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "empty_name",
		Remark:       "不导出",
		AiTool:       &AiToolConfig{ReadOnly: boolPtrForTest(true)},
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})

	if got := exportedAiToolCount(); got != 0 {
		t.Fatalf("nil 配置与空名称都不应导出，实际 %d 个: %v", got, ExportedAiTools)
	}
	if RequestApis[0].AiTool != nil {
		t.Errorf("nil 配置应保持 nil，实际 %+v", RequestApis[0].AiTool)
	}
	if RequestApis[1].AiTool == nil {
		t.Error("非 nil 配置应被登记到 RequestApi")
	}
}

func boolPtrForTest(v bool) *bool { return &v }

// ---- 工具详细描述：AiToolConfig.Description ----

type aiToolOpDoc struct {
	Summary     string `json:"summary"`
	Description string `json:"description"`
}

func TestAiToolDescriptionOverrideAndFallback(t *testing.T) {
	resetAiToolStateForTest(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("/api")

	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "desc_explicit",
		Remark:       "查询用户",
		AiTool: &AiToolConfig{
			Name:        "desc_explicit_post",
			Description: "  查询用户详情。当已知用户 id 且需要展示资料时调用；只读，无副作用。  ",
		},
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "desc_fallback",
		Remark:       "回退备注",
		AiTool:       &AiToolConfig{Name: "desc_fallback_post"},
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  group,
		RelativePath: "desc_blank",
		Remark:       "空白描述",
		AiTool:       &AiToolConfig{Name: "desc_blank_post", Description: " \n\t "},
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})

	explicitWant := "查询用户详情。当已知用户 id 且需要展示资料时调用；只读，无副作用。"
	explicit, ok := exportedAiTool("desc_explicit_post")
	if !ok {
		t.Fatal("显式描述工具未导出")
	}
	if explicit.Description != explicitWant {
		t.Errorf("显式 Description = %q, want %q", explicit.Description, explicitWant)
	}
	var explicitOp aiToolOpDoc
	if err := json.Unmarshal(explicit.OpenApiSpec, &explicitOp); err != nil {
		t.Fatalf("OpenApiSpec 非法: %v", err)
	}
	if explicitOp.Summary != "查询用户" {
		t.Errorf("显式配置时 summary 应仍取 Remark，实际 %q", explicitOp.Summary)
	}
	if explicitOp.Description != explicitWant {
		t.Errorf("OpenApiSpec.description = %q, want %q", explicitOp.Description, explicitWant)
	}

	for _, tc := range []struct {
		name   string
		remark string
	}{
		{"desc_fallback_post", "回退备注"},
		{"desc_blank_post", "空白描述"},
	} {
		tool, ok := exportedAiTool(tc.name)
		if !ok {
			t.Fatalf("工具 %s 未导出", tc.name)
		}
		if tool.Description != tc.remark {
			t.Errorf("%s Description = %q, want Remark %q", tc.name, tool.Description, tc.remark)
		}
		var op aiToolOpDoc
		if err := json.Unmarshal(tool.OpenApiSpec, &op); err != nil {
			t.Fatalf("%s OpenApiSpec 非法: %v", tc.name, err)
		}
		if op.Summary != tc.remark {
			t.Errorf("%s summary = %q, want %q", tc.name, op.Summary, tc.remark)
		}
		if op.Description != "" {
			t.Errorf("%s 未显式配置描述时 operation.description 应为空，实际 %q", tc.name, op.Description)
		}
		var opFields map[string]json.RawMessage
		if err := json.Unmarshal(tool.OpenApiSpec, &opFields); err != nil {
			t.Fatalf("%s OpenApiSpec 非法: %v", tc.name, err)
		}
		if _, exists := opFields["description"]; exists {
			t.Errorf("%s 未显式配置描述时不应写入 operation.description", tc.name)
		}
	}
}

func TestAiToolDescriptionNotAliasedWithCaller(t *testing.T) {
	resetAiToolStateForTest(t)
	gin.SetMode(gin.TestMode)
	engine := gin.New()

	cfg := &AiToolConfig{Name: "desc_alias_post", Description: "原始描述"}
	Post(&RequestHolder[aiMockReq, *aiMockResp]{
		RouterGroup:  engine.Group("/api"),
		RelativePath: "desc_alias",
		Remark:       "备注",
		AiTool:       cfg,
		BizHandler: func(c *gin.Context, dc *dgctx.DgContext, req *aiMockReq) *aiMockResp {
			return &aiMockResp{}
		},
	})

	cfg.Description = "调用方修改后的描述"

	tool, ok := exportedAiTool("desc_alias_post")
	if !ok {
		t.Fatal("工具未导出")
	}
	if tool.Description != "原始描述" {
		t.Errorf("已导出工具描述被调用方修改污染: %q", tool.Description)
	}
	if got := RequestApis[0].AiTool; got == nil || got.Description != "原始描述" {
		t.Errorf("RequestApi 描述被调用方修改污染: %+v", got)
	}
}

func TestBuildOpenApiSchemaKeepsReadOnlyExtension(t *testing.T) {
	resetAiToolStateForTest(t)

	readOnly := true
	exportAiTool(&RequestApi{
		Method: "POST", BasePath: "/api", RelativePath: "q",
		Remark: "查询", AiTool: &AiToolConfig{Name: "schema_ro_post", ReadOnly: &readOnly},
	})

	raw := GetOpenApiSchema()
	if !strings.Contains(string(raw), `"x-readOnly":true`) {
		t.Errorf("schema 文档应保留 x-readOnly: %s", raw)
	}
	var doc struct {
		Paths map[string]map[string]struct {
			ReadOnly *bool `json:"x-readOnly"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("schema 不是合法 JSON: %v", err)
	}
	op := doc.Paths["/api/q"]["post"]
	if op.ReadOnly == nil || *op.ReadOnly != true {
		t.Errorf("x-readOnly 解析结果 = %v", op.ReadOnly)
	}
}
