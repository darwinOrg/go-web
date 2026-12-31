package swagger

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/darwinOrg/go-web/wrapper"
	"github.com/gin-gonic/gin"
	"github.com/go-openapi/spec"
)

type swaggerEmbedded struct {
	Sex int `json:"sex" binding:"required" remark:"性别"`
}

type swaggerUserReq struct {
	swaggerEmbedded
	Name string `json:"name" binding:"required" title:"名称" remark:"用户名称"`
	Age  int    `json:"age" remark:"年龄"`
}

type swaggerUserResp struct {
	LogUrl string `json:"logUrl" remark:"日志地址"`
}

func TestBuildSwaggerProps(t *testing.T) {
	props := BuildSwaggerProps(&ExportSwaggerRequest{
		RequestApis: []*wrapper.RequestApi{
			{
				Method:         "GET",
				BasePath:       "/test",
				RelativePath:   "get",
				Remark:         "测试get接口",
				RequestObject:  &swaggerUserReq{},
				ResponseObject: &swaggerUserResp{},
			},
			{
				Method:         "POST",
				BasePath:       "/test",
				RelativePath:   "post",
				Remark:         "测试post接口",
				RequestObject:  &swaggerUserReq{},
				ResponseObject: &swaggerUserResp{},
			},
		},
	})

	if props.Swagger != "2.0" {
		t.Errorf("swagger = %s, want 2.0", props.Swagger)
	}
	if props.Info == nil || props.Info.Title != "接口文档" || props.Info.Version != "v1.0.0" {
		t.Errorf("default info wrong: %+v", props.Info)
	}
	if props.Paths == nil || len(props.Paths.Paths) != 2 {
		t.Fatalf("paths wrong: %+v", props.Paths)
	}

	getItem, ok := props.Paths.Paths["/test/get"]
	if !ok || getItem.Get == nil {
		t.Fatalf("missing GET /test/get, paths: %+v", props.Paths.Paths)
	}
	if getItem.Get.Summary != "测试get接口" {
		t.Errorf("get summary = %s", getItem.Get.Summary)
	}
	params := map[string]spec.Parameter{}
	for _, p := range getItem.Get.Parameters {
		params[p.Name] = p
	}
	if p, ok := params["name"]; !ok || p.Type != "string" || !p.Required || p.Description != "用户名称" {
		t.Errorf("get name parameter wrong: %+v", params["name"])
	}
	if p, ok := params["sex"]; !ok || p.Type != "integer" || !p.Required {
		t.Errorf("embedded sex parameter wrong: %+v", params["sex"])
	}

	postItem, ok := props.Paths.Paths["/test/post"]
	if !ok || postItem.Post == nil {
		t.Fatalf("missing POST /test/post, paths: %+v", props.Paths.Paths)
	}
	if len(postItem.Post.Parameters) != 1 || postItem.Post.Parameters[0].In != "body" || !postItem.Post.Parameters[0].Required {
		t.Fatalf("post body parameter wrong: %+v", postItem.Post.Parameters)
	}
	bodySchema := postItem.Post.Parameters[0].Schema
	if bodySchema == nil || bodySchema.Properties["name"].Description != "用户名称" || bodySchema.Properties["name"].Title != "名称" {
		t.Errorf("post body schema wrong: %+v", bodySchema)
	}
	resp, ok := postItem.Post.Responses.StatusCodeResponses[http.StatusOK]
	if !ok || resp.Schema == nil || resp.Schema.Properties["logUrl"].Description != "日志地址" {
		t.Errorf("post response schema wrong: %+v", postItem.Post.Responses)
	}
}

type swaggerNode struct {
	Name string       `json:"name"`
	Next *swaggerNode `json:"next"`
}

type swaggerArrayParamReq struct {
	IDs  []int    `form:"ids" json:"ids" remark:"ID 列表"`
	Tags []string `form:"tags" json:"tags"`
}

