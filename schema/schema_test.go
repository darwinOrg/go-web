package schema

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"
)

type sharedEmbedded struct {
	Token string `json:"token" binding:"required" remark:"令牌" title:"Token"`
}

type sharedNode struct {
	Name    string         `json:"name"`
	Next    *sharedNode    `json:"next"`
	Meta    map[string]int `json:"meta"`
	At      time.Time      `json:"at"`
	private int
}

type sharedReq struct {
	sharedEmbedded
	Code    string   `form:"code" json:"codeJson" remark:"编码"`
	Hidden  string   `json:"-"`
	Tags    []string `json:"tags"`
	OmitTag string   `json:",omitempty"`
	NoTag   bool
}

func TestBuildObjectSchema(t *testing.T) {
	if BuildObjectSchema(nil, DefaultDepth) != nil {
		t.Fatal("nil object should produce nil schema")
	}
	if got := BuildObjectSchema(&struct{}{}, 0); got["type"] != "object" || got["properties"] != nil {
		t.Fatalf("depth 0 should produce empty object, got: %v", got)
	}

	s := BuildObjectSchema(&sharedReq{}, DefaultDepth)
	props, _ := s["properties"].(map[string]any)

	// 嵌入展平 + required 合并 + remark/title
	token, ok := props["token"].(map[string]any)
	if !ok || token["type"] != "string" || token["description"] != "令牌" || token["title"] != "Token" {
		t.Errorf("embedded token wrong: %v", props["token"])
	}
	if required, _ := s["required"].([]string); len(required) != 1 || required[0] != "token" {
		t.Errorf("required wrong: %v", s["required"])
	}
	// form 优先于 json
	if _, ok := props["code"]; !ok {
		t.Errorf("form tag should win over json tag: %v", props)
	}
	if _, ok := props["codeJson"]; ok {
		t.Errorf("json tag should be ignored when form tag exists: %v", props)
	}
	// 忽略 json:"-" 与未导出字段
	if _, ok := props["Hidden"]; ok {
		t.Errorf("json:\"-\" field should be skipped: %v", props)
	}
	// 空 json tag 名与无 tag 字段均回落到原始字段名（与 encoding/json 一致，不做大小写转换）
	if _, ok := props["OmitTag"]; !ok {
		t.Errorf("empty json tag name should fall back to field name: %v", props)
	}
	if _, ok := props["NoTag"]; !ok {
		t.Errorf("untagged field should use the raw field name: %v", props)
	}
	if _, ok := props["noTag"]; ok {
		t.Errorf("untagged field name should not be lowercased: %v", props)
	}
	if tags, ok := props["tags"].(map[string]any); !ok || tags["type"] != "array" {
		t.Errorf("slice schema wrong: %v", props["tags"])
	}
}

func TestBuildObjectSchemaSelfRefAndSpecialTypes(t *testing.T) {
	s := BuildObjectSchema(&sharedNode{}, DefaultDepth)
	props, _ := s["properties"].(map[string]any)

	if next, ok := props["next"].(map[string]any); !ok || next["type"] != "object" {
		t.Errorf("self reference should stop recursion: %v", props["next"])
	}
	if meta, ok := props["meta"].(map[string]any); !ok || meta["type"] != "object" {
		t.Errorf("map schema wrong: %v", props["meta"])
	} else if ap, ok := meta["additionalProperties"].(map[string]any); !ok || ap["type"] != "integer" {
		t.Errorf("map additionalProperties wrong: %v", meta)
	}
	if at, ok := props["at"].(map[string]any); !ok || at["type"] != "string" || at["format"] != "date-time" {
		t.Errorf("time.Time schema wrong: %v", props["at"])
	}
	if _, ok := props["private"]; ok {
		t.Errorf("unexported field should be skipped")
	}
}

type recursiveSlice []recursiveSlice

type recursiveMap map[string]recursiveMap

type sharedDuplicateBase struct {
	ID int `json:"id" binding:"required"`
}

type sharedDuplicateReq struct {
	sharedDuplicateBase
	ID   string `json:"id" binding:"required"`
	Dash string `json:"-,"`
}

type deepScalarL3 struct {
	Text  string    `json:"text"`
	Count int       `json:"count"`
	At    time.Time `json:"at"`
	Blob  []byte    `json:"blob"`
}

type deepScalarL2 struct {
	L3 deepScalarL3 `json:"l3"`
}

