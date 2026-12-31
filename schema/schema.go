// Package schema 基于结构体反射构建 JSON Schema，供 OpenAPI 文档、AI 工具 / MCP 等复用。
package schema

import (
	"encoding"
	"encoding/json"
	"reflect"
	"strings"
	"time"
)

// DefaultDepth 默认最大展开深度。
const DefaultDepth = 8

// TagPriority 决定字段名解析时使用的 tag 优先级，需与实际的请求绑定方式保持一致。
type TagPriority int

const (
	// TagFormFirst 用于 query / form 绑定：form > json > 字段名。
	TagFormFirst TagPriority = iota
	// TagJsonOnly 用于 JSON body 与响应：json > 字段名。
	TagJsonOnly
)

var (
	timeType  = reflect.TypeOf(time.Time{})
	uint8Type = reflect.TypeOf(uint8(0))
	// marshalerType 自定义 JSON 序列化的类型，其实际输出由 MarshalJSON 决定，无法按结构展开。
	marshalerType = reflect.TypeOf((*json.Marshaler)(nil)).Elem()
	// textMarshalerType 只实现 encoding.TextMarshaler 的类型（如 uuid、net.IP），
	// encoding/json 会把它们序列化为 JSON 字符串。
	textMarshalerType = reflect.TypeOf((*encoding.TextMarshaler)(nil)).Elem()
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
	base := t
	for t != nil && t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	if t == nil || t.Kind() != reflect.Struct || t == timeType {
		return nil
	}
	// 保留原始指针类型，让指针接收者 Marshaler 的判定不丢失。
	return BuildSchemaForTypeWithTags(base, depth, priority)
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
	marshaler, textMarshaler := false, false
	for t.Kind() == reflect.Pointer {
		// 指针字段实际使用指针方法集，需在解引用前逐层判定。
		if t.Implements(marshalerType) {
			marshaler = true
		}
		if t.Implements(textMarshalerType) {
			textMarshaler = true
		}
		t = t.Elem()
	}
	if t == timeType {
		return map[string]any{"type": "string", "format": "date-time"}
	}
	if marshaler || t.Implements(marshalerType) {
		return map[string]any{} // 输出由 MarshalJSON 决定（如 json.RawMessage），不限定类型
	}
	if textMarshaler || t.Implements(textMarshalerType) {
		return map[string]any{"type": "string"} // encoding/json 走 MarshalText，输出为 JSON 字符串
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

// schemaField 描述一个参与 schema 构建的候选字段。
type schemaField struct {
	name     string
	tagged   bool         // 字段名是否来自显式 tag（encoding/json 用它做同级冲突裁决）
	level    int          // 0 表示当前结构体的直接字段，>0 表示经匿名嵌入提升上来的字段
	typ      reflect.Type // 保留原始类型（含指针），避免丢失指针接收者的 Marshaler 信息
	remark   string
	title    string
	required bool
}

// structSchema 构建结构体 schema；visiting 记录递归路径上的类型，防止自引用无限递归。
func structSchema(t reflect.Type, depth int, visiting map[reflect.Type]bool, priority TagPriority) map[string]any {
	if depth <= 0 || visiting[t] {
		return map[string]any{"type": "object"}
	}

	visiting[t] = true
	defer delete(visiting, t)

	fields := resolveFields(collectFields(t, 0, visiting, priority))

	properties := map[string]any{}
	var required []string
	for _, f := range fields {
		prop := buildSchemaForType(f.typ, depth-1, visiting, priority)
		if prop == nil {
			continue
		}
		if f.remark != "" {
			prop["description"] = f.remark
		}
		if f.title != "" {
			prop["title"] = f.title
		}
		properties[f.name] = prop
		if f.required {
			required = append(required, f.name)
		}
	}

	schema := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

// collectFields 收集结构体的候选字段：无 tag 的匿名嵌入结构体按 encoding/json 语义展平（层级 +1），
// 其余字段作为当前层级的字段记录。
func collectFields(t reflect.Type, level int, visiting map[reflect.Type]bool, priority TagPriority) []schemaField {
	var fields []schemaField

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
					visiting[ft] = true
					fields = append(fields, collectFields(ft, level+1, visiting, priority)...)
					delete(visiting, ft)
				}
				continue
			}
			// 带命名 tag：落到下方普通字段路径
		}

		// 未导出的匿名结构体带命名 tag 时，encoding/json 仍会序列化其导出字段。
		if !field.IsExported() && !(field.Anonymous && ft.Kind() == reflect.Struct) {
			continue
		}

		name, tagged := fieldName(field, priority)
		if name == "" {
			continue
		}
		binding := field.Tag.Get("binding")
		fields = append(fields, schemaField{
			name:     name,
			tagged:   tagged,
			level:    level,
			typ:      field.Type,
			remark:   field.Tag.Get("remark"),
			title:    field.Tag.Get("title"),
			required: binding != "" && strings.Contains(binding, "required"),
		})
	}

	return fields
}