func TestBuildApiPathsSamePathMultipleMethods(t *testing.T) {
	props := BuildSwaggerProps(&ExportSwaggerRequest{
		RequestApis: []*wrapper.RequestApi{
			{Method: "GET", BasePath: "/test", RelativePath: "item", Remark: "查询", RequestObject: &swaggerArrayParamReq{}},
			{Method: "POST", BasePath: "/test", RelativePath: "item", Remark: "创建", RequestObject: &swaggerUserReq{}},
			{Method: "PUT", BasePath: "/test", RelativePath: "item", Remark: "更新", RequestObject: &swaggerUserReq{}},
			{Method: "DELETE", BasePath: "/test", RelativePath: "item", Remark: "删除"},
			{Method: "PATCH", BasePath: "/test", RelativePath: "item", Remark: "局部更新"},
			nil,
		},
	})

	item, ok := props.Paths.Paths["/test/item"]
	if !ok {
		t.Fatalf("missing /test/item, paths: %+v", props.Paths.Paths)
	}
	if item.Get == nil || item.Get.Summary != "查询" || item.Post == nil || item.Post.Summary != "创建" ||
		item.Put == nil || item.Put.Summary != "更新" || item.Delete == nil || item.Delete.Summary != "删除" ||
		item.Patch == nil || item.Patch.Summary != "局部更新" {
		t.Fatalf("operations overwritten or misplaced: %+v", item.PathItemProps)
	}

	params := map[string]spec.Parameter{}
	for _, p := range item.Get.Parameters {
		params[p.Name] = p
	}
	ids, ok := params["ids"]
	if !ok || ids.Type != "array" || ids.Items == nil || ids.Items.Type != "integer" {
		t.Errorf("array query parameter missing items: %+v", params["ids"])
	}
	tags, ok := params["tags"]
	if !ok || tags.Type != "array" || tags.Items == nil || tags.Items.Type != "string" {
		t.Errorf("string array query parameter missing items: %+v", params["tags"])
	}
}

type swaggerStructArrayReq struct {
	Users []swaggerUserReq `form:"users" json:"users"`
	IDs   []int            `form:"ids" json:"ids"`
}

func TestBuildGetParametersSkipsStructArray(t *testing.T) {
	props := BuildSwaggerProps(&ExportSwaggerRequest{
		RequestApis: []*wrapper.RequestApi{
			{Method: "GET", BasePath: "/test", RelativePath: "arr", RequestObject: &swaggerStructArrayReq{}},
		},
	})

	item, ok := props.Paths.Paths["/test/arr"]
	if !ok || item.Get == nil {
		t.Fatalf("missing GET /test/arr, paths: %+v", props.Paths.Paths)
	}
	params := map[string]spec.Parameter{}
	for _, p := range item.Get.Parameters {
		params[p.Name] = p
	}
	if _, ok := params["users"]; ok {
		t.Errorf("struct array should be skipped as query param: %+v", item.Get.Parameters)
	}
	if ids, ok := params["ids"]; !ok || ids.Type != "array" || ids.Items == nil || ids.Items.Type != "integer" {
		t.Errorf("int array query param should be kept: %+v", params["ids"])
	}
}

type swaggerAnyQueryReq struct {
	Any   any             `json:"any"`
	Raw   json.RawMessage `json:"raw"`
	Plain string          `json:"plain"`
}

func TestBuildGetParametersSkipsUnconstrainedTypes(t *testing.T) {
	props := BuildSwaggerProps(&ExportSwaggerRequest{
		RequestApis: []*wrapper.RequestApi{
			{Method: "GET", BasePath: "/test", RelativePath: "any", RequestObject: &swaggerAnyQueryReq{}},
		},
	})
	item, ok := props.Paths.Paths["/test/any"]
	if !ok || item.Get == nil {
		t.Fatalf("missing GET /test/any, paths: %+v", props.Paths.Paths)
	}
	// Swagger 2.0 的非 body 参数必须声明 type，any / json.RawMessage 无法表达，应跳过
	if len(item.Get.Parameters) != 1 || item.Get.Parameters[0].Name != "plain" {
		t.Errorf("only typed query params should be kept: %+v", item.Get.Parameters)
	}
}

