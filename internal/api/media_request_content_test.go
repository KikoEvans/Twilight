package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/prejudice-studio/twilight/internal/config"
	"github.com/prejudice-studio/twilight/internal/store"
)

func mediaRequesterForTest(t *testing.T, app *App, username string, telegramID int64) []*http.Cookie {
	t.Helper()
	cookies := registerAndLogin(t, app, username, "User123456")
	user, ok := app.store().FindUserByUsername(username)
	if !ok {
		t.Fatalf("%s not found", username)
	}
	if _, err := app.store().UpdateUser(user.UID, func(u *store.User) error { u.TelegramID = telegramID; return nil }); err != nil {
		t.Fatal(err)
	}
	return cookies
}

// 客户端伪造的 inventory_issue / 任意键 / 外站 poster 不能进入 media_info，也不能跳过去重。
func TestMediaRequestMediaInfoIsWhitelisted(t *testing.T) {
	app := newTestApp(t)
	_ = registerAndLogin(t, app, "admin", "Admin123456")
	first := mediaRequesterForTest(t, app, "requester-a", 1001)
	second := mediaRequesterForTest(t, app, "requester-b", 1002)

	body := `{"source":"tmdb","media_id":"123","media_type":"movie","title":"` + strings.Repeat("T", 400) + `","inventory_issue":true,"inventory_exists":true,"poster":"https://attacker.example/p.png","evil":"x","overview":"ok","vote_average":7.25}`
	rr := doJSON(app, http.MethodPost, "/api/v2/media/requests", body, first)
	if rr.Code != http.StatusCreated && rr.Code != http.StatusOK {
		t.Fatalf("create status=%d body=%s", rr.Code, rr.Body.String())
	}
	user, _ := app.store().FindUserByUsername("requester-a")
	requests := app.store().ListMediaRequests(user.UID, false)
	if len(requests) != 1 {
		t.Fatalf("expected one request, got %#v", requests)
	}
	info := requests[0].MediaInfo
	for _, key := range []string{"inventory_issue", "inventory_exists", "poster", "poster_url", "evil"} {
		if _, exists := info[key]; exists {
			t.Fatalf("media_info should not keep client key %q: %#v", key, info)
		}
	}
	if len([]rune(requests[0].Title)) > mediaRequestTitleMaxRunes || info["vote_average"] != 7.3 || info["overview"] != "ok" {
		t.Fatalf("unexpected sanitized request: title=%d info=%#v", len([]rune(requests[0].Title)), info)
	}

	dup := doJSON(app, http.MethodPost, "/api/v2/media/requests", `{"source":"tmdb","media_id":"123","media_type":"movie","title":"x","inventory_issue":true}`, second)
	if dup.Code != http.StatusBadRequest || !strings.Contains(dup.Body.String(), "MEDIA_REQUEST_ALREADY_EXISTS") {
		t.Fatalf("forged inventory_issue must not bypass dedupe, status=%d body=%s", dup.Code, dup.Body.String())
	}
}

func TestTrustedMediaPosterURL(t *testing.T) {
	app := newTestApp(t)
	app.cfg().TMDBImageURL = "https://tmdb-proxy.example.org/t/p"
	cases := map[string]string{
		"https://image.tmdb.org/t/p/w500/a.jpg":         "https://image.tmdb.org/t/p/w500/a.jpg",
		"https://lain.bgm.tv/pic/cover/l/1.jpg":         "https://lain.bgm.tv/pic/cover/l/1.jpg",
		"https://tmdb-proxy.example.org/t/p/w500/b.jpg": "https://tmdb-proxy.example.org/t/p/w500/b.jpg",
		"http://image.tmdb.org/t/p/w500/a.jpg":          "",
		"https://attacker.example/p.png":                "",
		"https://image.tmdb.org.attacker.example/x.jpg": "",
		"https://user@image.tmdb.org/x.jpg":             "",
		"https://image.tmdb.org:8443/x.jpg":             "",
		"javascript:alert(1)":                           "",
	}
	for input, want := range cases {
		if got := app.trustedMediaPosterURL(input); got != want {
			t.Errorf("trustedMediaPosterURL(%q)=%q, want %q", input, got, want)
		}
	}
}

