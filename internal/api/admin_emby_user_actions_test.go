package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prejudice-studio/twilight/internal/config"
	"github.com/prejudice-studio/twilight/internal/store"
)

func TestValidateStrongPassword(t *testing.T) {
	if ok, _ := validateStrongPassword("short1A", "password"); ok {
		t.Fatal("password shorter than eight characters must be rejected")
	}
	if ok, _ := validateStrongPassword("lowercase1", "password"); ok {
		t.Fatal("password without uppercase letters must be rejected")
	}
	if ok, _ := validateStrongPassword("UppercaseA", "password"); ok {
		t.Fatal("password without digits must be rejected")
	}
	if ok, _ := validateStrongPassword("StrongPass123", "password"); !ok {
		t.Fatal("password containing upper, lower and digit should be accepted")
	}
	if ok, _ := validateStrongPassword(strings.Repeat("StrongPass123", 11), "password"); ok {
		t.Fatal("password longer than 128 bytes must be rejected")
	}
}

// TestAdminEmbyUserToggleByIdLinked 验证设备审查页按 emby_user_id 单独禁用 Emby：
// 已关联本地用户时 Emby 被关停、本地 EmbyDisabled 镜像置真、Web 账号不变；Policy 回
// 204 空 body 也能成功（回归 unexpected end of JSON input 修复）。
func TestAdminEmbyUserToggleByIdLinked(t *testing.T) {
	app := newTestApp(t)
	adminCookies := registerAndLogin(t, app, "admin", "Admin123456")

	user, err := app.store().CreateUser(store.User{
		Username:     "linkedemby",
		Role:         store.RoleNormal,
		Active:       true,
		EmbyID:       "emby-linked",
		EmbyUsername: "linkedemby",
	})
	if err != nil {
		t.Fatal(err)
	}

	disabled := false
	app.cfg().EmbyToken = "emby-token"
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/Users/emby-linked":
			w.Header().Set("Content-Type", "application/json")
			// 回读真实状态：handler 在写入后会再 GET 一次确认 IsDisabled 已落地，
			// 固定返回 false 会让"禁用成功"被误判为失败。
			_, _ = fmt.Fprintf(w, `{"Id":"emby-linked","Name":"linkedemby","Policy":{"IsDisabled":%t,"IsAdministrator":false}}`, disabled)
		case r.Method == http.MethodPost && r.URL.Path == "/Users/emby-linked/Policy":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["IsDisabled"] == true {
				disabled = true
			}
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected Emby request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer emby.Close()
	app.cfg().EmbyURL = emby.URL

	headers := map[string]string{"X-Twilight-Client": "webui"}
	resp := doJSONWithHeaders(app, http.MethodPost, "/api/v1/admin/emby/users/emby-linked/disable", "", adminCookies, headers)
	if resp.Code != http.StatusOK {
		t.Fatalf("emby-id disable status=%d body=%s", resp.Code, resp.Body.String())
	}
	if !disabled {
		t.Fatal("expected remote Emby IsDisabled=true")
	}
	updated, _ := app.store().User(user.UID)
	if !updated.Active {
		t.Fatal("web account must stay active")
	}
	if !updated.EmbyDisabled {
		t.Fatal("EmbyDisabled mirror should be true for linked user")
	}
}

