// hint.go 网关错误附加说明字段（error.gateway_hint）的单一事实来源。
//
// 纪律（任务书 gateway-hint）：
//   - error.message 永远是上游 body 原文透传（5755fe3 透传原则不动）；
//     gateway_hint 只做与 message **并列**的网关视角补充说明，绝不替换/包装 message。
//   - 文案集中在本文件（一张 Kind 表 + 11133/11135 形态判定），按 ErrKind + 上下文
//     （请求带图/模型目录能力）映射，不散落 handler 的 if-else。
//   - 未覆盖形态返回空串 → 响应不带该字段（不编造）。
//   - hint 措辞是英文（错误响应面向客户端工具链，英文是通用口径）。
package upstream

import (
	"encoding/json"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// GatewayHint 按错误形态返回网关视角的补充说明（error.gateway_hint 字段值）。
// msg 是上游错误 body 原文（或 SSE error 帧 payload）；kind 是权威分类
// （Classify / *Error 信封）。返回空串 = 未覆盖形态，调用方不带字段。
//
// ctx 携带判定 hint 所需的请求侧上下文（零值合法，信息缺失时相关形态退为中性
// hint 或无 hint）：
//   - HasImage：请求体是否携带 image_url part（11133 的「模型不支持图片」指向前提）；
//   - Model / ModelInCatalog / ModelSupportsImages：模型目录对该模型的
//     supports_images 声明（目录未收录 → 不做「不支持」判定，防查不到误判成不支持）。
//
// 判定次序：11133/11135 上游业务码**先于** Kind 表——实测这两族归 ErrClient/
// ErrBadParams 皆有可能（Classify 词表不含 11133），hint 层自带判定（hint 是补充
// 说明非权威分类，误判代价只是多一条中性补充说明）；其余走 Kind 一对一映射。
func GatewayHint(kind ErrKind, msg string, ctx HintContext) string {
	// 11133 model_param_invalid 家族（图片回归实测：不支持图片的模型传图，或任意
	// 参数被模型供应商拒绝）。只有请求确实带图、且目录能对该模型做出「不支持图片」
	// 的判定时才给「换模型」指向，否则退中性参数形态（可能是任意参数问题，不点名图片）。
	if isModelParamInvalid(msg) {
		if ctx.HasImage && ctx.ModelInCatalog && !ctx.ModelSupportsImages {
			return "model " + ctx.Model + " does not support images; pick one with supports_images=true from /v1/models"
		}
		return "request parameters were rejected by the model provider; check message format and model capabilities"
	}
	// 11135 invalid_image_data 家族（图片数据无效，Discussion #77 实测形态）。
	if isInvalidImageData(msg) {
		return "image data rejected by upstream; use a real/valid image, may need a new conversation"
	}
	switch kind {
	case ErrPromptTooLong:
		return "request context exceeds the model's limit; reduce history/message size"
	case ErrImageInvalid:
		return "image request was rejected by upstream; check image_url format and image data"
	case ErrToolSequence:
		// 11148：消息序列里 assistant 的 tool_calls 与后续 tool 结果对不上。
		// 客户端能直接动手修——补齐缺失的 tool 回复，或干脆重开一轮会话。
		return "tool_calls and tool results do not match; keep every assistant tool_calls paired with matching tool replies, or start a new conversation"
	case ErrWafBlock:
		// 账号级 WAF 403 与 IP 级 fail-fast 同 hint：两者对客户端的动作一致
		// （等待窗口过去再试，换号/立刻重试无意义）。
		return "upstream WAF blocked the gateway; retry after the block window"
	case ErrSoftRate:
		return "rate limited by upstream; retry after reset"
	case ErrAccountFault:
		return "account-level fault at upstream (auth/quota state); the gateway will rotate or disable this account"
	case ErrChannelRefused:
		// 11128 通道校验失败：账号健康，问题在请求指纹/出口通道。给可操作的排查指向。
		return "upstream rejected the request channel (it may not look like the official client); check user-agent/headers or an intercepting proxy, then retry"
	case ErrSessionDead:
		return "account session expired at upstream; the account is disabled until re-login"
	case ErrHardCredit:
		return "account credits exhausted at upstream; waiting for daily check-in to restore"
	case ErrUpstreamBusy:
		// 6020 queue.waiting / 6021 queue.full：渠道级排队/容量满载。措辞明确
		// 「不是账号问题」，并说明网关已轮转过所有账号（继续换号无意义），
		// 指引客户端按 Retry-After 等待后重试（SDK 指数退避天然适配）。
		return "upstream queue is full (6020/6021); this is a channel-level issue, not an account problem; every account was already tried, so retry after the Retry-After delay"
	case ErrModelBlocked:
		// 11158「该账号类型无权使用该模型」：换到有权限的号仍可能成功，故给换号建议。
		return "this account type is not allowed to use the model; retry on another account, or switch model"
	case ErrModelMissing:
		// 11102「该模型 id 上游不存在」：换号无用（换遍全池一字不差），只能换模型名。
		// 点名「id 大小写敏感、display name 不算 id」——这是实测最常见的触发方式
		// （客户端把 DeepSeek-V4.1-Flash 当 id 发）。可核对清单指 /v1/models。
		return "upstream does not have this model id; retrying on another account will not help. model ids are case-sensitive and display names are not ids — check the exact id against /v1/models"
	case ErrContentBlocked:
		// 措辞不含 "upstream"：content_blocked 响应有不含上游字样的既有口径
		// （handler_test 的泄漏守卫），hint 遵守同一口径。
		return "request content was rejected by content policy; adjust the prompt and retry"
	default:
		// ErrNone/ErrNotFound/ErrServer/ErrBadParams/ErrClient 等未覆盖形态：无 hint。
		return ""
	}
}

// HintContext gateway_hint 判定所需的请求侧上下文（handler 侧组装，见
// Handler.hintContext）。零值合法。
type HintContext struct {
	Model               string // 请求裸模型名（可空）
	HasImage            bool   // 请求体是否携带 image_url part
	ModelSupportsImages bool   // 模型目录 supports_images 声明（仅 ModelInCatalog 时有意义）
	ModelInCatalog      bool   // 模型目录是否收录该模型（「不支持」判定的前提）
}

// noHealthyHint 本地调度类错误（池中无健康号可用/传输层抖动，无上游原文可透传）
// 的固定 hint。不进 GatewayHint：它没有 ErrKind，是网关自己的调度事实。
const noHealthyHint = "no healthy account available in pool; check /status or retry later"

// NoHealthyAccountHint 本地调度错误的 gateway_hint（与 no_healthy_account code 配套）。
func NoHealthyAccountHint() string { return noHealthyHint }

// FrameHintFunc 返回 SSE error 帧的 gateway_hint 判定函数（Stream 的可选参数）。
// ctxFn 惰性求值：仅在实际撞到 error 帧才调用（正常流零开销，模型目录查询
// 不会为每个成功请求触发）。
func FrameHintFunc(ctxFn func() HintContext) func(string) string {
	return func(payload string) string {
		if payload == "" || payload == "[DONE]" {
			return ""
		}
		return GatewayHint(FrameKind(payload), payload, ctxFn())
	}
}

// FrameKind 从 SSE error 帧 payload 判定 ErrKind：6004 模型级限流的流式形态
// （IsModelRateLimit 对帧 JSON 直接命中）优先；其余取帧内 error.message 走
// Classify（请求级 400 口径）。判不出 → ErrNone（无 hint）。
func FrameKind(payload string) ErrKind {
	if IsModelRateLimit(payload) {
		return ErrSoftRate
	}
	// 容量业务码位于 error 信封的独立 code 字段，不能只取 error.message 后分类，
	// 否则流内 14003/6020/6021 会丢失类型并退化成普通客户端错误。
	if kind := Classify(http.StatusTooManyRequests, payload); kind == ErrModelBusy || kind == ErrUpstreamBusy {
		return kind
	}
	var f struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal([]byte(payload), &f) != nil || f.Error.Message == "" {
		return ErrNone
	}
	return Classify(http.StatusBadRequest, f.Error.Message)
}

// isModelParamInvalid 上游 11133 body 判定（code 11133 / extError.code=
// model_param_invalid / msg 文案家族）。子串口径：hint 是补充说明非权威分类，
// 宁宽勿漏。
func isModelParamInvalid(body string) bool {
	lower := strings.ToLower(body)
	return codeMarker(lower, "11133") ||
		strings.Contains(lower, "model_param_invalid") ||
		strings.Contains(lower, "invalid request parameters") ||
		strings.Contains(lower, "request parameters do not meet the current model requirements")
}

// isInvalidImageData 上游 11135 body 判定（code 11135 / invalid_image_data /
// "replace the image" msg 家族）。
func isInvalidImageData(body string) bool {
	lower := strings.ToLower(body)
	return codeMarker(lower, "11135") ||
		strings.Contains(lower, "invalid_image_data") ||
		strings.Contains(lower, "replace the image")
}

// codeMarker JSON code 字段命中（`"code":N` / `"code": N` / `"code":"N"` 形态，
// 与 IsModelBlocked 的 code 判定同容差口径）。lower 须为小写 body。
func codeMarker(lower, code string) bool {
	for _, v := range []string{`"code":` + code, `"code": ` + code, `"code":"` + code + `"`, `"code": "` + code + `"`, `"code":" ` + code + `"`, `"code": '` + code + `'`} {
		if strings.Contains(lower, v) {
			return true
		}
	}
	return false
}

// BusinessCode 从上游错误体里取业务错误码（11101/11128/6004 这类）；取不到返回 0。
//
// 只取数字码、不取 msg：请求日志的既有约定是「只写元数据，不写响应正文」，
// 错误码足以定位问题类别（例如 11101 即请求体反序列化失败）。
func BusinessCode(body []byte) int {
	if len(body) == 0 || len(body) > 1<<16 {
		return 0
	}
	m := businessCodeRe.FindSubmatch(body)
	if len(m) < 2 {
		return 0
	}
	n, err := strconv.Atoi(string(m[1]))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

var businessCodeRe = regexp.MustCompile(`"code"\s*:\s*"?([0-9]{3,6})"?`)

// 官方 classifyErrorDetail（内置 CLI codebuddy-lite-wb.mjs）的确定性码表。
//
// 为什么需要这张表：上游把「额度耗尽」「授权过期」「未激活」全都套在 **429** 上返回，
// 而 429 只说明"这次没成"，不说明原因。只看状态码会把三者一律当成可自愈的软限流：
//
//   - 额度耗尽 → 冷却 10 分钟回来还是空，白等；
//   - 授权过期 → 冷却 → 恢复 → 再失败，无限循环，且日志里看不出真正原因。
//
// 官方口径是**业务码优先于状态码**：命中即分类，与 HTTP 状态无关。这里照抄语义，
// 取码口径同 hasBusinessCode（递归 walk JSON，字符串/数字都认）。
var (
	// quotaExhaustedCodes 官方 subcategory = quota_balance_exhausted：
	// 额度真的用完了，等不来（要靠签到/领包补充）→ 硬冷却到次日 04:00。
	quotaExhaustedCodes = []string{
		"14001", // UsageLimitExceeded
		"14002", // UsageLimitExceeded（另一变体，官方同样归 balance_exhausted）
		"14012", // UsageLimitExceededEnterprise
		"14013", // UsageLimitExceededTencent
		"14014", // UsageLimitEnterpriseExhausted
		"14018", // UsageLimitUserExhausted
		"14019", // UsageLimitNoTokenBudget
	}
	// accountStateCodes 账号状态问题：授权过期 / 未开通，重试等不来自愈。
	// 只能重新登录或补完开通流程，因此归账号级故障而非限流。
	accountStateCodes = []string{
		"14015", // UsageLimitLicenseExpired —— 官方 category=auth / subcategory=auth_expired
		"14016", // UsageLimitEnterpriseNotActivated —— quota_not_activated
		"14017", // UsageLimitUserNotActivated —— quota_not_activated
	}
)

// officialCodeKind 按官方码表给出确定性分类；不在表内返回 ErrNone，
// 由调用方继续走既有判定（文案 / 其他业务码 / 状态码兜底）。
func officialCodeKind(body string) ErrKind {
	if !strings.Contains(body, `"code"`) {
		return ErrNone
	}
	for _, c := range quotaExhaustedCodes {
		if hasBusinessCode(body, c) {
			return ErrHardCredit
		}
	}
	for _, c := range accountStateCodes {
		if hasBusinessCode(body, c) {
			return ErrAccountFault
		}
	}
	return ErrNone
}

// AccountFaultReason 账号级故障在冷却台账里的原因文案，带上**实际**命中的业务码。
//
// 此前 handler 恒写 "account fault (14017)"：码表只有 14017 时没毛病，扩到
// 14015/14016 之后，授权过期会被标成 trial not activated，面板上看不出真因，
// 排查方向直接跑偏。
func AccountFaultReason(body string) string {
	for _, c := range accountStateCodes {
		if hasBusinessCode(body, c) {
			return "account fault (" + c + ")"
		}
	}
	return "account fault"
}
