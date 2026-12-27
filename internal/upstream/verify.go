package upstream

import (
	"errors"
	"net/http"
	"strings"

	"github.com/linguo2625469/workbuddy2api-panel/internal/auth"
)

// VerifyVerdict 是裸网关 401 经 refresh 求证后的结论。
type VerifyVerdict int

const (
	VerifyAlive VerifyVerdict = iota
	VerifyDead
	VerifyInconclusive
	// VerifyRevoked：上游明确作废了刷新凭据（Keycloak invalid_grant / revoked）。
	// 与 VerifyDead 的区别不是「死没死」，而是「为什么死」——它决定账号怎么处置：
	// Dead 可能只是抖动（走连续计数），Revoked 除了重新登录没有第二条路（走冷却，
	// 绝不能写成永久 disabled）。
	VerifyRevoked
)

func (v VerifyVerdict) String() string {
	switch v {
	case VerifyAlive:
		return "alive"
	case VerifyDead:
		return "dead"
	case VerifyRevoked:
		return "revoked"
	default:
		return "inconclusive"
	}
}

// IsSessionRevoked 判断一次刷新拒绝是否属于「上游已作废该凭据」。
//
// Keycloak 在 refresh token reuse 检测命中、用户改密、管理员踢下线或会话族过期时
// 返回 12153 + invalid_grant，实测正文：
//
//	12153:refresh token failed:idsvc token: invalid_grant: refresh token revoked (http 401)
//
// 这类拒绝不可恢复：换任何请求形态（X-Refresh-Token / Authorization: Bearer /
// 补 X-User-Id）都回同一句，重试多少次都一样，唯一出路是重新登录。所以它必须和
// 「临时失败」分开处置——写成永久 disabled 会让 keepalive 也跳过这个号，账号从此
// 失去自愈机会（人工 revive 后几个请求内又被判死，如此反复）。
func IsSessionRevoked(status int, msg string) bool {
	if status < 400 || status >= 500 {
		return false
	}
	m := strings.ToLower(msg)
	for _, k := range []string{"revoked", "invalid_grant", "not active"} {
		if strings.Contains(m, k) {
			return true
		}
	}
	return false
}

// VerifySessionByRefresh 复用现有刷新及 singleflight 求证会话。
// 只有应用层明确的 4xx 拒绝才判死；网络、限流和边缘拦截均无明确判词；
// 其中 invalid_grant / revoked 这类「凭据已作废」单独判为 VerifyRevoked。
// 成功后的凭证落盘与账号状态处理由调用方负责。
func (c *Client) VerifySessionByRefresh(a *auth.Auth) VerifyVerdict {
	if c == nil || a == nil || strings.TrimSpace(a.RefreshTokenValue()) == "" {
		return VerifyInconclusive
	}
	err := c.RefreshToken(a)
	if err == nil {
		return VerifyAlive
	}
	var re *Error
	if !errors.As(err, &re) {
		return VerifyInconclusive
	}
	// 作废优先于一切：网关 401 页和 WAF 403 页里都不可能出现 invalid_grant，但
	// 反过来一条 revoked 的 401 若先被网关判据拦下就会落到 Inconclusive（= 既不冷却
	// 也不处置），账号于是被反复选中、反复被拒。
	if IsSessionRevoked(re.Status, re.Msg) {
		return VerifyRevoked
	}
	if re.Status >= 500 || re.Status == http.StatusTooManyRequests ||
		IsGatewayUnauthorized(re.Status, re.Msg) || IsWafBlocked(re.Status, re.Msg) {
		return VerifyInconclusive
	}
	if re.Status >= 400 && re.Status < 500 {
		return VerifyDead
	}
	return VerifyInconclusive
}
