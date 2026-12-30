package wrapper

import (
	"encoding/json"
	"testing"
	"time"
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
	tools map[string]*AiTool
}

func (s *memAiToolStore) Save(tool *AiTool) error {
	if s.tools == nil {
		s.tools = map[string]*AiTool{}
	}
	s.tools[tool.Name] = tool
	return nil
}

func TestExportAiToolPost(t *testing.T) {
	store := &memAiToolStore{}
	aiToolStore = store
	defer func() { aiToolStore = nil }()

	exportAiTool(&RequestApi{
		Method:         "POST",
		BasePath:       "/public",
		RelativePath:   "post/:id",
		Remark:         "测试post接口",
		RequestObject:  &aiMockReq{},
		ResponseObject: &aiMockResp{},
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
	store := &memAiToolStore{}
	aiToolStore = store
	defer func() { aiToolStore = nil }()

	exportAiTool(&RequestApi{
		Method:         "GET",
		BasePath:       "/public",
		RelativePath:   "get",
		Remark:         "测试get接口",
		RequestObject:  &aiMockReq{},
		ResponseObject: &aiMockResp{},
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
