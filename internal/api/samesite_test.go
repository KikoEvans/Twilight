package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prejudice-studio/twilight/internal/config"
)

// TestResolveSameSiteDegradesNoneWithoutSecure 是 SEC-008 的 DB-free 回归。
//
// 为什么不复用 app_test.go 的 TestSessionCookieSameSiteNoneWithoutSecureDegradesToLax：
// 那个用例经 newTestApp(t) 构造 App，需要 TWILIGHT_TEST_DSN；在只有本地 Go 工具链的
// 环境里它会被 SKIP，缺陷因此长期未被发现（真库实测得到 got 4 = SameSiteNoneMode）。
// 这里的被测对象 resolveSameSite 是纯函数，不触碰 Store / PostgreSQL，所以在任何
// 环境都会真实执行。
//
// 覆盖矩阵：none×secure(false/true)、strict、lax，以及沿用 sameSite 默认分支的
// 空串 / 未知值 / 大小写混合，确保降级只作用于"None 且未启用 Secure"这一格，
// 其余取值的行为与改造前完全一致。
func TestResolveSameSiteDegradesNoneWithoutSecure(t *testing.T) {
	cases := []struct {
		name   string
		value  string
		secure bool
		want   http.SameSite
	}{
		// 缺陷修复点：None 缺 Secure 必须降级，否则浏览器拒收整条 cookie。
		{name: "none_without_secure_degrades_to_lax", value: "none", secure: false, want: http.SameSiteLaxMode},
		// 合法组合保持不变：真正的跨站部署依赖 None + Secure。
		{name: "none_with_secure_stays_none", value: "none", secure: true, want: http.SameSiteNoneMode},
		// strict 与 secure 无关。
		{name: "strict_ignores_secure_false", value: "strict", secure: false, want: http.SameSiteStrictMode},
		{name: "strict_ignores_secure_true", value: "strict", secure: true, want: http.SameSiteStrictMode},
		// lax 原样保留。
		{name: "lax_stays_lax_secure_false", value: "lax", secure: false, want: http.SameSiteLaxMode},
		{name: "lax_stays_lax_secure_true", value: "lax", secure: true, want: http.SameSiteLaxMode},
		// 默认分支语义不变：空串 / 未知值 / 大小写混合都回退 Lax。
		{name: "empty_value_falls_back_to_lax", value: "", secure: true, want: http.SameSiteLaxMode},
		{name: "unknown_value_falls_back_to_lax", value: "bogus", secure: true, want: http.SameSiteLaxMode},
		{name: "mixed_case_none_without_secure_degrades", value: "NoNe", secure: false, want: http.SameSiteLaxMode},
		{name: "mixed_case_none_with_secure_stays_none", value: "NoNe", secure: true, want: http.SameSiteNoneMode},
		{name: "mixed_case_strict_stays_strict", value: "Strict", secure: true, want: http.SameSiteStrictMode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveSameSite(tc.value, tc.secure); got != tc.want {
				t.Fatalf("resolveSameSite(%q, secure=%t) = %v, want %v", tc.value, tc.secure, got, tc.want)
			}
		})
	}
}

// TestSameSiteDefaultBranchUnchanged 锁定 sameSite(value) 的既有语义没被改动：
// 降级只在 resolveSameSite 里发生，sameSite 仍然"None 就是 None"，避免后续有人
// 误以为 sameSite 已经自带降级而删掉 resolveSameSite 的那一层。
func TestSameSiteDefaultBranchUnchanged(t *testing.T) {
	cases := []struct {
		value string
		want  http.SameSite
	}{
		{"strict", http.SameSiteStrictMode},
		{"strict ", http.SameSiteLaxMode}, // 未 TrimSpace：沿用既有默认分支
		{"none", http.SameSiteNoneMode},
		{"lax", http.SameSiteLaxMode},
		{"", http.SameSiteLaxMode},
		{"unknown", http.SameSiteLaxMode},
	}
	for _, tc := range cases {
		if got := sameSite(tc.value); got != tc.want {
			t.Fatalf("sameSite(%q) = %v, want %v", tc.value, got, tc.want)
		}
	}
}

// newCookieOnlyApp 构造一个只带 runtime 配置的 App，不创建 Store / Redis。
// setSessionCookie / clearSessionCookie 只读配置与 cookieDomain()，因此这条路径
// 可以在没有 PostgreSQL（也没有 TWILIGHT_TEST_DSN）的环境里完整验证。
func newCookieOnlyApp(cfg config.Config) *App {
	app := &App{}
	app.runtime.Store(&runtimeState{cfg: cfg})
	return app
}

// TestSessionCookieAttributesWithoutDatabase 是 SEC-008 的端到端 DB-free 回归：
// 直接断言 setSessionCookie / clearSessionCookie 写出的 Set-Cookie 属性，覆盖
// "设置与清除两条路径都走同一降级决策"，且不依赖数据库（对比 app_test.go 里
// 需要 newTestApp 的同名场景会被 SKIP）。
func TestSessionCookieAttributesWithoutDatabase(t *testing.T) {
	cases := []struct {
		name     string
		sameSite string
		secure   bool
		want     http.SameSite
	}{
		// 缺陷修复点：None + 非 Secure 浏览器会拒收，必须降级。
		{name: "none_without_secure_degrades", sameSite: "none", secure: false, want: http.SameSiteLaxMode},
		// 合法跨站组合保持 None。
		{name: "none_with_secure_stays_none", sameSite: "none", secure: true, want: http.SameSiteNoneMode},
		{name: "strict_stays_strict", sameSite: "strict", secure: false, want: http.SameSiteStrictMode},
		{name: "lax_stays_lax", sameSite: "lax", secure: true, want: http.SameSiteLaxMode},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			app := newCookieOnlyApp(config.Config{SessionCookie: "twilight_session", CookieSameSite: tc.sameSite, CookieSecure: tc.secure})

			setRec := httptest.NewRecorder()
			app.setSessionCookie(setRec, "tok", time.Now().Add(time.Hour))
			setCookie := findCookie(setRec.Result().Cookies(), app.cfg().SessionCookie)
			if setCookie == nil {
				t.Fatal("setSessionCookie emitted no cookie")
			}
			if setCookie.SameSite != tc.want {
				t.Fatalf("set SameSite = %v, want %v", setCookie.SameSite, tc.want)
			}
			if setCookie.Secure != tc.secure {
				t.Fatalf("set Secure = %t, want %t", setCookie.Secure, tc.secure)
			}

			// 清除路径必须与设置路径同口径，否则登出会留下"策略不同"的 cookie。
			clearRec := httptest.NewRecorder()
			app.clearSessionCookie(clearRec)
			clearCookie := findCookie(clearRec.Result().Cookies(), app.cfg().SessionCookie)
			if clearCookie == nil {
				t.Fatal("clearSessionCookie emitted no cookie")
			}
			if clearCookie.SameSite != setCookie.SameSite {
				t.Fatalf("clear SameSite = %v, want %v (must match set)", clearCookie.SameSite, setCookie.SameSite)
			}
			if clearCookie.Secure != setCookie.Secure {
				t.Fatalf("clear Secure = %t, want %t (must match set)", clearCookie.Secure, setCookie.Secure)
			}
			if clearCookie.MaxAge != -1 {
				t.Fatalf("clear MaxAge = %d, want -1", clearCookie.MaxAge)
			}
		})
	}
}