type deepScalarL1 struct {
	L2 deepScalarL2 `json:"l2"`
}

func TestBuildObjectSchemaDepthExhaustionKeepsScalars(t *testing.T) {
	// depth=4 时最内层字段恰好以 depth=0 进入 buildSchemaForType，标量仍应正确
	s := BuildObjectSchema(&struct {
		L1 deepScalarL1 `json:"l1"`
	}{}, 4)
	leaf := nestedProperty(t, s, "l1", "l2", "l3")
	leafProps, _ := leaf["properties"].(map[string]any)
	if got := leafProps["text"].(map[string]any); got["type"] != "string" {
		t.Errorf("deep string wrong: %v", got)
	}
	if got := leafProps["count"].(map[string]any); got["type"] != "integer" {
		t.Errorf("deep integer wrong: %v", got)
	}
	if got := leafProps["at"].(map[string]any); got["type"] != "string" || got["format"] != "date-time" {
		t.Errorf("deep time.Time wrong: %v", got)
	}
	if got := leafProps["blob"].(map[string]any); got["type"] != "string" || got["format"] != "byte" {
		t.Errorf("[]byte should map to base64 string, got: %v", got)
	}

	// depth=0 时标量类型依然正确
	if got := BuildSchemaForType(reflect.TypeOf(time.Time{}), 0); got["type"] != "string" || got["format"] != "date-time" {
		t.Errorf("time.Time at depth 0 wrong: %v", got)
	}
}

type sharedTagPriorityReq struct {
	Code string `form:"codeForm" json:"codeJson"`
	Only string `json:"only"`
}

func TestBuildObjectSchemaTagPriority(t *testing.T) {
	query := BuildObjectSchemaWithTags(&sharedTagPriorityReq{}, DefaultDepth, TagFormFirst)
	qprops, _ := query["properties"].(map[string]any)
	if _, ok := qprops["codeForm"]; !ok {
		t.Errorf("query schema should use form tag name: %v", qprops)
	}
	if _, ok := qprops["codeJson"]; ok {
		t.Errorf("query schema should not use json tag name: %v", qprops)
	}

	body := BuildObjectSchemaWithTags(&sharedTagPriorityReq{}, DefaultDepth, TagJsonOnly)
	bprops, _ := body["properties"].(map[string]any)
	if _, ok := bprops["codeJson"]; !ok {
		t.Errorf("body schema should use json tag name: %v", bprops)
	}
	if _, ok := bprops["codeForm"]; ok {
		t.Errorf("body schema should not use form tag name: %v", bprops)
	}
	if _, ok := bprops["only"]; !ok {
		t.Errorf("json-only field should still be present: %v", bprops)
	}

	// 默认 API 保持 form 优先，兼容既有调用方
	def := BuildObjectSchema(&sharedTagPriorityReq{}, DefaultDepth)
	if _, ok := def["properties"].(map[string]any)["codeForm"]; !ok {
		t.Errorf("default API should keep form-first behavior: %v", def)
	}
}

type SharedExcludedBase struct {
	Value string `json:"value"`
}

type SharedNamedBase struct {
	Inner string `json:"inner" binding:"required"`
}

type sharedTaggedEmbedReq struct {
	SharedExcludedBase `json:"-"`
	SharedNamedBase    `json:"named"`
	Plain              string `json:"plain"`
}

func TestBuildObjectSchemaEmbeddedTags(t *testing.T) {
	s := BuildObjectSchema(&sharedTaggedEmbedReq{}, DefaultDepth)
	props, _ := s["properties"].(map[string]any)

	// 嵌入字段 json:"-" 应整体排除（与 encoding/json 语义一致）
	if _, ok := props["value"]; ok {
		t.Errorf(`embedded field with json:"-" should be excluded: %v`, props)
	}
	// 带命名 tag 的嵌入字段应作为嵌套对象而非展平
	named, ok := props["named"].(map[string]any)
	if !ok || named["type"] != "object" {
		t.Fatalf(`embedded field with json name should be a nested object: %v`, props["named"])
	}
	namedProps, _ := named["properties"].(map[string]any)
	if _, ok := namedProps["inner"]; !ok {
		t.Errorf("named embedded field should keep its properties: %v", named)
	}
	if req, _ := named["required"].([]string); len(req) != 1 || req[0] != "inner" {
		t.Errorf("named embedded field required wrong: %v", named["required"])
	}
	if _, ok := props["plain"]; !ok {
		t.Errorf("plain field missing: %v", props)
	}
}

