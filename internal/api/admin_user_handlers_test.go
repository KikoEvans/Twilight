package api

import (
	"errors"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/prejudice-studio/twilight/internal/store"
)

// TestAddDaysToUserExpirySemantics 覆盖"添加天数"的纯计算语义（不依赖数据库）：
// base = max(now, ExpiredAt)，已过期从 now 起算，永久账号显式拒绝，天数边界 1-36500。
func TestAddDaysToUserExpirySemantics(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)

	t.Run("future expiry stacks on existing expiry", func(t *testing.T) {
		future := now.AddDate(0, 0, 5).Unix()
		got, err := addDaysToUserExpiry(store.User{ExpiredAt: future}, 10, now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := time.Unix(future, 0).AddDate(0, 0, 10).Unix()
		if got != want {
			t.Fatalf("future base: got %d want %d", got, want)
		}
	})

	t.Run("expired base starts from now", func(t *testing.T) {
		past := now.AddDate(0, 0, -30).Unix()
		got, err := addDaysToUserExpiry(store.User{ExpiredAt: past}, 7, now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		want := now.AddDate(0, 0, 7).Unix()
		if got != want {
			t.Fatalf("expired base: got %d want %d", got, want)
		}
	})

	t.Run("unset expiry (0) is treated as now", func(t *testing.T) {
		got, err := addDaysToUserExpiry(store.User{ExpiredAt: 0}, 3, now)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if want := now.AddDate(0, 0, 3).Unix(); got != want {
			t.Fatalf("unset base: got %d want %d", got, want)
		}
	})

	t.Run("permanent sentinels are rejected", func(t *testing.T) {
		for _, expiredAt := range []int64{-1, permanentExpiryUnix} {
			if _, err := addDaysToUserExpiry(store.User{ExpiredAt: expiredAt}, 10, now); !errors.Is(err, errUserExpiryPermanent) {
				t.Fatalf("expired_at=%d: expected errUserExpiryPermanent, got %v", expiredAt, err)
			}
		}
	})

	t.Run("days bounds", func(t *testing.T) {
		for _, days := range []int{-1, 0, maxAddDaysDays + 1} {
			if _, err := addDaysToUserExpiry(store.User{ExpiredAt: now.Unix() + 100}, days, now); !errors.Is(err, errAddDaysInvalid) {
				t.Fatalf("days=%d: expected errAddDaysInvalid, got %v", days, err)
			}
		}
	})
}

// TestRenewalEmbyBindingGuard 验证管理员续期/添加天数共用的 Emby 绑定口径（DB-free）。
func TestRenewalEmbyBindingGuard(t *testing.T) {
	if err := validateSelfServiceRenewalTarget(store.User{EmbyID: ""}); !errors.Is(err, store.ErrEmbyRequired) {
		t.Fatalf("unbound user must be rejected, got %v", err)
	}
	if err := validateSelfServiceRenewalTarget(store.User{EmbyID: "emby-1", PendingEmby: true}); !errors.Is(err, store.ErrEmbyRequired) {
		t.Fatalf("pending-only user must be rejected, got %v", err)
	}
	if err := validateSelfServiceRenewalTarget(store.User{EmbyID: "emby-1"}); err != nil {
		t.Fatalf("bound user must pass, got %v", err)
	}
}

// --- DB-backed handler tests（依赖 PostgreSQL；无 TWILIGHT_TEST_DSN 时 skip） ---

func createFiniteUser(t *testing.T, app *App, username, embyID string, expiredAt int64) store.User {
	t.Helper()
	u, err := app.store().CreateUser(store.User{
		Username:  username,
		Role:      store.RoleNormal,
		EmbyID:    embyID,
		ExpiredAt: expiredAt,
	})
	if err != nil {
		t.Fatalf("create user %s: %v", username, err)
	}
	return u
}

func auditActionCountForUID(app *App, action string, targetUID int64) int {
	count := 0
	for _, entry := range app.store().ListAuditLogs() {
		if entry.Action == action && entry.TargetUID == targetUID {
			count++
		}
	}
	return count
}

func TestAdminRenewRejectsUserWithoutEmby(t *testing.T) {
	app := newTestApp(t)
	// newTestApp 用 config.Config 字面量构造 App，AuditLogEnabled 是零值 false，
	// 不显式打开则 writeAuditEntry 直接 return——这里断言"拒绝路径不写成功审计"
	// 必须先真正开启审计，否则 ==0 是空洞断言（永远成立）。
	app.cfg().AuditLogEnabled = true
	admin := registerAdmin(t, app, "renew-admin", "Admin123456")
	before := time.Now().AddDate(0, 0, 10).Unix()
	target := createFiniteUser(t, app, "renew-unbound", "", before)

	rr := doJSON(app, http.MethodPost, "/api/v2/admin/users/"+strconv.FormatInt(target.UID, 10)+"/renew", `{"days":30}`, admin)
	if rr.Code != http.StatusConflict {
		t.Fatalf("unbound renew status = %d body=%s", rr.Code, rr.Body.String())
	}
	if !strings.Contains(rr.Body.String(), string(ErrRenewRequiresEmby)) {
		t.Fatalf("expected %s, body=%s", ErrRenewRequiresEmby, rr.Body.String())
	}
	after, ok := app.store().User(target.UID)
	if !ok {
		t.Fatal("target user disappeared")
	}
	if after.ExpiredAt != before {
		t.Fatalf("rejected renew must not modify expiry: before=%d after=%d", before, after.ExpiredAt)
	}
	if n := auditActionCountForUID(app, "admin_renew_user", target.UID); n != 0 {
		t.Fatalf("rejected renew must not write success audit, got %d entries", n)
	}
}

func TestAdminRenewAllowsBoundUser(t *testing.T) {
	app := newTestApp(t)
	// 审计断言（==1）依赖真实写入：newTestApp 的 config 字面量未开启
	// AuditLogEnabled，必须在本用例内显式打开，且不要改全局 newTestApp。
	app.cfg().AuditLogEnabled = true
	admin := registerAdmin(t, app, "renew-admin-2", "Admin123456")
	before := time.Now().AddDate(0, 0, 10).Unix()
	target := createFiniteUser(t, app, "renew-bound", "emby-renew-bound", before)

	rr := doJSON(app, http.MethodPost, "/api/v2/admin/users/"+strconv.FormatInt(target.UID, 10)+"/renew", `{"days":30}`, admin)
	if rr.Code != http.StatusOK {
		t.Fatalf("bound renew status = %d body=%s", rr.Code, rr.Body.String())
	}
	after, _ := app.store().User(target.UID)
	if after.ExpiredAt <= before {
		t.Fatalf("bound renew must extend expiry: before=%d after=%d", before, after.ExpiredAt)
	}
	if n := auditActionCountForUID(app, "admin_renew_user", target.UID); n != 1 {
		t.Fatalf("expected one admin_renew_user audit, got %d", n)
	}
}

func TestAdminAddDaysStackingBoundsAndPermanent(t *testing.T) {
	app := newTestApp(t)
	// 同 TestAdminRenewAllowsBoundUser：审计断言需要 AuditLogEnabled=true。
	app.cfg().AuditLogEnabled = true
	admin := registerAdmin(t, app, "adddays-admin", "Admin123456")
	future := time.Now().AddDate(0, 0, 10).Unix()
	bound := createFiniteUser(t, app, "adddays-bound", "emby-adddays-bound", future)
	unbound := createFiniteUser(t, app, "adddays-unbound", "", future)
	permanent := createFiniteUser(t, app, "adddays-permanent", "emby-adddays-permanent", -1)

	// 未绑定 Emby：409 RENEW_REQUIRES_EMBY，数据不变。
	rr := doJSON(app, http.MethodPost, "/api/v2/admin/users/"+strconv.FormatInt(unbound.UID, 10)+"/add-days", `{"days":10}`, admin)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), string(ErrRenewRequiresEmby)) {
		t.Fatalf("unbound add-days status=%d body=%s", rr.Code, rr.Body.String())
	}
	if after, _ := app.store().User(unbound.UID); after.ExpiredAt != future {
		t.Fatalf("unbound add-days must not modify expiry: %d", after.ExpiredAt)
	}

	// 永久账号：409 USER_EXPIRY_PERMANENT，且仍为永久。
	rr = doJSON(app, http.MethodPost, "/api/v2/admin/users/"+strconv.FormatInt(permanent.UID, 10)+"/add-days", `{"days":10}`, admin)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), string(ErrUserExpiryPermanent)) {
		t.Fatalf("permanent add-days status=%d body=%s", rr.Code, rr.Body.String())
	}
	if after, _ := app.store().User(permanent.UID); !expiryIsPermanent(after.ExpiredAt) {
		t.Fatalf("permanent account must stay permanent, got %d", after.ExpiredAt)
	}

	// 天数边界：0 与 36501 都是 400 ADD_DAYS_INVALID。
	for _, days := range []int{0, maxAddDaysDays + 1} {
		body := `{"days":` + strconv.Itoa(days) + `}`
		rr = doJSON(app, http.MethodPost, "/api/v2/admin/users/"+strconv.FormatInt(bound.UID, 10)+"/add-days", body, admin)
		if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), string(ErrAddDaysInvalid)) {
			t.Fatalf("days=%d status=%d body=%s", days, rr.Code, rr.Body.String())
		}
	}

	// 正常叠加：未来到期时间 +10 天。
	rr = doJSON(app, http.MethodPost, "/api/v2/admin/users/"+strconv.FormatInt(bound.UID, 10)+"/add-days", `{"days":10}`, admin)
	if rr.Code != http.StatusOK {
		t.Fatalf("bound add-days status=%d body=%s", rr.Code, rr.Body.String())
	}
	after, _ := app.store().User(bound.UID)
	want := time.Unix(future, 0).AddDate(0, 0, 10).Unix()
	if after.ExpiredAt != want {
		t.Fatalf("add-days stacking: got %d want %d", after.ExpiredAt, want)
	}
	if n := auditActionCountForUID(app, "admin_add_days", bound.UID); n != 1 {
		t.Fatalf("expected one admin_add_days audit, got %d", n)
	}
}
