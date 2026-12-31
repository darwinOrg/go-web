package wrapper

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"

	dgcoll "github.com/darwinOrg/go-common/collection"
	"github.com/darwinOrg/go-common/constants"
	dgctx "github.com/darwinOrg/go-common/context"
	dgerr "github.com/darwinOrg/go-common/enums/error"
	"github.com/darwinOrg/go-common/result"
	dgsys "github.com/darwinOrg/go-common/sys"
	cu "github.com/darwinOrg/go-common/utils"
	dglogger "github.com/darwinOrg/go-logger"
	ve "github.com/darwinOrg/go-validator-ext"
	"github.com/darwinOrg/go-web/utils"
	"github.com/gin-gonic/gin"
)

type LogLevel int

const (
	LOG_LEVEL_NONE    LogLevel = -1
	LOG_LEVEL_PARAM   LogLevel = 1
	LOG_LEVEL_RETURN  LogLevel = 2
	LOG_LEVEL_ALL     LogLevel = 3
	LOG_LEVEL_SIMPLE  LogLevel = 4
	DEFAULT_LOG_LEVEL          = LOG_LEVEL_ALL
)

var myProfile = dgsys.GetProfile()

var (
	EnableRolesCheck    = true
	EnableProductsCheck = true
)

type ReturnResultPostProcessor func(ctx *dgctx.DgContext, request *http.Request, rt any)

var returnResultPostProcessors []ReturnResultPostProcessor

func RegisterReturnResultPostProcessor(processor ReturnResultPostProcessor) {
	returnResultPostProcessors = append(returnResultPostProcessors, processor)
}

var DefaultSlowThreshold = 10 * time.Second

type SlowThresholdProcessor func(ctx *dgctx.DgContext, request *http.Request, remark string, req any, slowThreshold, cost time.Duration)

var slowThresholdProcessors []SlowThresholdProcessor

func RegisterSlowThresholdProcessor(processor SlowThresholdProcessor) {
	slowThresholdProcessors = append(slowThresholdProcessors, processor)
}

var RequestApis []*RequestApi

type RequestApi struct {
	Method         string
	BasePath       string
	RelativePath   string
	Remark         string
	RequestObject  any
	ResponseObject any
	// AiTool 为 nil 表示该接口不导出为 AI 工具。
	AiTool *AiToolConfig
}

// AiToolConfig 声明一个接口如何导出为 AI 工具。
//
// 用指针而不是平铺字段的原因：导出与否本身需要「未配置」这个状态，
// 用 nil 表达最直接；同时后续新增声明项不必再往 RequestHolder 上摊平字段。
type AiToolConfig struct {
	// Name 工具名，必填。需自行满足模型侧约束（如 ≤64 字符、[a-zA-Z0-9_-]）。
	// 为空（TrimSpace 后）时该接口不导出。
	Name string

	// ReadOnly 声明该接口是否只读（无副作用），供 MCP 客户端做风险提示。
	//
	// 三态：nil = 未声明，消费方按 HTTP 方法推断（通常是 GET 视为只读）；
	// 非 nil = 业务方显式声明，因为只读与否无法从方法可靠推断——
	// POST 可能是纯查询，GET 也可能有副作用。
	ReadOnly *bool
}

type RequestHolder[T any, V any] struct {
	*gin.RouterGroup
	Remark           string
	RelativePath     string
	PreHandlersChain gin.HandlersChain
	AllowRoles       []string
	AllowProducts    []int
	NeedPermissions  []string
	LogLevel         LogLevel
	NonLogin         bool
	NotLogSQL        bool
	EnableTracer     bool
	// AiTool 非 nil 即导出为 AI 工具；Name 为空时同样不导出。
	AiTool        *AiToolConfig
	SlowThreshold time.Duration
	BizHandler    HandlerFunc[T, V]
}

type EmptyRequest struct{}

type HandlerFunc[T any, V any] func(c *gin.Context, dc *dgctx.DgContext, requestObj *T) V