func nestedProperty(t *testing.T, root map[string]any, path ...string) map[string]any {
	t.Helper()
	cur := root
	for _, key := range path {
		props, _ := cur["properties"].(map[string]any)
		next, ok := props[key].(map[string]any)
		if !ok {
			t.Fatalf("missing property %q along %v, current: %v", key, path, cur)
		}
		cur = next
	}
	return cur
}

func TestBuildObjectSchemaRequiredDedupAndDashTag(t *testing.T) {
	s := BuildObjectSchema(&sharedDuplicateReq{}, DefaultDepth)
	if required, _ := s["required"].([]string); len(required) != 1 || required[0] != "id" {
		t.Errorf("required should be deduplicated: %v", s["required"])
	}
	props, _ := s["properties"].(map[string]any)
	if id, ok := props["id"].(map[string]any); !ok || id["type"] != "string" {
		t.Errorf("outer field should override embedded field: %v", props["id"])
	}
	if dash, ok := props["-"].(map[string]any); !ok || dash["type"] != "string" {
		t.Errorf("json:\"-,\" should use literal '-' as name: %v", props)
	}
}

func TestBuildSchemaRecursiveSliceAndMap(t *testing.T) {
	if got := BuildSchemaForType(reflect.TypeOf(recursiveSlice{}), DefaultDepth); got["type"] != "array" {
		t.Errorf("recursive slice root wrong: %v", got)
	}
	if got := BuildSchemaForType(reflect.TypeOf(recursiveMap{}), DefaultDepth); got["type"] != "object" {
		t.Errorf("recursive map root wrong: %v", got)
	}
}

type sharedNamedBytes []byte

type sharedSpecialJSONReq struct {
	Raw  json.RawMessage  `json:"raw"`
	Blob sharedNamedBytes `json:"blob"`
	Any  any              `json:"any"`
	At   time.Time        `json:"at"`
}

func TestBuildSchemaSpecialJSONTypes(t *testing.T) {
	props, _ := BuildObjectSchema(&sharedSpecialJSONReq{}, DefaultDepth)["properties"].(map[string]any)

	// json.RawMessage 与 any 的实际输出不确定，应为不限定类型的 {}
	for _, name := range []string{"raw", "any"} {
		if got := props[name]; len(got.(map[string]any)) != 0 {
			t.Errorf("%s should be an unconstrained schema, got: %v", name, got)
		}
	}
	// 命名 []byte 与匿名 []byte 一样被序列化为 base64 字符串
	if got := props["blob"].(map[string]any); got["type"] != "string" || got["format"] != "byte" {
		t.Errorf("named []byte should map to base64 string, got: %v", got)
	}
	// time.Time 不应被 Marshaler 判定误伤
	if got := props["at"].(map[string]any); got["type"] != "string" || got["format"] != "date-time" {
		t.Errorf("time.Time should keep date-time string, got: %v", got)
	}
}

type sharedPtrRecvMarshal int

func (v *sharedPtrRecvMarshal) MarshalJSON() ([]byte, error) { return []byte(`"PTR"`), nil }

type sharedValRecvMarshal int

func (v sharedValRecvMarshal) MarshalJSON() ([]byte, error) { return []byte(`"VAL"`), nil }

type sharedMarshalMixReq struct {
	PtrField sharedPtrRecvMarshal  `json:"ptrField"` // 指针接收者：值字段走默认序列化
	ValField sharedValRecvMarshal  `json:"valField"` // 值接收者：自定义序列化，类型不可静态推断
	PtrPtr   *sharedPtrRecvMarshal `json:"ptrPtr"`   // 指针字段：实际走指针接收者 MarshalJSON
}

func TestBuildSchemaMarshalerReceivers(t *testing.T) {
	props, _ := BuildObjectSchema(&sharedMarshalMixReq{}, DefaultDepth)["properties"].(map[string]any)

	// 指针接收者的值字段不实现 Marshaler，应回落到默认整数序列化
	if got := props["ptrField"].(map[string]any); got["type"] != "integer" {
		t.Errorf("ptr-receiver value field should fall back to default integer, got: %v", got)
	}
	// 值接收者实现了 Marshaler，输出类型无法静态推断，用不约束的 {}
	if got := props["valField"].(map[string]any); len(got) != 0 {
		t.Errorf("value-receiver marshaler field should be unconstrained, got: %v", got)
	}
	// 指针字段实际走指针接收者的 MarshalJSON，不能丢失指针信息
	if got := props["ptrPtr"].(map[string]any); len(got) != 0 {
		t.Errorf("pointer marshaler field should be unconstrained, got: %v", got)
	}
	if got := BuildSchemaForType(reflect.TypeOf((*sharedPtrRecvMarshal)(nil)), DefaultDepth); len(got) != 0 {
		t.Errorf("pointer marshaler root should be unconstrained, got: %v", got)
	}
}