// 库存搜索只允许 Movie / Series，受求片开关与每用户限流约束。
func TestInventorySearchRestrictsTypesAndHonorsGuards(t *testing.T) {
	app := newTestApp(t)
	var seenTypes []string
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenTypes = append(seenTypes, r.URL.Query().Get("IncludeItemTypes"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Items":[],"TotalRecordCount":0}`))
	}))
	defer emby.Close()
	app.cfg().EmbyURL = emby.URL
	app.cfg().EmbyToken = "test-token"
	_ = registerAndLogin(t, app, "admin", "Admin123456")
	user := registerAndLogin(t, app, "inventory-user", "User123456")

	if rr := doJSON(app, http.MethodGet, "/api/v2/media/inventory/search?q=a&type=Photo,Video,Folder", ``, user); rr.Code != http.StatusBadRequest {
		t.Fatalf("arbitrary type status=%d body=%s", rr.Code, rr.Body.String())
	}
	if len(seenTypes) != 0 {
		t.Fatalf("rejected type must not reach Emby, saw %v", seenTypes)
	}
	if rr := doJSON(app, http.MethodGet, "/api/v2/media/inventory/search?q=a", ``, user); rr.Code != http.StatusOK {
		t.Fatalf("default search status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(app, http.MethodGet, "/api/v1/media/inventory/search?q=a&type=series", ``, user); rr.Code != http.StatusOK {
		t.Fatalf("series search status=%d body=%s", rr.Code, rr.Body.String())
	}
	if len(seenTypes) != 2 || seenTypes[0] != "Movie,Series" || seenTypes[1] != "Series" {
		t.Fatalf("unexpected IncludeItemTypes: %v", seenTypes)
	}

	app.cfg().MediaRequestEnabled = false
	if rr := doJSON(app, http.MethodGet, "/api/v2/media/inventory/search?q=a", ``, user); rr.Code != http.StatusForbidden {
		t.Fatalf("disabled media requests status=%d body=%s", rr.Code, rr.Body.String())
	}
	if rr := doJSON(app, http.MethodPost, "/api/v2/media/inventory/check", `{"title":"x"}`, user); rr.Code != http.StatusForbidden {
		t.Fatalf("disabled inventory check status=%d body=%s", rr.Code, rr.Body.String())
	}

	app.cfg().MediaRequestEnabled = true
	app.cfg().RateLimitEnabled = true
	limited := false
	for i := 0; i < mediaInventoryRateLimitPerMinute+2; i++ {
		if rr := doJSON(app, http.MethodGet, "/api/v2/media/inventory/search?q=a", ``, user); rr.Code == http.StatusTooManyRequests {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("inventory search should be rate limited per user")
	}
}

// 库存检查失败不能把内部 Emby 地址回给用户。
func TestInventoryCheckFailureHidesInternalEmbyURL(t *testing.T) {
	app := newTestApp(t)
	emby := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	internalURL := emby.URL
	emby.Close() // 连接被拒，错误里会带上内部地址
	app.cfg().EmbyURL = internalURL
	app.cfg().EmbyToken = "test-token"
	_ = registerAndLogin(t, app, "admin", "Admin123456")
	user := registerAndLogin(t, app, "inventory-user", "User123456")

	rr := doJSON(app, http.MethodPost, "/api/v2/media/inventory/check", `{"source":"tmdb","media_id":"550","title":"x","media_type":"movie"}`, user)
	host := strings.TrimPrefix(internalURL, "http://")
	if strings.Contains(rr.Body.String(), host) || !strings.Contains(rr.Body.String(), inventoryCheckFailedMessage) {
		t.Fatalf("inventory failure leaked internal address or missing fixed message: %s", rr.Body.String())
	}
}

// ---- 问题 5：求片不再要求绑定 Telegram（DB-free + DB 两层守护）----

// TestMediaRequestNotificationTargetSkipsUnbound 是问题 5 的 DB-free 单元测试。
//
// 被测对象只读配置快照，因此不需要 Store / PostgreSQL：在本地无 DSN、DB-backed
// 用例全部 SKIP 的环境里也会真实执行。覆盖四种组合：未绑定、Bot 不可用、
// 全局通知关闭、以及可发送（chatID 必须等于绑定值）。
func TestMediaRequestNotificationTargetSkipsUnbound(t *testing.T) {
	newApp := func(enabled bool, token string, notifications bool) *App {
		app := &App{}
		app.runtime.Store(&runtimeState{cfg: config.Config{
			TelegramMode:        enabled,
			TelegramBotToken:    token,
			NotificationEnabled: notifications,
		}})
		return app
	}
	botReady := func(notifications bool) *App {
		app := &App{}
		app.runtime.Store(&runtimeState{cfg: config.Config{
			TelegramMode:        true,
			TelegramBotToken:    "123:ABC",
			NotificationEnabled: notifications,
		}})
		return app
	}

	cases := []struct {
		name       string
		app        *App
		telegramID int64
		wantChatID int64
		wantReason string
	}{
		{
			name:       "unbound_skips_even_when_bot_ready",
			app:        botReady(true),
			telegramID: 0,
			wantChatID: 0,
			wantReason: "telegram_unbound",
		},
		{
			name:       "bound_but_bot_unavailable_skips",
			app:        newApp(false, "", true),
			telegramID: 1001,
			wantChatID: 0,
			wantReason: "telegram_unavailable",
		},
		{
			name:       "bound_but_notifications_disabled_skips",
			app:        botReady(false),
			telegramID: 1001,
			wantChatID: 0,
			wantReason: "notifications_disabled",
		},
		{
			name:       "bound_and_bot_ready_targets_bound_chat",
			app:        botReady(true),
			telegramID: 1001,
			wantChatID: 1001,
			wantReason: "",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			chatID, reason := tc.app.mediaRequestNotificationTarget(store.MediaRequest{UID: 7, TelegramID: tc.telegramID})
			if chatID != tc.wantChatID || reason != tc.wantReason {
				t.Fatalf("target(telegram=%d) = (%d, %q), want (%d, %q)", tc.telegramID, chatID, reason, tc.wantChatID, tc.wantReason)
			}
		})
	}
}