type swaggerTagReq struct {
	Code string `form:"codeForm" json:"codeJson"`
}

type swaggerTagResp struct {
	Out string `form:"outForm" json:"outJson"`
}

func TestSwaggerSchemaTagsMatchBinding(t *testing.T) {
	props := BuildSwaggerProps(&ExportSwaggerRequest{
		RequestApis: []*wrapper.RequestApi{
			{Method: "POST", BasePath: "/test", RelativePath: "tag", RequestObject: &swaggerTagReq{}, ResponseObject: &swaggerTagResp{}},
			{Method: "GET", BasePath: "/test", RelativePath: "tag", RequestObject: &swaggerTagReq{}},
		},
	})

	item, ok := props.Paths.Paths["/test/tag"]
	if !ok || item.Post == nil || item.Get == nil {
		t.Fatalf("missing /test/tag operations: %+v", props.Paths.Paths)
	}

	bodyParam := findParam(item.Post.Parameters, "body", "body")
	if bodyParam == nil || bodyParam.Schema == nil {
		t.Fatalf("post body param missing: %+v", item.Post.Parameters)
	}
	if _, ok := bodyParam.Schema.Properties["codeJson"]; !ok {
		t.Errorf("body schema should use json tag name: %+v", bodyParam.Schema.Properties)
	}
	if _, ok := bodyParam.Schema.Properties["codeForm"]; ok {
		t.Errorf("body schema should not use form tag name: %+v", bodyParam.Schema.Properties)
	}

	resp := item.Post.Responses.StatusCodeResponses[http.StatusOK]
	if resp.Schema == nil {
		t.Fatalf("response schema missing")
	}
	if _, ok := resp.Schema.Properties["outJson"]; !ok {
		t.Errorf("response schema should use json tag name: %+v", resp.Schema.Properties)
	}
	if _, ok := resp.Schema.Properties["outForm"]; ok {
		t.Errorf("response schema should not use form tag name: %+v", resp.Schema.Properties)
	}

	if findParam(item.Get.Parameters, "codeForm", "query") == nil {
		t.Errorf("query param should use form tag name: %+v", item.Get.Parameters)
	}
	if findParam(item.Get.Parameters, "codeJson", "query") != nil {
		t.Errorf("query param should not use json tag name: %+v", item.Get.Parameters)
	}
}

func findParam(params []spec.Parameter, name, in string) *spec.Parameter {
	for i := range params {
		if params[i].Name == name && params[i].In == in {
			return &params[i]
		}
	}
	return nil
}

func TestBuildApiPathsNormalizesGinParams(t *testing.T) {
	props := BuildSwaggerProps(&ExportSwaggerRequest{
		RequestApis: []*wrapper.RequestApi{
			{Method: "GET", BasePath: "/api/", RelativePath: "/user/:id", Remark: "详情", RequestObject: &swaggerUserReq{}, ResponseObject: &swaggerUserResp{}},
			{Method: "POST", BasePath: "/api", RelativePath: "files/*filepath", Remark: "上传", RequestObject: &swaggerUserReq{}},
			{Method: "DELETE", BasePath: "/api", RelativePath: "user/:id/sub/:subId", Remark: "删除"},
		},
	})

	getItem, ok := props.Paths.Paths["/api/user/{id}"]
	if !ok || getItem.Get == nil {
		t.Fatalf("missing normalized /api/user/{id}, paths: %+v", props.Paths.Paths)
	}
	idParam := findParam(getItem.Get.Parameters, "id", "path")
	if idParam == nil || !idParam.Required || idParam.Type != "string" {
		t.Errorf("path param id wrong: %+v", idParam)
	}
	if findParam(getItem.Get.Parameters, "name", "query") == nil {
		t.Errorf("query params should still exist: %+v", getItem.Get.Parameters)
	}
	if len(getItem.Get.Responses.StatusCodeResponses) == 0 {
		t.Errorf("responses missing")
	}

	postItem, ok := props.Paths.Paths["/api/files/{filepath}"]
	if !ok || postItem.Post == nil {
		t.Fatalf("missing normalized /api/files/{filepath}, paths: %+v", props.Paths.Paths)
	}
	fileParam := findParam(postItem.Post.Parameters, "filepath", "path")
	if fileParam == nil || !fileParam.Required {
		t.Errorf("catch-all path param wrong: %+v", fileParam)
	}
	if bodyParam := findParam(postItem.Post.Parameters, "body", "body"); bodyParam == nil || !bodyParam.Required {
		t.Errorf("body param missing: %+v", postItem.Post.Parameters)
	}

	deleteItem, ok := props.Paths.Paths["/api/user/{id}/sub/{subId}"]
	if !ok || deleteItem.Delete == nil {
		t.Fatalf("missing normalized delete path, paths: %+v", props.Paths.Paths)
	}
	if findParam(deleteItem.Delete.Parameters, "id", "path") == nil || findParam(deleteItem.Delete.Parameters, "subId", "path") == nil {
		t.Errorf("delete path params missing: %+v", deleteItem.Delete.Parameters)
	}
}