type sharedOptionalOverrideReq struct {
	sharedDuplicateBase
	ID string `json:"id"` // 外层可选字段覆盖内层必填字段
}

type sharedDashEmbedBase struct {
	Value string `json:"value"`
}

type sharedDashEmbedReq struct {
	sharedDashEmbedBase `json:"-,"` // 字段名字面量为 "-"，不是整体排除，也不是展平
}

type sharedOuterFirstReq struct {
	ID string `json:"id"`
	sharedDuplicateBase
}

func TestBuildObjectSchemaEmbeddedDashNameAndRequiredOverride(t *testing.T) {
	s := BuildObjectSchema(&sharedDashEmbedReq{}, DefaultDepth)
	props, _ := s["properties"].(map[string]any)
	if _, ok := props["value"]; ok {
		t.Errorf(`embedded json:"-," field must not be flattened: %v`, props)
	}
	dash, ok := props["-"].(map[string]any)
	if !ok || dash["type"] != "object" {
		t.Fatalf(`embedded json:"-," should be a nested object named "-": %v`, props)
	}
	dashProps, _ := dash["properties"].(map[string]any)
	if _, ok := dashProps["value"]; !ok {
		t.Errorf("nested dash object should keep its properties: %v", dash)
	}

	s = BuildObjectSchema(&sharedOptionalOverrideReq{}, DefaultDepth)
	if _, ok := s["required"]; ok {
		t.Errorf("outer optional field must clear embedded required: %v", s["required"])
	}

	// 外层字段声明在嵌入字段之前时，仍应覆盖嵌入字段（与 encoding/json 一致）
	s = BuildObjectSchema(&sharedOuterFirstReq{}, DefaultDepth)
	props, _ = s["properties"].(map[string]any)
	if id, ok := props["id"].(map[string]any); !ok || id["type"] != "string" {
		t.Errorf("outer field before embedded field should still win: %v", props["id"])
	}
	if _, ok := s["required"]; ok {
		t.Errorf("outer optional field should clear embedded required regardless of order: %v", s["required"])
	}
}

func TestBuildSchemaForType(t *testing.T) {
	cases := []struct {
		name string
		t    any
		want string
	}{
		{"string", "", "string"},
		{"bool", false, "boolean"},
		{"int", 0, "integer"},
		{"float", 0.0, "number"},
		{"slice", []string{}, "array"},
		{"map", map[string]string{}, "object"},
		{"time", time.Time{}, "string"},
	}
	for _, c := range cases {
		got := BuildSchemaForType(reflect.TypeOf(c.t), DefaultDepth)
		if got["type"] != c.want {
			t.Errorf("%s: type = %v, want %s", c.name, got["type"], c.want)
		}
	}
	if BuildSchemaForType(nil, DefaultDepth) != nil {
		t.Error("nil reflect.Type should produce nil schema")
	}
}

// ---- 同名字段冲突裁决（与 encoding/json 对齐） ----

// 同层级一个带 tag、一个不带：带 tag 的胜出。
type conflictTaggedReq struct {
	Other string `json:"N"`
	N     string
}

type conflictShallowBase struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type conflictDeepInner struct {
	ID string `json:"id"`
}

type conflictDeepMid struct {
	conflictDeepInner
}

// 层级更浅的提升字段胜出。
type conflictDeepReq struct {
	conflictShallowBase
	conflictDeepMid
}