// TestMediaRequestNotificationTextIsBoundedAndInformative 锁定通知正文不依赖
// 任何外部数据，并且带上有界标题：空标题回退占位，超长标题被截断。
func TestMediaRequestNotificationTextIsBoundedAndInformative(t *testing.T) {
	empty := mediaRequestNotificationText(store.MediaRequest{})
	if !strings.Contains(empty, "未命名条目") {
		t.Fatalf("empty title should fall back to placeholder: %q", empty)
	}
	long := mediaRequestNotificationText(store.MediaRequest{Title: strings.Repeat("长", mediaRequestTitleMaxRunes+50), Source: "tmdb", RequireKey: "req_key_1"})
	if strings.Count(long, "长") > mediaRequestTitleMaxRunes {
		t.Fatalf("notification title is not bounded: %d runes", strings.Count(long, "长"))
	}
	if !strings.Contains(long, "req_key_1") || !strings.Contains(long, "TMDB") {
		t.Fatalf("notification should mention request key and source: %q", long)
	}
}

// TestMediaRequestCreatePathHasNoTelegramGate 是源码级回归：创建路径不得再返回
// MEDIA_REQUEST_TG_REQUIRED。该错误码常量保留在 errcode.go 以兼容旧前端映射，
// 但创建 handler 不允许引用它（其它文件可以）。
//
// 用源码断言而不是只靠 DB 用例，是因为本机/CI 无 DSN 时创建路径的 httptest
// 用例会被 SKIP，这类"门槛被悄悄加回来"的回归只有源码检查能稳定拦住。
func TestMediaRequestCreatePathHasNoTelegramGate(t *testing.T) {
	src, err := os.ReadFile("media_request_handlers.go")
	if err != nil {
		t.Fatalf("read media_request_handlers.go: %v", err)
	}
	if strings.Contains(string(src), "ErrMediaRequestTGRequired") {
		t.Fatal("media request creation must not return MEDIA_REQUEST_TG_REQUIRED any more")
	}
}

// TestMediaRequestCreateWithoutTelegramIsAllowed 锁定问题 5 的端到端行为：
// 未绑定 Telegram 的用户可以成功创建求片，且不会触发任何 Telegram 发送
// （不会把 chat_id=0 交给发送函数）。
func TestMediaRequestCreateWithoutTelegramIsAllowed(t *testing.T) {
	app := newTestApp(t)
	_ = registerAndLogin(t, app, "admin", "Admin123456")
	app.cfg().TelegramMode = true
	app.cfg().TelegramBotToken = "123:ABC"
	app.cfg().NotificationEnabled = true

	sent := make(chan int64, 8)
	original := mediaRequestNotifySend
	mediaRequestNotifySend = func(_ *App, _ context.Context, chatID int64, _ string) error {
		sent <- chatID
		return nil
	}
	defer func() { mediaRequestNotifySend = original }()

	// 直接注册（mediaRequesterForTest 会补写 TelegramID，这里要的正是"没有 TG"）。
	cookies := registerAndLogin(t, app, "no-telegram", "User123456")
	user, ok := app.store().FindUserByUsername("no-telegram")
	if !ok || user.TelegramID != 0 {
		t.Fatalf("fixture user must have no telegram binding: %#v", user)
	}

	rr := doJSON(app, http.MethodPost, "/api/v2/media/requests", `{"source":"tmdb","media_id":"4242","media_type":"movie","title":"No Telegram Movie"}`, cookies)
	if rr.Code != http.StatusCreated && rr.Code != http.StatusOK {
		t.Fatalf("create without telegram status=%d body=%s", rr.Code, rr.Body.String())
	}
	if strings.Contains(rr.Body.String(), "MEDIA_REQUEST_TG_REQUIRED") {
		t.Fatalf("creation must not return MEDIA_REQUEST_TG_REQUIRED: %s", rr.Body.String())
	}
	requests := app.store().ListMediaRequests(user.UID, false)
	if len(requests) != 1 || requests[0].TelegramID != 0 {
		t.Fatalf("expected one request with telegram_id=0, got %#v", requests)
	}
	select {
	case chatID := <-sent:
		t.Fatalf("unbound user must not trigger a Telegram send, got chat_id=%d", chatID)
	case <-time.After(200 * time.Millisecond):
	}

	// 反向用例：绑定 Telegram 的用户必须收到通知，且 chat_id 恰好是绑定值。
	boundCookies := mediaRequesterForTest(t, app, "with-telegram", 1001)
	rr = doJSON(app, http.MethodPost, "/api/v2/media/requests", `{"source":"tmdb","media_id":"4243","media_type":"movie","title":"Bound Movie"}`, boundCookies)
	if rr.Code != http.StatusCreated {
		t.Fatalf("create with telegram status=%d body=%s", rr.Code, rr.Body.String())
	}
	select {
	case chatID := <-sent:
		if chatID != 1001 {
			t.Fatalf("notification chat_id=%d, want 1001 (never 0)", chatID)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("bound user should receive a media request notification")
	}
}