func Get[T any, V any](rh *RequestHolder[T, V]) {
	rh.GET(rh.RelativePath, BuildHandlersChain(rh)...)
	AppendRequestApi(rh, http.MethodGet)
}

func Post[T any, V any](rh *RequestHolder[T, V]) {
	rh.POST(rh.RelativePath, BuildHandlersChain(rh)...)
	AppendRequestApi(rh, http.MethodPost)
}

func BuildHandlersChain[T any, V any](rh *RequestHolder[T, V]) gin.HandlersChain {
	var handlersChain []gin.HandlerFunc
	if len(rh.PreHandlersChain) > 0 {
		handlersChain = append(handlersChain, rh.PreHandlersChain...)
	}

	handlersChain = append(handlersChain, LoginHandler(rh), CheckProductHandler(rh), CheckRolesHandler(rh), CheckProfileHandler(), BizHandler(rh))
	return handlersChain
}

func LoginHandler[T any, V any](rh *RequestHolder[T, V]) gin.HandlerFunc {
	return func(c *gin.Context) {
		if rh.NonLogin {
			c.Next()
			return
		}

		ctx := utils.GetDgContext(c)
		if ctx.UserId == 0 {
			dglogger.Warn(ctx, "not login in")
			c.AbortWithStatusJSON(http.StatusOK, result.SimpleFailByError(dgerr.NOT_LOGIN_IN))
			return
		}

		c.Next()
	}
}

func CheckProfileHandler() gin.HandlerFunc {
	return func(c *gin.Context) {
		values := c.Request.Header[constants.Profile]
		if len(values) == 0 || len(values[0]) == 0 {
			c.Next()
			return
		}

		if values[0] != myProfile {
			ctx := utils.GetDgContext(c)
			dglogger.Warnf(ctx, "invalid profile, your profile is %s, current profile is %s", values[0], myProfile)
			c.AbortWithStatusJSON(http.StatusOK, result.SimpleFail[string]("your call incorrect profile"))
			return
		}

		c.Next()
	}
}

func CheckRolesHandler[T any, V any](rh *RequestHolder[T, V]) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !EnableRolesCheck || len(rh.AllowRoles) == 0 {
			c.Next()
			return
		}

		ctx := utils.GetDgContext(c)
		if ctx.Roles == "" {
			dglogger.Warn(ctx, "has no roles")
			c.AbortWithStatusJSON(http.StatusOK, result.SimpleFailByError(dgerr.NO_PERMISSION))
			return
		}

		roles := strings.Split(ctx.Roles, ",")
		dgcoll.Intersection(roles, rh.AllowRoles)
		if !dgcoll.ContainsAny(roles, rh.AllowRoles) {
			dglogger.Warn(ctx, "has no allowed roles")
			c.AbortWithStatusJSON(http.StatusOK, result.SimpleFailByError(dgerr.NO_PERMISSION))
			return
		}

		c.Next()
	}
}

func CheckProductHandler[T any, V any](rh *RequestHolder[T, V]) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !EnableProductsCheck || len(rh.AllowProducts) == 0 {
			c.Next()
			return
		}

		ctx := utils.GetDgContext(c)
		if len(ctx.Products) == 0 {
			dglogger.Warn(ctx, "has no products")
			c.AbortWithStatusJSON(http.StatusOK, result.FailByError[*result.Void](dgerr.NO_PERMISSION))
			return
		}

		intersectionProducts := dgcoll.Intersection(ctx.Products, rh.AllowProducts)
		if len(intersectionProducts) == 0 {
			dglogger.Warn(ctx, "has no allowed products")
			c.AbortWithStatusJSON(http.StatusOK, result.FailByError[*result.Void](dgerr.NO_PERMISSION))
			return
		}
		ctx.Product = intersectionProducts[0]

		c.Next()
	}
}

