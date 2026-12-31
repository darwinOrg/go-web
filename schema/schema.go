// Package schema 基于结构体反射构建 JSON Schema，供 OpenAPI 文档、AI 工具 / MCP 等复用。
package schema

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"
)

// DefaultDepth 默认最大展开深度。
const DefaultDepth = 8

// TagPriority 决定字段名解析时使用的 tag 优先级，需与实际的请求绑定方式保持一致。
type TagPriority int

const (
	// TagFormFirst 用于 query / form 绑定：form > json > 字段名（首字母小写）。
	TagFormFirst TagPriority = iota
	// TagJsonOnly 用于 JSON body 与响应：json > 字段名（首字母小写）。
	TagJsonOnly
)

var (
	timeType  = reflect.TypeOf(time.Time{})
	uint8Type = reflect.TypeOf(uint8(0))
	// marshalerType 自定义 JSON 序列化的类型，其实际输出由 MarshalJSON 决定，无法按结构展开。
	marshalerType = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
)

// BuildObjectSchema 把请求 / 响应对象构建为 JSON Schema（{"type":"object", ...}）。
// 仅接受结构体（或结构体指针）；depth 为剩余可展开层数；字段名按 form > json 解析。
func BuildObjectSchema(obj any, depth int) map[string]any {
	return BuildObjectSchemaWithTags(obj, depth, TagFormFirst)
}

// BuildObjectSchemaWithTags 同 BuildObjectSchema，可指定 tag 优先级：
// query / form 绑定用 TagFormFirst，JSON body 与响应用 TagJsonOnly。
func BuildObjectSchemaWithTags(obj any, depth int, priority TagPriority) map[string]any {
	if obj == nil {
		return nil
	}
	t := reflect.TypeOf(obj)
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct || t == timeType {
		return nil
	}
	return BuildSchemaForTypeWithTags(t, depth, priority)
}

// BuildSchemaForType 从任意类型构建 JSON Schema，供需要按 reflect.Type 生成 schema 的场景复用。
// depth 为剩余可展开层数，仅限制嵌套类型的展开；标量类型不受影响。
func BuildSchemaForType(t reflect.Type, depth int) map[string]any {
	return BuildSchemaForTypeWithTags(t, depth, TagFormFirst)
}

// BuildSchemaForTypeWithTags 同 BuildSchemaForType，可指定 tag 优先级。
func BuildSchemaForTypeWithTags(t reflect.Type, depth int, priority TagPriority) map[string]any {
	return buildSchemaForType(t, depth, map[reflect.Type]bool{}, priority)
}

func buildSchemaForType(t reflect.Type, depth int, visiting map[reflect.Type]bool, priority TagPriority) map[string]any {
	if t == nil {
		return nil
	}
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == timeType {
		return map[string]any{"type": "string", "format": "date-time"}
	}
	if implementsMarshaler(t) {
		return map[string]any{} // 输出由 MarshalJSON 决定（如 json.RawMessage），不限定类型
	}
	// encoding/json 把 []byte 及其命名类型序列化为 base64 字符串
	if t.Kind() == reflect.Slice && t.Elem() == uint8Type {
		return map[string]any{"type": "string", "format": "byte"}
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		s := map[string]any{"type": "array"}
		if depth > 0 {
			s["items"] = buildSchemaForType(t.Elem(), depth-1, visiting, priority)
		}
		return s
	case reflect.Map:
		s := map[string]any{"type": "object"}
		if depth > 0 {
			s["additionalProperties"] = buildSchemaForType(t.Elem(), depth-1, visiting, priority)
		}
		return s
	case reflect.Struct:
		if depth <= 0 || visiting[t] {
			return map[string]any{"type": "object"}
		}
		return structSchema(t, depth, visiting, priority)
	case reflect.Interface:
		return map[string]any{} // any 可为任意 JSON，不限定类型
	default:
		return map[string]any{"type": "object"}
	}
}

// implementsMarshaler 判断类型（或其指针）是否实现了 json.Marshaler，与 encoding/json 的判定一致。
func implementsMarshaler(t reflect.Type) bool {
	return t.Implements(marshalerType) || reflect.PointerTo(t).Implements(marshalerType)
}