func TestBuildApiPathsBodyAndQueryByMethod(t *testing.T) {
	props := BuildSwaggerProps(&ExportSwaggerRequest{
		RequestApis: []*wrapper.RequestApi{
			{Method: "DELETE", BasePath: "/test", RelativePath: "del", RequestObject: &swaggerArrayParamReq{}},
			{Method: "HEAD", BasePath: "/test", RelativePath: "head"},
			{Method: "OPTIONS", BasePath: "/test", RelativePath: "head"},
			{Method: "TRACE", BasePath: "/test", RelativePath: "trace"},
		},
	})

	delItem, ok := props.Paths.Paths["/test/del"]
	if !ok || delItem.Delete == nil {
		t.Fatalf("missing DELETE /test/del, paths: %+v", props.Paths.Paths)
	}
	if findParam(delItem.Delete.Parameters, "body", "body") != nil {
		t.Errorf("DELETE should not use body parameter: %+v", delItem.Delete.Parameters)
	}
	if ids := findParam(delItem.Delete.Parameters, "ids", "query"); ids == nil || ids.Type != "array" || ids.Items == nil {
		t.Errorf("DELETE should use query parameters with items: %+v", delItem.Delete.Parameters)
	}

	headItem, ok := props.Paths.Paths["/test/head"]
	if !ok || headItem.Head == nil || headItem.Options == nil {
		t.Fatalf("HEAD/OPTIONS should be mapped to their fields: %+v", props.Paths.Paths)
	}
	if _, ok := props.Paths.Paths["/test/trace"]; ok {
		t.Errorf("unsupported HTTP method should be ignored: %+v", props.Paths.Paths)
	}
}

func TestCreateSchemaForObject(t *testing.T) {
	if CreateSchemaForObject(nil) != nil {
		t.Fatal("nil object should produce nil schema")
	}
	schema := CreateSchemaForObject(&swaggerNode{})
	if schema == nil || schema.Properties["name"].Type[0] != "string" {
		t.Fatalf("root schema wrong: %+v", schema)
	}
	if next, ok := schema.Properties["next"]; !ok || next.Type[0] != "object" {
		t.Errorf("self reference should stop recursion, got: %+v", schema.Properties["next"])
	}
}

func TestExposeGinSwagger(t *testing.T) {
	oldApis := wrapper.RequestApis
	wrapper.RequestApis = []*wrapper.RequestApi{
		{Method: "GET", BasePath: "/test", RelativePath: "get", Remark: "测试get接口", RequestObject: &swaggerUserReq{}},
	}
	defer func() { wrapper.RequestApis = oldApis }()

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	ExposeGinSwagger(engine)

	rec := httptest.NewRecorder()
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/swagger/doc.json", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("doc.json status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("doc.json invalid json: %v", err)
	}
	if doc["swagger"] != "2.0" {
		t.Errorf("doc swagger = %v", doc["swagger"])
	}
	paths, _ := doc["paths"].(map[string]any)
	if _, ok := paths["/test/get"]; !ok {
		t.Errorf("missing /test/get in doc.json paths: %v", paths)
	}
}