// resolveFields 按 encoding/json 的同名字段裁决规则挑选最终字段，输出顺序为字段名首次出现的顺序：
// 层级越浅越优先；同层级时带显式 tag 的优先；仍并列则视为冲突，全部丢弃（与 encoding/json 一致）。
func resolveFields(fields []schemaField) []schemaField {
	order := make([]string, 0, len(fields))
	groups := make(map[string][]schemaField, len(fields))
	for _, f := range fields {
		if _, ok := groups[f.name]; !ok {
			order = append(order, f.name)
		}
		groups[f.name] = append(groups[f.name], f)
	}

	resolved := make([]schemaField, 0, len(order))
	for _, name := range order {
		group := groups[name]
		shallowest := group[0].level
		for _, f := range group[1:] {
			if f.level < shallowest {
				shallowest = f.level
			}
		}
		var candidates []schemaField
		for _, f := range group {
			if f.level == shallowest {
				candidates = append(candidates, f)
			}
		}
		if winner, ok := dominantField(candidates); ok {
			resolved = append(resolved, winner)
		}
	}
	return resolved
}

// dominantField 在同一层级的同名字段中选出胜出者；返回 false 表示冲突，应全部丢弃。
func dominantField(candidates []schemaField) (schemaField, bool) {
	if len(candidates) == 1 {
		return candidates[0], true
	}
	var firstTagged schemaField
	tagged, untagged := 0, 0
	for _, f := range candidates {
		if f.tagged {
			if tagged == 0 {
				firstTagged = f
			}
			tagged++
		} else {
			untagged++
		}
	}
	if tagged == 1 && untagged > 0 {
		return firstTagged, true // 带 tag 的字段胜出
	}
	return schemaField{}, false // 多个同级且 tag 状态相同的字段互相冲突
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
			return len(parts) > 1, len(parts) == 1 // json:"-," 表示字段名为 "-"，按普通字段处理
		}
		if parts[0] != "" {
			return true, false
		}
	}
	return false, false
}

// fieldName 按当前绑定方式的 tag 优先级解析字段名，无 tag 时回落到原始字段名（与 encoding/json
// 及 gin 的 form 绑定一致，不做大小写转换）；返回空字符串表示该字段应被忽略（与 "-" 语义一致）。
// tagged 表示字段名是否来自显式 tag，用于同名字段冲突裁决。
func fieldName(field reflect.StructField, priority TagPriority) (name string, tagged bool) {
	for _, tag := range fieldTags(priority) {
		v := field.Tag.Get(tag)
		if v == "" {
			continue
		}
		parts := strings.Split(v, ",")
		if parts[0] == "-" {
			if len(parts) == 1 {
				return "", false
			}
			return "-", true // json:"-," 表示字段名为 "-"
		}
		if parts[0] != "" {
			return parts[0], true
		}
	}
	return field.Name, false
}