func BizHandler[T any, V any](rh *RequestHolder[T, V]) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		if rh.LogLevel == 0 {
			rh.LogLevel = DEFAULT_LOG_LEVEL
		}

		ctx := utils.GetDgContext(c)
		ctx.NotLogSQL = rh.NotLogSQL
		ctx.EnableTracer = rh.EnableTracer

		var rt any
		req := new(T)
		if err := c.ShouldBind(req); err != nil {
			dglogger.Errorf(ctx, "bind request object error: %v", err)
			errMsg := ve.TranslateValidateError(err, ctx.Lang)
			if errMsg != "" {
				rt = result.SimpleFailByError(dgerr.SimpleDgError(errMsg))
			} else {
				rt = result.SimpleFailByError(err)
			}
		} else {
			rt = rh.BizHandler(c, ctx, req)
		}
		utils.SetRequestStructParam(c, req)

		if len(returnResultPostProcessors) > 0 {
			request := utils.MustRequest(c, ctx)
			for _, returnResultPostProcessor := range returnResultPostProcessors {
				returnResultPostProcessor(ctx, request, rt)
			}
		}

		cost := time.Since(start)
		if rh.SlowThreshold > 0 && cost > rh.SlowThreshold && len(slowThresholdProcessors) > 0 {
			request := utils.MustRequest(c, ctx)
			for _, slowThresholdProcessor := range slowThresholdProcessors {
				slowThresholdProcessor(ctx, request, rh.Remark, req, rh.SlowThreshold, cost)
			}
		}

		printBizHandlerLog(c, ctx, req, rt, cost, rh.LogLevel)

		if !c.Writer.Written() {
			c.JSON(http.StatusOK, rt)
		}

		c.Next()
	}
}

func printBizHandlerLog[T any](c *gin.Context, ctx *dgctx.DgContext, rp *T, rt any, cost time.Duration, ll LogLevel) {
	if ll == LOG_LEVEL_NONE {
		return
	}

	ctxJson := jsonDgContext(ctx)
	formatCost := cu.SimpleFormatDuration(cost)

	if ll == LOG_LEVEL_ALL {
		rpBytes, _ := json.Marshal(rp)
		rtBytes, _ := json.Marshal(rt)
		dglogger.Infof(ctx, "path: %s, context: %s, params: %s, result: %s, cost: %s", c.Request.URL.Path, ctxJson, rpBytes, rtBytes, formatCost)
	} else if ll == LOG_LEVEL_PARAM {
		rpBytes, _ := json.Marshal(rp)
		dglogger.Infof(ctx, "path: %s, context: %s, params: %s, cost: %s", c.Request.URL.Path, ctxJson, rpBytes, formatCost)
	} else if ll == LOG_LEVEL_RETURN {
		rtBytes, _ := json.Marshal(rt)
		dglogger.Infof(ctx, "path: %s, context: %s, result: %s, cost: %s", c.Request.URL.Path, ctxJson, rtBytes, formatCost)
	} else if ll == LOG_LEVEL_SIMPLE {
		dglogger.Infof(ctx, "path: %s, context: %s, cost: %s", c.Request.URL.Path, ctxJson, formatCost)
	}
}

func jsonDgContext(ctx *dgctx.DgContext) []byte {
	cc := &dgctx.DgContext{Platform: ctx.Platform, CompanyId: ctx.CompanyId, Source: ctx.Source, Client: ctx.Client, OutUserId: ctx.OutUserId}
	ctxJson, _ := json.Marshal(cc)
	return ctxJson
}

func AppendRequestApi[T any, V any](rh *RequestHolder[T, V], method string) {
	api := &RequestApi{
		Method:         method,
		BasePath:       rh.BasePath(),
		RelativePath:   rh.RelativePath,
		Remark:         rh.Remark,
		RequestObject:  new(T),
		ResponseObject: new(V),
		AiTool:         cloneAiToolConfig(rh.AiTool),
	}
	RequestApis = append(RequestApis, api)

	exportAiTool(api)
}