// structSchema 构建结构体 schema；visiting 记录递归路径上的类型，防止自引用无限递归。
func structSchema(t reflect.Type, depth int, visiting map[reflect.Type]bool, priority TagPriority) map[string]any {
	if depth <= 0 || visiting[t] {
		return map[string]any{"type": "object"}
	}

	properties := map[string]any{}
	var required []string
	addRequired := func(name string) {
		if !slices.Contains(required, name) {
			required = append(required, name)
		}
	}

	visiting[t] = true
	defer delete(visiting, t)

	for i := 0; i < t.NumField(); i++ {
		field := t.Field(i)

		// 匿名嵌入的结构体字段展平到当前层，required 一并合并。
		// 需在 IsExported 判断前处理：嵌入类型本身可能未导出，但其导出字段会被 JSON 提升。
		ft := field.Type
		for ft.Kind() == reflect.Pointer {
			ft = ft.Elem()
		}
		if field.Anonymous && ft.Kind() == reflect.Struct && ft != timeType {
			// 与 encoding/json 语义对齐：嵌入字段带 json/form tag 时，
			// "-" 表示整体排除，带名字则按普通嵌套字段处理，无 tag 才展平。
			tagged, skip := embeddedFieldTagState(field, priority)
			if skip {
				continue
			}
			if !tagged {
				if !visiting[ft] {
					embed := structSchema(ft, depth, visiting, priority)
					if props, ok := embed["properties"].(map[string]any); ok {
						maps.Copy(properties, props)
					}
					if req, ok := embed["required"].([]string); ok {
						for _, name := range req {
							addRequired(name)
						}
					}
				}
				continue
			}
			// 带命名 tag：落到下方普通字段路径
		}

		if !field.IsExported() {
			continue
		}

		name := fieldName(field, priority)
		if name == "" {
			continue
		}
		prop := buildSchemaForType(field.Type, depth-1, visiting, priority)
		if remark := field.Tag.Get("remark"); remark != "" {
			prop["description"] = remark
		}
		if title := field.Tag.Get("title"); title != "" {
			prop["title"] = title
		}
		properties[name] = prop
		if binding := field.Tag.Get("binding"); binding != "" && strings.Contains(binding, "required") {
			addRequired(name)
		}
	}

	schema := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

// fieldTags 按优先级返回参与字段名解析的 tag 列表。
func fieldTags(priority TagPriority) []string {
	if priority == TagJsonOnly {
		return []string{"json"}
	}
	return []string{"form", "json"}
}

// embeddedFieldTagState 检查匿名嵌入字段的 tag 状态：
// skip 为 true 表示 tag 为 "-"（整体排除）；tagged 为 true 表示带命名 tag（按普通字段处理）。
func embeddedFieldTagState(field reflect.StructField, priority TagPriority) (tagged, skip bool) {
	for _, tag := range fieldTags(priority) {
		v := field.Tag.Get(tag)
		if v == "" {
			continue
		}
		parts := strings.Split(v, ",")
		if parts[0] == "-" {
			return tagged, len(parts) == 1 // json:"-," 表示字段名为 "-"，不算排除
		}
		if parts[0] != "" {
			return true, false
		}
	}
	return false, false
}

// fieldName 按当前绑定方式的 tag 优先级解析字段名，无 tag 时回落到字段名（首字母小写）；
// 返回空字符串表示该字段应被忽略（与 encoding/json 的 "-" 语义一致）。
func fieldName(field reflect.StructField, priority TagPriority) string {
	for _, tag := range fieldTags(priority) {
		v := field.Tag.Get(tag)
		if v == "" {
			continue
		}
		parts := strings.Split(v, ",")
		if parts[0] == "-" {
			if len(parts) == 1 {
				return ""
			}
			return "-" // json:"-," 表示字段名为 "-"
		}
		if parts[0] != "" {
			return parts[0]
		}
	}
	if len(field.Name) == 1 {
		return strings.ToLower(field.Name)
	}
	return strings.ToLower(field.Name[:1]) + field.Name[1:]
}
