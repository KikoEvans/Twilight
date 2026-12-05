package api

import "net/http"

// session_cookie.go 集中"会话 cookie 属性最终取值"的纯决策。
//
// 背景（SEC-008）：cookie 的 SameSite=None 必须与 Secure 同时成立，否则浏览器
// 按规范直接拒收该 cookie，表现为"登录接口 200、但会话不生效"，用户被踢回未登录
// 态且看不到任何原因。历史实现里 setSessionCookie / clearSessionCookie 各自调用
// sameSite(value)，不感知 Secure，因此 cookie_samesite=none + session_cookie_secure
// =false 会原样下发 SameSite=None。
//
// 本文件把该决策抽成不依赖 App / Store / 数据库的纯函数，让 DB-free 单元测试
// （samesite_test.go）在任意环境都能执行——既有 cookie 行为测试走 newTestApp，
// 没有 TWILIGHT_TEST_DSN 时会被 SKIP，正是这个缺陷能长期潜伏的原因。

// resolveSameSite 返回会话 cookie 实际应当下发的 SameSite 策略。
//
// 与 sameSite(value) 的唯一区别是把 Secure 纳入决策，承载
// "SameSite=None 且未启用 Secure ⇒ 降级 Lax" 这条浏览器约束。降级只会让策略
// 更严格，不会放宽跨站能力；Secure 本身仍由调用方按配置写入，本函数不改它。
//
// 取值口径（与 app_test.go 的
// TestSessionCookieSameSiteNoneWithoutSecureDegradesToLax 一致）：
//   - "strict"                                  -> http.SameSiteStrictMode
//   - "lax" / 空串 / 未知值 / 带空格或大小写混合  -> http.SameSiteLaxMode（沿用 sameSite 的默认分支）
//   - "none" + secure=true                      -> http.SameSiteNoneMode
//   - "none" + secure=false                      -> http.SameSiteLaxMode（降级）
func resolveSameSite(value string, secure bool) http.SameSite {
	mode := sameSite(value)
	if mode == http.SameSiteNoneMode && !secure {
		return http.SameSiteLaxMode
	}
	return mode
}
