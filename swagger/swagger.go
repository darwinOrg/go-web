// Package swagger 基于 wrapper.RequestApis 生成 Swagger 2.0 文档，并提供 gin Swagger UI 与文件导出。
package swagger

import (
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/darwinOrg/go-common/utils"
	"github.com/darwinOrg/go-web/schema"
	"github.com/darwinOrg/go-web/wrapper"
	"github.com/gin-gonic/gin"
	"github.com/go-openapi/spec"
	swaggerFiles "github.com/swaggo/files"
	ginSwagger "github.com/swaggo/gin-swagger"
	"github.com/swaggo/swag"
)

const (
	contentTypeJson = "application/json"
)

type ExportSwaggerRequest struct {
	Title       string
	Description string
	Version     string
	OutDir      string
	RequestApis []*wrapper.RequestApi
}

func ExposeGinSwagger(e *gin.Engine) {
	swaggerProps := BuildSwaggerProps(&ExportSwaggerRequest{
		RequestApis: wrapper.RequestApis,
	})
	swaggerInfo := &swag.Spec{
		InfoInstanceName: "swagger",
		SwaggerTemplate:  utils.MustConvertBeanToJsonString(swaggerProps),
		LeftDelim:        "{{",
		RightDelim:       "}}",
	}
	swag.Register(swaggerInfo.InstanceName(), swaggerInfo)
	e.GET("/swagger/*any", ginSwagger.WrapHandler(swaggerFiles.Handler))
}

func ExportSwaggerFile(req *ExportSwaggerRequest) string {
	if req == nil {
		req = &ExportSwaggerRequest{}
	}
	if len(req.RequestApis) == 0 {
		req.RequestApis = wrapper.RequestApis
	}
	if len(req.RequestApis) == 0 {
		log.Print("没有需要导出的接口定义")
		return ""
	}

	swaggerProps := BuildSwaggerProps(req)
	filename := fmt.Sprintf("%s/openapi.json", req.OutDir)
	saveToFile(swaggerProps, filename)
	return filename
}

// CreateSchemaForObject 为 JSON body / 响应对象生成 schema，字段名按 json tag 解析。
func CreateSchemaForObject(obj any) *spec.Schema {
	if obj == nil {
		return nil
	}
	return createSchemaForType(reflect.TypeOf(obj))
}

func createSchemaForType(tpe reflect.Type) *spec.Schema {
	if tpe == nil {
		return nil
	}
	// 保留原始指针类型，让指针接收者 Marshaler 的判定不丢失。
	base := tpe
	for tpe.Kind() == reflect.Pointer {
		tpe = tpe.Elem()
	}
	// 用于 body / 响应 schema，均为 JSON 绑定，字段名按 json tag 解析。
	raw := schema.BuildSchemaForTypeWithTags(base, schema.DefaultDepth, schema.TagJsonOnly)
	if raw == nil {
		return nil
	}
	s := toSpecSchema(raw)
	if s != nil && tpe.Kind() == reflect.Struct && tpe != reflect.TypeOf(time.Time{}) {
		s.ID = tpe.Name() + "_Body_"
	}
	return s
}

func toSpecSchema(raw map[string]any) *spec.Schema {
	if raw == nil {
		return nil
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return nil
	}
	var s spec.Schema
	if err := json.Unmarshal(b, &s); err != nil {
		return nil
	}
	return &s
}

func BuildSwaggerProps(req *ExportSwaggerRequest) spec.SwaggerProps {
	if req.Title == "" {
		req.Title = "接口文档"
	}
	if req.Description == "" {
		req.Description = "接口描述"
	}
	if req.OutDir == "" {
		req.OutDir = "openapi/v1"
	}
	if req.Version == "" {
		req.Version = "v1.0.0"
	}

	return spec.SwaggerProps{
		Swagger:             "2.0",
		Definitions:         spec.Definitions{},
		SecurityDefinitions: spec.SecurityDefinitions{},
		Info: &spec.Info{
			InfoProps: spec.InfoProps{
				Title:       req.Title,
				Description: req.Description,
				Version:     req.Version,
			},
		},
		Paths: buildApiPaths(req.RequestApis),
	}
}

var (
	// ginPathParamRe 匹配 gin 的 :param / *param。参数名一直延伸到下一个 '/'（gin 自身规则，
	// 名称可含 - . 等字符），不能包含 ':' '*'（gin 注册时会 panic），也排除 '{' '}' 以免生成非法路径模板。
	ginPathParamRe = regexp.MustCompile(`[:*]([^/:*{}]+)`)
)

// buildApiUrl 拼接 BasePath 与 RelativePath，合并多余斜杠，并把 gin 风格参数(:id、*filepath)转为 OpenAPI 风格({id})，
// 同时返回路径参数名（按出现顺序去重）；路径中字面量花括号不会被当作参数。
func buildApiUrl(basePath, relativePath string) (string, []string) {
	url := strings.TrimSuffix(basePath, "/")
	if relativePath != "" {
		if !strings.HasPrefix(relativePath, "/") {
			url += "/"
		}
		url += relativePath
	}
	for strings.Contains(url, "//") {
		url = strings.ReplaceAll(url, "//", "/")
	}
	if url == "" {
		url = "/"
	}

	var names []string
	seen := map[string]bool{}
	url = ginPathParamRe.ReplaceAllStringFunc(url, func(segment string) string {
		name := segment[1:]
		if !seen[name] {
			seen[name] = true
			names = append(names, name)
		}
		return "{" + name + "}"
	})
	return url, names
}

