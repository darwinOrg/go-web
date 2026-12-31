// Package schema 基于结构体反射构建 JSON Schema，供 OpenAPI 文档、AI 工具 / MCP 等复用。
package schema

import (
	"maps"
	"reflect"
	"strings"
	"time"
)

// DefaultDepth 默认最大展开深度。
const DefaultDepth = 8

var timeType = reflect.TypeOf(time.Time{})

// BuildObjectSchema 把请求 / 响应对象构建为 JSON Schema（{"type":"object", ...}）。
// 仅接受结构体（或结构体指针）；depth 为剩余可展开层数。
func BuildObjectSchema(obj any, depth int) map[string]any {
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
	return BuildSchemaForType(t, depth)
}

// BuildSchemaForType 从任意类型构建 JSON Schema，供需要按 reflect.Type 生成 schema 的场景复用。
// depth 为剩余可展开层数。
func BuildSchemaForType(t reflect.Type, depth int) map[string]any {
	return buildSchemaForType(t, depth, map[reflect.Type]bool{})
}

func buildSchemaForType(t reflect.Type, depth int, visiting map[reflect.Type]bool) map[string]any {
	if t == nil {
		return nil
	}
	if depth <= 0 {
		return map[string]any{"type": "object"}
	}
	for t.Kind() == reflect.Pointer {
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
		return map[string]any{"type": "array", "items": buildSchemaForType(t.Elem(), depth-1, visiting)}
	case reflect.Map:
		return map[string]any{"type": "object", "additionalProperties": buildSchemaForType(t.Elem(), depth-1, visiting)}
	case reflect.Struct:
		return structSchema(t, depth, visiting)
	default:
		return map[string]any{"type": "object"}
	}
}

// structSchema 构建结构体 schema；visiting 记录递归路径上的类型，防止自引用无限递归。
func structSchema(t reflect.Type, depth int, visiting map[reflect.Type]bool) map[string]any {
	if depth <= 0 || visiting[t] {
		return map[string]any{"type": "object"}
	}

	properties := map[string]any{}
	var required []string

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
			if !visiting[ft] {
				embed := structSchema(ft, depth, visiting)
				if props, ok := embed["properties"].(map[string]any); ok {
					maps.Copy(properties, props)
				}
				if req, ok := embed["required"].([]string); ok {
					required = append(required, req...)
				}
			}
			continue
		}

		if !field.IsExported() {
			continue
		}

		name := fieldName(field)
		if name == "" || name == "-" {
			continue
		}
		prop := buildSchemaForType(field.Type, depth-1, visiting)
		if remark := field.Tag.Get("remark"); remark != "" {
			prop["description"] = remark
		}
		if title := field.Tag.Get("title"); title != "" {
			prop["title"] = title
		}
		properties[name] = prop
		if binding := field.Tag.Get("binding"); binding != "" && strings.Contains(binding, "required") {
			required = append(required, name)
		}
	}

	schema := map[string]any{"type": "object", "properties": properties}
	if len(required) > 0 {
		schema["required"] = required
	}
	return schema
}

// fieldName 按 form > json > 字段名（首字母小写）的优先级解析参数名。
func fieldName(field reflect.StructField) string {
	for _, tag := range []string{"form", "json"} {
		if v := field.Tag.Get(tag); v != "" && v != "-" {
			if name := strings.Split(v, ",")[0]; name != "" {
				return name
			}
		}
	}
	if len(field.Name) == 1 {
		return strings.ToLower(field.Name)
	}
	return strings.ToLower(field.Name[:1]) + field.Name[1:]
}