func TestBuildObjectSchemaFieldConflictMatchesEncodingJSON(t *testing.T) {
	// 同名 tag 的冲突结构体用 reflect.StructOf 构造：字面量定义会被 go vet 的 structtag 检查报错。
	baseA := reflect.StructOf([]reflect.StructField{
		{Name: "ID", Type: reflect.TypeOf(0), Tag: `json:"id"`},
		{Name: "Name", Type: reflect.TypeOf(""), Tag: `json:"name"`},
	})
	baseB := reflect.StructOf([]reflect.StructField{
		{Name: "ID", Type: reflect.TypeOf(""), Tag: `json:"id"`},
		{Name: "Note", Type: reflect.TypeOf(""), Tag: `json:"note"`},
	})
	// 两个匿名嵌入同时提升 id：encoding/json 视为冲突，两个字段都丢弃。
	embedConflict := reflect.StructOf([]reflect.StructField{
		{Name: "BaseA", Type: baseA, Anonymous: true},
		{Name: "BaseB", Type: baseB, Anonymous: true},
		{Name: "Own", Type: reflect.TypeOf(""), Tag: `json:"own"`},
	})
	// 两个直接字段同名 json tag：同样视为冲突，全部丢弃。
	directConflict := reflect.StructOf([]reflect.StructField{
		{Name: "A", Type: reflect.TypeOf(""), Tag: `json:"x"`},
		{Name: "B", Type: reflect.TypeOf(0), Tag: `json:"x"`},
		{Name: "Keep", Type: reflect.TypeOf(""), Tag: `json:"keep"`},
	})

	cases := []struct {
		name string
		typ  reflect.Type
	}{
		{"两个嵌入提升同名字段", embedConflict},
		{"两个直接字段同名 tag", directConflict},
		{"同层级带 tag 优先", reflect.TypeOf(conflictTaggedReq{})},
		{"层级更浅者胜出", reflect.TypeOf(conflictDeepReq{})},
	}

	schemaKeys := func(tp reflect.Type) map[string]any {
		props, _ := BuildObjectSchemaWithTags(reflect.New(tp).Interface(), DefaultDepth, TagJsonOnly)["properties"].(map[string]any)
		return props
	}

	for _, c := range cases {
		props := schemaKeys(c.typ)

		raw, err := json.Marshal(reflect.New(c.typ).Interface())
		if err != nil {
			t.Fatalf("%s: marshal failed: %v", c.name, err)
		}
		var actual map[string]json.RawMessage
		if err := json.Unmarshal(raw, &actual); err != nil {
			t.Fatalf("%s: unmarshal failed: %v", c.name, err)
		}

		for name := range props {
			if _, ok := actual[name]; !ok {
				t.Errorf("%s: schema declares %q but encoding/json drops it: %s", c.name, name, raw)
			}
		}
		for name := range actual {
			if _, ok := props[name]; !ok {
				t.Errorf("%s: encoding/json emits %q but schema misses it: %s", c.name, name, raw)
			}
		}
	}

	// 冲突字段整体丢弃，不应残留
	if props := schemaKeys(embedConflict); len(props) != 3 {
		t.Errorf("conflict embed should keep name/note/own only, got: %v", props)
	}
	if props := schemaKeys(directConflict); len(props) != 1 {
		t.Errorf("conflict direct should keep keep only, got: %v", props)
	}
	// 层级更浅的字段胜出，类型来自浅层(int)
	if id := schemaKeys(reflect.TypeOf(conflictDeepReq{}))["id"].(map[string]any); id["type"] != "integer" {
		t.Errorf("shallower promoted field should win, got: %v", id)
	}
}

// ---- encoding.TextMarshaler ----

type sharedTextID [16]byte

func (sharedTextID) MarshalText() ([]byte, error)  { return []byte("id"), nil }
func (*sharedTextID) UnmarshalText(b []byte) error { return nil }

type sharedTextStruct struct {
	Value string `json:"value"`
}

func (s sharedTextStruct) MarshalText() ([]byte, error) { return []byte(s.Value), nil }

type sharedTextMarshalReq struct {
	ID     sharedTextID     `json:"id"`
	Ptr    *sharedTextID    `json:"ptr"`
	Struct sharedTextStruct `json:"struct"`
	Plain  string           `json:"plain"`
}

func TestBuildSchemaTextMarshaler(t *testing.T) {
	props, _ := BuildObjectSchema(&sharedTextMarshalReq{}, DefaultDepth)["properties"].(map[string]any)

	for _, name := range []string{"id", "ptr", "struct"} {
		got, ok := props[name].(map[string]any)
		if !ok || got["type"] != "string" {
			t.Errorf("%s should be a string (encoding/json uses MarshalText), got: %v", name, props[name])
		}
	}
	if got := props["plain"].(map[string]any); got["type"] != "string" {
		t.Errorf("plain string wrong: %v", got)
	}
}