// buildPathParameters 为路径参数生成必填的 path 参数声明（Swagger 2.0 要求）。
func buildPathParameters(names []string) []spec.Parameter {
	var parameters []spec.Parameter
	for _, name := range names {
		p := *spec.PathParam(name)
		p.Type = "string"
		parameters = append(parameters, p)
	}
	return parameters
}

func buildApiPaths(requestApis []*wrapper.RequestApi) *spec.Paths {
	paths := map[string]spec.PathItem{}

	for _, api := range requestApis {
		if api == nil {
			continue
		}
		url, pathParamNames := buildApiUrl(api.BasePath, api.RelativePath)

		parameters := buildPathParameters(pathParamNames)
		if api.RequestObject != nil {
			tpe := reflect.TypeOf(api.RequestObject)
			if isBodyMethod(api.Method) {
				parameters = append(parameters, buildPostParameters(tpe)...)
			} else {
				parameters = append(parameters, buildGetParameters(tpe)...)
			}
		}

		operation := &spec.Operation{
			OperationProps: spec.OperationProps{
				Summary:     api.Remark,
				Description: api.Remark,
				Consumes:    []string{contentTypeJson},
				Produces:    []string{contentTypeJson},
				Parameters:  parameters,
				Responses:   buildResponses(api),
			},
		}

		item := paths[url]
		switch strings.ToUpper(api.Method) {
		case http.MethodGet:
			item.Get = operation
		case http.MethodPost:
			item.Post = operation
		case http.MethodPut:
			item.Put = operation
		case http.MethodDelete:
			item.Delete = operation
		case http.MethodPatch:
			item.Patch = operation
		case http.MethodHead:
			item.Head = operation
		case http.MethodOptions:
			item.Options = operation
		default:
			continue // 不支持的 HTTP 方法直接忽略，避免错误塞进 Post
		}
		paths[url] = item
	}

	return &spec.Paths{
		Paths: paths,
	}
}

func buildGetParameters(tpe reflect.Type) []spec.Parameter {
	var parameters []spec.Parameter

	// 保留原始指针类型，让指针接收者 Marshaler 的判定不丢失。
	base := tpe
	for tpe.Kind() == reflect.Pointer {
		tpe = tpe.Elem()
	}
	if tpe.Kind() != reflect.Struct {
		return parameters
	}

	// query 参数走 form 绑定，字段名按 form > json 解析。
	objSchema := schema.BuildSchemaForTypeWithTags(base, schema.DefaultDepth, schema.TagFormFirst)
	props, _ := objSchema["properties"].(map[string]any)
	required := requiredSet(objSchema["required"])

	names := make([]string, 0, len(props))
	for name := range props {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		prop, _ := props[name].(map[string]any)
		if prop == nil {
			continue
		}
		typeStr, _ := prop["type"].(string)
		if typeStr == "" || typeStr == "object" {
			continue // any / 自定义序列化类型与嵌套对象均无法作为 query 参数表达或绑定
		}
		p := *spec.QueryParam(name)
		p.Type = typeStr
		p.Format, _ = prop["format"].(string)
		p.Description, _ = prop["description"].(string)
		p.Required = required[name]
		if typeStr == "array" {
			items, _ := prop["items"].(map[string]any)
			if it, _ := items["type"].(string); it == "object" {
				continue // 结构体数组无法通过 query 绑定，跳过
			}
			p.Items = itemsFromSchema(items)
		}
		parameters = append(parameters, p)
	}

	return parameters
}

func itemsFromSchema(v any) *spec.Items {
	if v == nil {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	var items spec.Items
	if err := json.Unmarshal(b, &items); err != nil {
		return nil
	}
	return &items
}

func buildPostParameters(tpe reflect.Type) []spec.Parameter {
	bodyParam := *spec.BodyParam("body", createSchemaForType(tpe))
	bodyParam.Required = true
	return []spec.Parameter{bodyParam}
}

// isBodyMethod 与 wrapper 的绑定语义保持一致：POST/PUT/PATCH 走 body，其余方法走 query。
func isBodyMethod(method string) bool {
	switch strings.ToUpper(method) {
	case http.MethodPost, http.MethodPut, http.MethodPatch:
		return true
	}
	return false
}

func requiredSet(v any) map[string]bool {
	list, _ := v.([]string)
	set := make(map[string]bool, len(list))
	for _, name := range list {
		set[name] = true
	}
	return set
}

func buildResponses(api *wrapper.RequestApi) *spec.Responses {
	return &spec.Responses{
		ResponsesProps: spec.ResponsesProps{
			StatusCodeResponses: map[int]spec.Response{
				http.StatusOK: {
					ResponseProps: spec.ResponseProps{
						Description: "成功",
						Schema:      CreateSchemaForObject(api.ResponseObject),
					},
				},
			},
		},
	}
}

func saveToFile(swaggerProps spec.SwaggerProps, filename string) {
	swaggerJSON, err := json.MarshalIndent(swaggerProps, "", "  ")
	if err != nil {
		panic(err)
	}

	dirPath := filepath.Dir(filename)
	if err = os.MkdirAll(dirPath, os.ModePerm); err != nil {
		panic(err)
	}

	err = os.WriteFile(filename, swaggerJSON, os.ModePerm)
	if err != nil {
		panic(err)
	}
}