func TestSchedulerCleanupEmbyDevicesUsesDocumentedDeviceAPI(t *testing.T) {
	app := newTestApp(t)
	_ = registerAndLogin(t, app, "admin", "Admin123456")
	if _, err := app.store().CreateUser(store.User{
		Username:     "protected",
		Role:         store.RoleAdmin,
		Active:       true,
		EmbyID:       "emby-protected",
		EmbyUsername: "protected",
	}); err != nil {
		t.Fatal(err)
	}

	deleted := []string{}
	var deletedMu sync.Mutex
	app.cfg().EmbyToken = "emby-token"
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/Devices":
			_, _ = w.Write([]byte(`{"Items":[
				{"Id":"device-playing","Name":"TV","AppName":"Emby Theater","LastUserId":"emby-user","LastUserName":"normal"},
				{"ReportedId":"reported-device","Name":"Phone","AppName":"CineDock","LastUserId":"emby-user","LastUserName":"normal"},
				{"Id":"twilight-client","Name":"Twilight","AppName":"Twilight","LastUserId":"emby-user","LastUserName":"normal"},
				{"Id":"protected-device","Name":"Admin Phone","AppName":"Emby","LastUserId":"emby-protected","LastUserName":"protected"}
			]}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/Devices":
			deletedMu.Lock()
			deleted = append(deleted, r.URL.Query().Get("Id"))
			deletedMu.Unlock()
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Fatalf("unexpected Emby request: %s %s", r.Method, r.URL.RequestURI())
		}
	}))
	defer emby.Close()
	app.cfg().EmbyURL = emby.URL

	req := httptest.NewRequest(http.MethodPost, "/scheduler", strings.NewReader(`{"runtime_params":{"dry_run":false,"max_workers":2}}`))
	summary, _, err := app.runSchedulerJob(req, "cleanup_emby_devices")
	if err != nil {
		t.Fatalf("cleanup_emby_devices returned err: %v", err)
	}
	if int(numeric(summary["deleted"])) != 2 || int(numeric(summary["skipped_twilight"])) != 1 || int(numeric(summary["skipped_protected"])) != 1 {
		t.Fatalf("unexpected summary: %+v", summary)
	}
	deletedMu.Lock()
	got := strings.Join(deleted, ",")
	deletedMu.Unlock()
	if !strings.Contains(got, "device-playing") || !strings.Contains(got, "reported-device") || strings.Contains(got, "twilight-client") || strings.Contains(got, "protected-device") {
		t.Fatalf("deleted device ids = %#v", deleted)
	}
}

// TestAdminEmbyUserToggleByIdBlocksEmbyAdmin 验证按 emby_user_id 操作时，远端是 Emby
// 管理员的账号会被拒绝（403），且不会发出任何 Policy 写入。
func TestAdminEmbyUserToggleByIdBlocksEmbyAdmin(t *testing.T) {
	app := newTestApp(t)
	adminCookies := registerAndLogin(t, app, "admin", "Admin123456")

	app.cfg().EmbyToken = "emby-token"
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/Users/emby-admin":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"Id":"emby-admin","Name":"server-admin","Policy":{"IsDisabled":false,"IsAdministrator":true}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/Users/emby-admin/Policy":
			t.Fatalf("must not write policy for an Emby admin account")
		default:
			t.Fatalf("unexpected Emby request: %s %s", r.Method, r.URL.Path)
		}
	}))
	defer emby.Close()
	app.cfg().EmbyURL = emby.URL

	headers := map[string]string{"X-Twilight-Client": "webui"}
	resp := doJSONWithHeaders(app, http.MethodPost, "/api/v1/admin/emby/users/emby-admin/disable", "", adminCookies, headers)
	if resp.Code != http.StatusForbidden {
		t.Fatalf("disabling an Emby admin should be 403, got %d body=%s", resp.Code, resp.Body.String())
	}
}

// TestAdminRefreshScopeTelegramSkipsEmby 验证 scope=telegram 时只刷新 Telegram 用户名，
// 完全不触碰 Emby（Emby 端任何请求都视为错误）。
func TestAdminRefreshScopeTelegramSkipsEmby(t *testing.T) {
	app := newTestApp(t)
	adminCookies := registerAndLogin(t, app, "admin", "Admin123456")

	user, err := app.store().CreateUser(store.User{
		Username:         "scopetg",
		Role:             store.RoleNormal,
		Active:           false,
		TelegramID:       8888,
		TelegramUsername: "old",
		EmbyID:           "emby-scope",
		EmbyUsername:     "scopetg",
	})
	if err != nil {
		t.Fatal(err)
	}

	app.cfg().TelegramMode = true
	app.cfg().TelegramBotToken = "123:ABC"
	tg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/bot123:ABC/getChat" {
			t.Fatalf("unexpected telegram path: %s", r.URL.Path)
		}
		_, _ = w.Write([]byte(`{"ok":true,"result":{"id":8888,"type":"private","username":"newtg"}}`))
	}))
	defer tg.Close()
	app.cfg().TelegramAPIURL = tg.URL

	app.cfg().EmbyToken = "emby-token"
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatalf("Emby must not be called for scope=telegram: %s %s", r.Method, r.URL.Path)
	}))
	defer emby.Close()
	app.cfg().EmbyURL = emby.URL

	headers := map[string]string{"X-Twilight-Client": "webui"}
	path := fmt.Sprintf("/api/v1/admin/users/%d/refresh-status", user.UID)
	resp := doJSONWithHeaders(app, http.MethodPost, path, `{"scope":"telegram"}`, adminCookies, headers)
	if resp.Code != http.StatusOK {
		t.Fatalf("scope telegram status=%d body=%s", resp.Code, resp.Body.String())
	}
	if updated, _ := app.store().User(user.UID); updated.TelegramUsername != "newtg" {
		t.Fatalf("telegram username = %q, want newtg", updated.TelegramUsername)
	}
}

// ---- 问题 4：前台解绑后管理员可重新启用远端 Emby 账号 ----

// fakeEmbyDirectory 是测试用的最小 Emby 目录：记录 IsDisabled 状态与 Policy 写入，
// 供"启停—回读"链路断言。ignorePolicyWrites=true 模拟"Emby 接受 2xx 但忽略写入"，
// 用于验证 handler 的回读校验能把这种静默失败翻译成 502。
type fakeEmbyDirectory struct {
	mu                 sync.Mutex
	disabled           map[string]bool
	admins             map[string]bool
	names              map[string]string
	policyWrites       map[string]int
	ignorePolicyWrites bool
}

func newFakeEmbyDirectory() *fakeEmbyDirectory {
	return &fakeEmbyDirectory{
		disabled:     map[string]bool{},
		admins:       map[string]bool{},
		names:        map[string]string{},
		policyWrites: map[string]int{},
	}
}

func (f *fakeEmbyDirectory) seed(id string, disabled, admin bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.disabled[id] = disabled
	f.admins[id] = admin
	f.names[id] = id
}

func (f *fakeEmbyDirectory) isDisabled(id string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.disabled[id]
}

func (f *fakeEmbyDirectory) writes(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.policyWrites[id]
}

func (f *fakeEmbyDirectory) handler(t *testing.T) http.HandlerFunc {
	t.Helper()
	return func(w http.ResponseWriter, r *http.Request) {
		const prefix = "/Users/"
		if !strings.HasPrefix(r.URL.Path, prefix) {
			t.Fatalf("unexpected Emby request: %s %s", r.Method, r.URL.Path)
			return
		}
		rest := strings.TrimPrefix(r.URL.Path, prefix)
		if r.Method == http.MethodPost && strings.HasSuffix(rest, "/Policy") {
			id := strings.TrimSuffix(rest, "/Policy")
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			f.mu.Lock()
			f.policyWrites[id]++
			ignore := f.ignorePolicyWrites
			if !ignore {
				if disabled, okBody := body["IsDisabled"].(bool); okBody {
					f.disabled[id] = disabled
				}
			}
			f.mu.Unlock()
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if r.Method != http.MethodGet {
			t.Fatalf("unexpected Emby request: %s %s", r.Method, r.URL.Path)
			return
		}
		id := rest
		f.mu.Lock()
		disabled := f.disabled[id]
		admin := f.admins[id]
		name := f.names[id]
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"Id":%q,"Name":%q,"Policy":{"IsDisabled":%t,"IsAdministrator":%t}}`, id, name, disabled, admin)
	}
}