func TestExportSwaggerFile(t *testing.T) {
	oldApis := wrapper.RequestApis
	wrapper.RequestApis = nil
	defer func() { wrapper.RequestApis = oldApis }()

	if got := ExportSwaggerFile(nil); got != "" {
		t.Errorf("expected empty result for nil request, got %s", got)
	}
	if got := ExportSwaggerFile(&ExportSwaggerRequest{OutDir: t.TempDir()}); got != "" {
		t.Errorf("expected empty result when no APIs, got %s", got)
	}

	outDir := t.TempDir()
	filename := ExportSwaggerFile(&ExportSwaggerRequest{
		OutDir: outDir,
		RequestApis: []*wrapper.RequestApi{
			{Method: "GET", BasePath: "/test", RelativePath: "get", RequestObject: &swaggerUserReq{}},
		},
	})
	if filename != filepath.Join(outDir, "openapi.json") {
		t.Fatalf("filename = %s", filename)
	}
	content, err := os.ReadFile(filename)
	if err != nil {
		t.Fatalf("read exported file: %v", err)
	}
	if !strings.Contains(string(content), `"swagger": "2.0"`) || !strings.Contains(string(content), `/test/get`) {
		t.Errorf("exported file content unexpected: %s", content)
	}
}

// ---- gin 参数名 / 字面花括号 / 指针接收者 Marshaler ----

func TestBuildApiPathsHandlesSpecialParamNamesAndLiteralBraces(t *testing.T) {
	props := BuildSwaggerProps(&ExportSwaggerRequest{
		RequestApis: []*wrapper.RequestApi{
			{Method: "GET", BasePath: "/api", RelativePath: "users/:user-id/roles/:role.id", Remark: "特殊参数名"},
			{Method: "GET", BasePath: "/api", RelativePath: "lit/{id}", Remark: "字面花括号"},
		},
	})

	item, ok := props.Paths.Paths["/api/users/{user-id}/roles/{role.id}"]
	if !ok || item.Get == nil {
		t.Fatalf("missing normalized path, paths: %+v", props.Paths.Paths)
	}
	for _, name := range []string{"user-id", "role.id"} {
		if p := findParam(item.Get.Parameters, name, "path"); p == nil || !p.Required {
			t.Errorf("path param %q missing or not required: %+v", name, item.Get.Parameters)
		}
	}

	lit, ok := props.Paths.Paths["/api/lit/{id}"]
	if !ok || lit.Get == nil {
		t.Fatalf("missing literal brace path, paths: %+v", props.Paths.Paths)
	}
	if len(lit.Get.Parameters) != 0 {
		t.Errorf("literal braces must not produce path parameters: %+v", lit.Get.Parameters)
	}
}

type swaggerPtrMarshalReq struct {
	Field string `json:"field"`
}

func (*swaggerPtrMarshalReq) MarshalJSON() ([]byte, error) { return []byte(`"custom"`), nil }

func TestCreateSchemaForObjectKeepsPointerMarshaler(t *testing.T) {
	// 指针接收者 Marshaler 的根对象应保持不限定类型，而不是被展开成结构体
	s := CreateSchemaForObject(&swaggerPtrMarshalReq{})
	if s == nil {
		t.Fatal("schema should not be nil")
	}
	if len(s.Properties) != 0 {
		t.Errorf("pointer marshaler root should not be expanded, got: %+v", s.Properties)
	}

	props := BuildSwaggerProps(&ExportSwaggerRequest{
		RequestApis: []*wrapper.RequestApi{
			{Method: "GET", BasePath: "/test", RelativePath: "ptr", RequestObject: &swaggerPtrMarshalReq{}},
		},
	})
	item := props.Paths.Paths["/test/ptr"]
	if item.Get == nil || len(item.Get.Parameters) != 0 {
		t.Errorf("pointer marshaler request should not produce query params: %+v", item.Get)
	}
}