// TestAdminEmbyUserToggleByIdUnlinkedEnableRecoversUnboundAccount 是问题 4 的核心回归：
// 用户前台解绑 → 远端账号被禁用且本地 EmbyID 清空（unlinked）→ 管理员必须能显式
// 重新启用，并且启用后用远端回读确认真的是 IsDisabled=false。
func TestAdminEmbyUserToggleByIdUnlinkedEnableRecoversUnboundAccount(t *testing.T) {
	app := newTestApp(t)
	// newTestApp 用结构体字面量构造配置，审计开关默认为 false；本用例要断言
	// "解绑账号启用会写审计"，必须显式开启。
	app.cfg().AuditLogEnabled = true
	adminCookies := registerAndLogin(t, app, "admin", "Admin123456")
	// 本地存在一个 EmbyID 已被清空的用户（前台解绑后的状态）。
	if _, err := app.store().CreateUser(store.User{Username: "unbound-owner", Role: store.RoleNormal, Active: false}); err != nil {
		t.Fatal(err)
	}

	dir := newFakeEmbyDirectory()
	dir.seed("emby-orphan", true, false) // 解绑流程留下的远端禁用账号
	app.cfg().EmbyToken = "emby-token"
	emby := httptest.NewServer(dir.handler(t))
	defer emby.Close()
	app.cfg().EmbyURL = emby.URL

	headers := map[string]string{"X-Twilight-Client": "webui"}
	resp := doJSONWithHeaders(app, http.MethodPost, "/api/v1/admin/emby/users/emby-orphan/enable", "", adminCookies, headers)
	if resp.Code != http.StatusOK {
		t.Fatalf("enable unlinked status=%d body=%s", resp.Code, resp.Body.String())
	}
	if dir.isDisabled("emby-orphan") {
		t.Fatal("remote Emby account must be enabled after admin enable")
	}
	body := resp.Body.String()
	for _, want := range []string{`"emby_enabled":true`, `"is_disabled":false`, `"linked":false`, `"sync_status":"unlinked"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("response missing %s: %s", want, body)
		}
	}
	if strings.Contains(body, "emby-token") {
		t.Fatalf("response leaked the Emby token: %s", body)
	}

	audited := false
	for _, entry := range app.store().ListAuditLogs() {
		if entry.Action != "emby_user_enable" {
			continue
		}
		if detail := entry.Detail; detail != nil {
			if id, _ := detail["emby_user_id"].(string); id == "emby-orphan" {
				audited = true
			}
		}
	}
	if !audited {
		t.Fatal("emby enable for an unlinked account must write an audit entry")
	}
}

// TestAdminEmbyUserToggleByIdLinkedProtectedStillRejected 锁定安全边界：本地受保护
// 账号（管理员/白名单）即使远端账号与本地绑定，也不能被单独启停。
func TestAdminEmbyUserToggleByIdLinkedProtectedStillRejected(t *testing.T) {
	app := newTestApp(t)
	adminCookies := registerAndLogin(t, app, "admin", "Admin123456")
	if _, err := app.store().CreateUser(store.User{Username: "protected-emby", Role: store.RoleAdmin, Active: true, EmbyID: "emby-protected"}); err != nil {
		t.Fatal(err)
	}

	dir := newFakeEmbyDirectory()
	dir.seed("emby-protected", false, false)
	app.cfg().EmbyToken = "emby-token"
	emby := httptest.NewServer(dir.handler(t))
	defer emby.Close()
	app.cfg().EmbyURL = emby.URL

	headers := map[string]string{"X-Twilight-Client": "webui"}
	resp := doJSONWithHeaders(app, http.MethodPost, "/api/v1/admin/emby/users/emby-protected/disable", "", adminCookies, headers)
	if resp.Code != http.StatusForbidden {
		t.Fatalf("protected linked account must be 403, got %d body=%s", resp.Code, resp.Body.String())
	}
	if writes := dir.writes("emby-protected"); writes != 0 {
		t.Fatalf("protected account must not receive a policy write, got %d", writes)
	}
}

// TestAdminEmbyUserToggleByIdLinkedWebDisabledStillRejected 锁定启用方向：本地仍
// 绑定但 Web 已禁用/已过期时，管理员不能通过 Emby 单独启用来绕过有效期。
//
// 真实缺陷复盘（t28）：本用例最初用 store.CreateUser({Active:false, EmbyID:...})
// 构造"Web 已禁用"的账号，但 CreateUser 会无条件把 Active 改写为 true
// （internal/store/store.go:1850），fixture 实际创建的是**启用状态**的账号，
// 于是 embyShouldEnableUser 返回真、启用被放行（真库 200）。生产判定本身没有错，
// 错在 fixture 没有真正造出禁用用户。现在改用 SetUserActiveAtomic（管理员禁用同款
// 状态迁移）并显式断言落库后的 Active==false，避免同类"被静默规范化"的假阴性。
func TestAdminEmbyUserToggleByIdLinkedWebDisabledStillRejected(t *testing.T) {
	app := newTestApp(t)
	adminCookies := registerAndLogin(t, app, "admin", "Admin123456")
	created, err := app.store().CreateUser(store.User{Username: "web-disabled", Role: store.RoleNormal, EmbyID: "emby-web-disabled"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.store().SetUserActiveAtomic(created.UID, false); err != nil {
		t.Fatal(err)
	}
	linked, okLinked := app.store().User(created.UID)
	if !okLinked || linked.Active {
		t.Fatalf("fixture must end up Web-disabled (Active=false), got %#v", linked)
	}

	dir := newFakeEmbyDirectory()
	dir.seed("emby-web-disabled", true, false)
	app.cfg().EmbyToken = "emby-token"
	emby := httptest.NewServer(dir.handler(t))
	defer emby.Close()
	app.cfg().EmbyURL = emby.URL

	headers := map[string]string{"X-Twilight-Client": "webui"}
	resp := doJSONWithHeaders(app, http.MethodPost, "/api/v1/admin/emby/users/emby-web-disabled/enable", "", adminCookies, headers)
	if resp.Code != http.StatusConflict {
		t.Fatalf("web-disabled linked account must be 409, got %d body=%s", resp.Code, resp.Body.String())
	}
	if strings.Contains(resp.Body.String(), `"emby_enabled":true`) {
		t.Fatalf("web-disabled account must not be reported as enabled: %s", resp.Body.String())
	}
	// 409 必须来自 Web 状态闸门（ErrConflict），而不是别的分支：handler 里唯一的
	// 409 出口就是 embyToggleDecision。
	if !strings.Contains(resp.Body.String(), `"error_code":"CONFLICT"`) {
		t.Fatalf("409 must come from the web-state guard (CONFLICT), body=%s", resp.Body.String())
	}
	if dir.isDisabled("emby-web-disabled") != true || dir.writes("emby-web-disabled") != 0 {
		t.Fatal("web-disabled account must keep its remote disabled state and receive no policy write")
	}
}

// TestAdminEmbyUserToggleByIdLinkedExpiredCannotEnable 覆盖同一闸门的另一条分支：
// Web 仍在启用状态但有效期已过（check_expired 的 Active=false 之外，管理员只改了
// 到期时间的场景）同样不得被 Emby 启用绕过。
func TestAdminEmbyUserToggleByIdLinkedExpiredCannotEnable(t *testing.T) {
	app := newTestApp(t)
	adminCookies := registerAndLogin(t, app, "admin", "Admin123456")
	past := time.Now().Add(-24 * time.Hour).Unix()
	created, err := app.store().CreateUser(store.User{Username: "expired-emby", Role: store.RoleNormal, EmbyID: "emby-expired", ExpiredAt: past})
	if err != nil {
		t.Fatal(err)
	}
	if linked, _ := app.store().User(created.UID); !linked.Active || !embyAccessExpired(linked) {
		t.Fatalf("fixture must be active-but-expired, got %#v", linked)
	}

	dir := newFakeEmbyDirectory()
	dir.seed("emby-expired", true, false)
	app.cfg().EmbyToken = "emby-token"
	emby := httptest.NewServer(dir.handler(t))
	defer emby.Close()
	app.cfg().EmbyURL = emby.URL

	headers := map[string]string{"X-Twilight-Client": "webui"}
	resp := doJSONWithHeaders(app, http.MethodPost, "/api/v1/admin/emby/users/emby-expired/enable", "", adminCookies, headers)
	if resp.Code != http.StatusConflict {
		t.Fatalf("expired linked account must be 409, got %d body=%s", resp.Code, resp.Body.String())
	}
	if dir.writes("emby-expired") != 0 {
		t.Fatal("expired linked account must not receive a policy write")
	}
}

// TestAdminEmbyUserToggleByIdDetectsRemoteMismatch 验证写入后的回读校验：远端
// 接受 2xx 但实际没改状态时必须返回 502，而不是告诉管理员"已启用"。
func TestAdminEmbyUserToggleByIdDetectsRemoteMismatch(t *testing.T) {
	app := newTestApp(t)
	adminCookies := registerAndLogin(t, app, "admin", "Admin123456")

	dir := newFakeEmbyDirectory()
	dir.seed("emby-stuck", true, false)
	dir.ignorePolicyWrites = true
	app.cfg().EmbyToken = "emby-token"
	emby := httptest.NewServer(dir.handler(t))
	defer emby.Close()
	app.cfg().EmbyURL = emby.URL

	headers := map[string]string{"X-Twilight-Client": "webui"}
	resp := doJSONWithHeaders(app, http.MethodPost, "/api/v1/admin/emby/users/emby-stuck/enable", "", adminCookies, headers)
	if resp.Code != http.StatusBadGateway {
		t.Fatalf("remote mismatch must be 502, got %d body=%s", resp.Code, resp.Body.String())
	}
	if dir.isDisabled("emby-stuck") != true {
		t.Fatal("fake remote must stay disabled for this scenario")
	}
	if strings.Contains(resp.Body.String(), "emby-token") {
		t.Fatalf("error response leaked the Emby token: %s", resp.Body.String())
	}
}

// TestEmbyToggleDecisionGuards 是问题 4 的 DB-free 安全边界测试。
//
// 被测对象 embyToggleDecision 只读配置与用户快照（不触 Store / Emby），因此在本机
// 无 PostgreSQL 时也会真实执行——DB-backed 的端到端用例在那种环境下会被 SKIP，
// 这条测试保证"unlinked 可启用""受保护账号仍被拒""Web 禁用/过期不得绕过"三条
// 规则始终被执行。
func TestEmbyToggleDecisionGuards(t *testing.T) {
	newApp := func() *App {
		app := &App{}
		app.runtime.Store(&runtimeState{cfg: config.Config{}})
		return app
	}
	past := time.Now().Add(-24 * time.Hour).Unix()
	future := time.Now().Add(24 * time.Hour).Unix()

	cases := []struct {
		name     string
		linked   store.User
		isLinked bool
		enable   bool
		want     bool // Allowed
		wantCode ErrCode
	}{
		{
			name:     "unlinked_account_can_be_enabled",
			isLinked: false,
			enable:   true,
			want:     true,
		},
		{
			name:     "unlinked_account_can_be_disabled",
			isLinked: false,
			enable:   false,
			want:     true,
		},
		{
			name:     "linked_admin_is_protected",
			linked:   store.User{Role: store.RoleAdmin, Active: true, EmbyID: "emby-guard"},
			isLinked: true,
			enable:   false,
			want:     false,
			wantCode: ErrUserProtected,
		},
		{
			name:     "linked_whitelist_is_protected",
			linked:   store.User{Role: store.RoleWhitelist, Active: true, EmbyID: "emby-guard"},
			isLinked: true,
			enable:   true,
			want:     false,
			wantCode: ErrUserProtected,
		},
		{
			name:     "linked_web_disabled_cannot_enable_emby",
			linked:   store.User{Role: store.RoleNormal, Active: false, EmbyID: "emby-guard"},
			isLinked: true,
			enable:   true,
			want:     false,
			wantCode: ErrConflict,
		},
		{
			name:     "linked_web_disabled_can_still_disable_emby",
			linked:   store.User{Role: store.RoleNormal, Active: false, EmbyID: "emby-guard"},
			isLinked: true,
			enable:   false,
			want:     true,
		},
		{
			name:     "linked_expired_cannot_enable_emby",
			linked:   store.User{Role: store.RoleNormal, Active: true, EmbyID: "emby-guard", ExpiredAt: past},
			isLinked: true,
			enable:   true,
			want:     false,
			wantCode: ErrConflict,
		},
		{
			name:     "linked_rebinding_cannot_enable_emby",
			linked:   store.User{Role: store.RoleNormal, Active: true, EmbyID: "emby-guard", RebindingInProgress: true},
			isLinked: true,
			enable:   true,
			want:     false,
			wantCode: ErrConflict,
		},
		{
			name:     "linked_active_user_can_toggle_both_ways",
			linked:   store.User{Role: store.RoleNormal, Active: true, EmbyID: "emby-guard", ExpiredAt: future},
			isLinked: true,
			enable:   true,
			want:     true,
		},
		// t28 回归矩阵：Web 禁用（Active=false）是权威信号，与 EmbyDisabled 镜像无关。
		{
			name:     "linked_web_disabled_mirror_false_still_rejected",
			linked:   store.User{Role: store.RoleNormal, Active: false, EmbyID: "emby-guard", EmbyDisabled: false},
			isLinked: true,
			enable:   true,
			want:     false,
			wantCode: ErrConflict,
		},
		// 与 store.SetUserActiveAtomic 落库后的真实形态一致（CreateUser 默认
		// ExpiredAt=-1，管理员禁用只翻 Active）：判定必须仍然拒绝。
		{
			name:     "linked_web_disabled_permanent_expiry_shape_still_rejected",
			linked:   store.User{Role: store.RoleNormal, Active: false, EmbyID: "emby-guard", ExpiredAt: -1},
			isLinked: true,
			enable:   true,
			want:     false,
			wantCode: ErrConflict,
		},
		{
			name:     "linked_web_disabled_mirror_true_still_rejected",
			linked:   store.User{Role: store.RoleNormal, Active: false, EmbyID: "emby-guard", EmbyDisabled: true},
			isLinked: true,
			enable:   true,
			want:     false,
			wantCode: ErrConflict,
		},
		// 反向：Active=true 且只有 EmbyDisabled 镜像为真（管理员单独封禁过 Emby）
		// 必须仍可启用，否则“解禁”没有入口——镜像不得被当成 Web 禁用依据。
		{
			name:     "linked_admin_emby_ban_can_be_re_enabled",
			linked:   store.User{Role: store.RoleNormal, Active: true, EmbyID: "emby-guard", EmbyDisabled: true, EmbyAutoDisabled: false, ExpiredAt: future},
			isLinked: true,
			enable:   true,
			want:     true,
		},
		// t28 假阴性复现：store.CreateUser 会把 Active 规范化为 true（store.go:1850），
		// 旧 fixture 实际得到的就是这个 shape（Active=true、ExpiredAt=-1），判定按
		// 产品语义放行——所以真库拿到 200。该 shape 本来就应该允许启用；
		// 修复点是 fixture（改用 SetUserActiveAtomic 造出真正的禁用账号），
		// 不是收紧判定。这条 case 把"为什么会 200"固定在测试里。
		{
			name:     "active_permanent_expiry_shape_is_allowed_and_explains_t28",
			linked:   store.User{Role: store.RoleNormal, Active: true, EmbyID: "emby-guard", ExpiredAt: -1},
			isLinked: true,
			enable:   true,
			want:     true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			decision := newApp().embyToggleDecision(tc.linked, tc.isLinked, tc.enable)
			if decision.Allowed != tc.want {
				t.Fatalf("Allowed=%t, want %t (decision=%+v)", decision.Allowed, tc.want, decision)
			}
			if !tc.want && decision.Code != tc.wantCode {
				t.Fatalf("Code=%q, want %q", decision.Code, tc.wantCode)
			}
		})
	}
}

// TestEmbyWebStateAllowsEnableAuthority 直接锁定“Web 禁用”的权威字段是 User.Active。
//
// 这条测试是 t28 的防复发点：只要有人把判定改成依赖 EmbyDisabled 镜像、或删掉
// Active 检查，它就会立刻失败。覆盖：
//   - Active=false（无论 EmbyDisabled 镜像真假）⇒ 不允许；
//   - Active=true + EmbyDisabled=true（管理员单独封禁过 Emby）⇒ 允许，否则无法解禁；
//   - Active=true + 已过期 / 换绑中 ⇒ 不允许；
//   - Active=true + 未过期 + 无换绑 ⇒ 允许。
func TestEmbyWebStateAllowsEnableAuthority(t *testing.T) {
	past := time.Now().Add(-24 * time.Hour).Unix()
	future := time.Now().Add(24 * time.Hour).Unix()
	cases := []struct {
		name string
		user store.User
		want bool
	}{
		{name: "web_disabled_mirror_false", user: store.User{Role: store.RoleNormal, Active: false, EmbyID: "emby-a", ExpiredAt: future}, want: false},
		{name: "web_disabled_mirror_true", user: store.User{Role: store.RoleNormal, Active: false, EmbyID: "emby-a", EmbyDisabled: true, ExpiredAt: future}, want: false},
		{name: "emby_only_ban_is_re_enableable", user: store.User{Role: store.RoleNormal, Active: true, EmbyID: "emby-a", EmbyDisabled: true, EmbyAutoDisabled: false, ExpiredAt: future}, want: true},
		{name: "expired_cannot_enable", user: store.User{Role: store.RoleNormal, Active: true, EmbyID: "emby-a", ExpiredAt: past}, want: false},
		{name: "rebinding_cannot_enable", user: store.User{Role: store.RoleNormal, Active: true, EmbyID: "emby-a", RebindingInProgress: true, ExpiredAt: future}, want: false},
		{name: "active_not_expired_can_enable", user: store.User{Role: store.RoleNormal, Active: true, EmbyID: "emby-a", ExpiredAt: future}, want: true},
		{name: "admin_role_ignores_expiry", user: store.User{Role: store.RoleAdmin, Active: true, EmbyID: "emby-a", ExpiredAt: past}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := embyWebStateAllowsEnable(tc.user); got != tc.want {
				t.Fatalf("embyWebStateAllowsEnable(%+v) = %t, want %t", tc.user, got, tc.want)
			}
			// embyShouldEnableUser 必须与权威判定保持一致（所有启用路径共用）。
			app := &App{}
			app.runtime.Store(&runtimeState{cfg: config.Config{}})
			if got := app.embyShouldEnableUser(tc.user); got != tc.want {
				t.Fatalf("embyShouldEnableUser(%+v) = %t, want %t", tc.user, got, tc.want)
			}
		})
	}
}
