package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

type batchOpResponse struct {
	Data struct {
		Success []int64 `json:"success"`
		Failed  []struct {
			UID     int64  `json:"uid"`
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"failed"`
		SelectedAll bool           `json:"selected_all"`
		Metadata    map[string]any `json:"metadata"`
	} `json:"data"`
}

func decodeBatchOpResponse(t *testing.T, body []byte) batchOpResponse {
	t.Helper()
	var resp batchOpResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode batch response: %v body=%s", err, string(body))
	}
	return resp
}

func batchFailureCode(t *testing.T, resp batchOpResponse, uid int64) string {
	t.Helper()
	for _, item := range resp.Data.Failed {
		if item.UID == uid {
			return item.Code
		}
	}
	t.Fatalf("uid %d missing from failed list: %+v", uid, resp.Data.Failed)
	return ""
}

func containsUID(values []int64, uid int64) bool {
	for _, value := range values {
		if value == uid {
			return true
		}
	}
	return false
}

// TestBatchRenewRejectsUnboundUsersPerItem 验证批量续期对未绑定 Emby 的用户逐条失败，
// 已绑定用户照常续期，且不整批失败（V2 批量资源）。
func TestBatchRenewRejectsUnboundUsersPerItem(t *testing.T) {
	app := newTestApp(t)
	admin := registerAdmin(t, app, "batch-renew-admin", "Admin123456")
	future := time.Now().AddDate(0, 0, 10).Unix()
	bound := createFiniteUser(t, app, "batch-renew-bound", "emby-batch-renew-bound", future)
	unbound := createFiniteUser(t, app, "batch-renew-unbound", "", future)

	body := `{"uids":[` + strconv.FormatInt(bound.UID, 10) + `,` + strconv.FormatInt(unbound.UID, 10) + `],"days":30,"confirm":` + strconv.Quote(confirmBatchRenewUsers) + `}`
	rr := doJSON(app, http.MethodPost, "/api/v2/admin/users/batch/renew", body, admin)
	if rr.Code != http.StatusOK {
		t.Fatalf("batch renew status=%d body=%s", rr.Code, rr.Body.String())
	}
	resp := decodeBatchOpResponse(t, rr.Body.Bytes())
	if !containsUID(resp.Data.Success, bound.UID) {
		t.Fatalf("bound user should succeed: %+v", resp.Data)
	}
	if code := batchFailureCode(t, resp, unbound.UID); code != string(ErrRenewRequiresEmby) {
		t.Fatalf("unbound user failure code = %q want %q", code, ErrRenewRequiresEmby)
	}
	if after, _ := app.store().User(unbound.UID); after.ExpiredAt != future {
		t.Fatalf("unbound user must not be renewed: %d", after.ExpiredAt)
	}
	if after, _ := app.store().User(bound.UID); after.ExpiredAt <= future {
		t.Fatalf("bound user must be renewed: before=%d after=%d", future, after.ExpiredAt)
	}
}

// TestBatchAddDaysMixedOutcomesAndRouteSpecificity 验证批量"添加天数"的逐条结果，
// 同时证明 /batch/add-days 没有被 /:uid/add-days 的特异性匹配吞掉（否则会 404）。
func TestBatchAddDaysMixedOutcomesAndRouteSpecificity(t *testing.T) {
	app := newTestApp(t)
	admin := registerAdmin(t, app, "batch-adddays-admin", "Admin123456")
	future := time.Now().AddDate(0, 0, 10).Unix()
	bound := createFiniteUser(t, app, "batch-adddays-bound", "emby-batch-adddays-bound", future)
	unbound := createFiniteUser(t, app, "batch-adddays-unbound", "", future)
	permanent := createFiniteUser(t, app, "batch-adddays-permanent", "emby-batch-adddays-permanent", -1)

	body := `{"uids":[` + strconv.FormatInt(bound.UID, 10) + `,` + strconv.FormatInt(unbound.UID, 10) + `,` + strconv.FormatInt(permanent.UID, 10) + `],"days":10,"confirm":` + strconv.Quote(confirmBatchAddDays) + `}`
	rr := doJSON(app, http.MethodPost, "/api/v2/admin/users/batch/add-days", body, admin)
	if rr.Code != http.StatusOK {
		t.Fatalf("batch add-days status=%d body=%s", rr.Code, rr.Body.String())
	}
	resp := decodeBatchOpResponse(t, rr.Body.Bytes())
	if !containsUID(resp.Data.Success, bound.UID) {
		t.Fatalf("bound user should succeed: %+v", resp.Data)
	}
	if code := batchFailureCode(t, resp, unbound.UID); code != string(ErrRenewRequiresEmby) {
		t.Fatalf("unbound failure code=%q want %q", code, ErrRenewRequiresEmby)
	}
	if code := batchFailureCode(t, resp, permanent.UID); code != string(ErrUserExpiryPermanent) {
		t.Fatalf("permanent failure code=%q want %q", code, ErrUserExpiryPermanent)
	}
	after, _ := app.store().User(bound.UID)
	want := time.Unix(future, 0).AddDate(0, 0, 10).Unix()
	if after.ExpiredAt != want {
		t.Fatalf("batch add-days stacking: got %d want %d", after.ExpiredAt, want)
	}
}

// TestBatchAddDaysRejectsInvalidDays 验证批量入口的天数边界先于任何写入被拒绝。
func TestBatchAddDaysRejectsInvalidDays(t *testing.T) {
	app := newTestApp(t)
	admin := registerAdmin(t, app, "batch-adddays-admin-2", "Admin123456")
	target := createFiniteUser(t, app, "batch-adddays-target", "emby-batch-adddays-target", time.Now().AddDate(0, 0, 10).Unix())

	for _, days := range []int{0, maxAddDaysDays + 1} {
		body := `{"uids":[` + strconv.FormatInt(target.UID, 10) + `],"days":` + strconv.Itoa(days) + `,"confirm":` + strconv.Quote(confirmBatchAddDays) + `}`
		rr := doJSON(app, http.MethodPost, "/api/v2/admin/users/batch/add-days", body, admin)
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("days=%d status=%d body=%s", days, rr.Code, rr.Body.String())
		}
		if !strings.Contains(rr.Body.String(), string(ErrAddDaysInvalid)) {
			t.Fatalf("days=%d expected %s, body=%s", days, ErrAddDaysInvalid, rr.Body.String())
		}
	}
}

// TestBatchRenewPreservesPermanentBoundUser 回归：批量续期对永久账号必须保持永久。
// 旧实现直接 addDaysToExpiry(permanent, days) 会把 base 退化成 now，把永久静默改成
// 有限期；修复后与单用户语义一致（永久 + N 天仍是永久，并复位启用状态）。
func TestBatchRenewPreservesPermanentBoundUser(t *testing.T) {
	app := newTestApp(t)
	admin := registerAdmin(t, app, "batch-renew-perm-admin", "Admin123456")
	permanent := createFiniteUser(t, app, "batch-renew-permanent", "emby-batch-renew-permanent", -1)
	if _, err := app.store().SetUserActiveAtomic(permanent.UID, false); err != nil {
		t.Fatalf("disable permanent user: %v", err)
	}

	body := `{"uids":[` + strconv.FormatInt(permanent.UID, 10) + `],"days":30,"confirm":` + strconv.Quote(confirmBatchRenewUsers) + `}`
	rr := doJSON(app, http.MethodPost, "/api/v2/admin/users/batch/renew", body, admin)
	if rr.Code != http.StatusOK {
		t.Fatalf("batch renew permanent status=%d body=%s", rr.Code, rr.Body.String())
	}
	resp := decodeBatchOpResponse(t, rr.Body.Bytes())
	if !containsUID(resp.Data.Success, permanent.UID) {
		t.Fatalf("permanent user should succeed: %+v", resp.Data)
	}
	after, _ := app.store().User(permanent.UID)
	if !expiryIsPermanent(after.ExpiredAt) {
		t.Fatalf("batch renew must keep permanent expiry, got %d", after.ExpiredAt)
	}
	if !after.Active {
		t.Fatal("batch renew should reactivate a disabled permanent user (single-user semantics)")
	}
}

// batchV1Response 是 V1 批量接口的响应形状：success/failed 为计数，errors 带 code。
type batchV1Response struct {
	Data struct {
		Total   int `json:"total"`
		Success int `json:"success"`
		Failed  int `json:"failed"`
		Errors  []struct {
			UID   int64  `json:"uid"`
			Code  string `json:"code"`
			Error string `json:"error"`
		} `json:"errors"`
	} `json:"data"`
}

// TestV1BatchRenewMixedBoundAndUnbound 覆盖 V1 `/api/v1/batch/users/renew` 的
// 绑定/未绑定混合结果：已绑定成功、未绑定逐条失败并带结构化错误码，不整批失败。
func TestV1BatchRenewMixedBoundAndUnbound(t *testing.T) {
	app := newTestApp(t)
	admin := registerAdmin(t, app, "v1-batch-renew-admin", "Admin123456")
	future := time.Now().AddDate(0, 0, 10).Unix()
	bound := createFiniteUser(t, app, "v1-batch-renew-bound", "emby-v1-batch-renew-bound", future)
	unbound := createFiniteUser(t, app, "v1-batch-renew-unbound", "", future)

	body := `{"uids":[` + strconv.FormatInt(bound.UID, 10) + `,` + strconv.FormatInt(unbound.UID, 10) + `],"days":30,"confirm":` + strconv.Quote(confirmBatchRenewUsers) + `}`
	rr := doJSON(app, http.MethodPost, "/api/v1/batch/users/renew", body, admin)
	if rr.Code != http.StatusOK {
		t.Fatalf("v1 batch renew status=%d body=%s", rr.Code, rr.Body.String())
	}
	var resp batchV1Response
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode v1 batch response: %v body=%s", err, rr.Body.String())
	}
	if resp.Data.Total != 2 || resp.Data.Success != 1 || resp.Data.Failed != 1 {
		t.Fatalf("unexpected v1 batch counters: %+v", resp.Data)
	}
	foundUnbound := false
	for _, item := range resp.Data.Errors {
		if item.UID == unbound.UID {
			foundUnbound = true
			if item.Code != string(ErrRenewRequiresEmby) {
				t.Fatalf("unbound v1 failure code=%q want %q", item.Code, ErrRenewRequiresEmby)
			}
		}
	}
	if !foundUnbound {
		t.Fatalf("unbound user missing from v1 errors: %+v", resp.Data.Errors)
	}
	if after, _ := app.store().User(unbound.UID); after.ExpiredAt != future {
		t.Fatalf("unbound user must not be renewed: %d", after.ExpiredAt)
	}
	if after, _ := app.store().User(bound.UID); after.ExpiredAt <= future {
		t.Fatalf("bound user must be renewed: before=%d after=%d", future, after.ExpiredAt)
	}
}

// TestAdminPermanentRenewRejectsUnboundUser 回归：单用户永久续期（days:-1）同样受
// Emby 绑定约束——未绑定 409、ExpiredAt 不变、且不得写成功审计。
func TestAdminPermanentRenewRejectsUnboundUser(t *testing.T) {
	app := newTestApp(t)
	// 显式开启审计，否则"无成功审计"的断言是空洞成立。
	app.cfg().AuditLogEnabled = true
	admin := registerAdmin(t, app, "perm-renew-admin", "Admin123456")
	target := createFiniteUser(t, app, "perm-renew-unbound", "", -1)

	rr := doJSON(app, http.MethodPost, "/api/v2/admin/users/"+strconv.FormatInt(target.UID, 10)+"/renew", `{"days":-1}`, admin)
	if rr.Code != http.StatusConflict || !strings.Contains(rr.Body.String(), string(ErrRenewRequiresEmby)) {
		t.Fatalf("permanent unbound renew status=%d body=%s", rr.Code, rr.Body.String())
	}
	after, _ := app.store().User(target.UID)
	if after.ExpiredAt != -1 {
		t.Fatalf("rejected permanent renew must not modify expiry, got %d", after.ExpiredAt)
	}
	if n := auditActionCountForUID(app, "admin_renew_user", target.UID); n != 0 {
		t.Fatalf("rejected permanent renew must not write success audit, got %d", n)
	}
}

// TestAddDaysRejectsFractionalDays 锁定 add-days 的严格整数口径：1.5 不被截断为 1，
// 单用户与批量入口都返回 400 ADD_DAYS_INVALID 且不修改到期时间。
func TestAddDaysRejectsFractionalDays(t *testing.T) {
	app := newTestApp(t)
	admin := registerAdmin(t, app, "fractional-adddays-admin", "Admin123456")
	future := time.Now().AddDate(0, 0, 10).Unix()
	target := createFiniteUser(t, app, "fractional-adddays-user", "emby-fractional-adddays", future)

	single := doJSON(app, http.MethodPost, "/api/v2/admin/users/"+strconv.FormatInt(target.UID, 10)+"/add-days", `{"days":1.5}`, admin)
	if single.Code != http.StatusBadRequest || !strings.Contains(single.Body.String(), string(ErrAddDaysInvalid)) {
		t.Fatalf("single fractional days status=%d body=%s", single.Code, single.Body.String())
	}

	batch := `{"uids":[` + strconv.FormatInt(target.UID, 10) + `],"days":1.5,"confirm":` + strconv.Quote(confirmBatchAddDays) + `}`
	rr := doJSON(app, http.MethodPost, "/api/v2/admin/users/batch/add-days", batch, admin)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), string(ErrAddDaysInvalid)) {
		t.Fatalf("batch fractional days status=%d body=%s", rr.Code, rr.Body.String())
	}
	if after, _ := app.store().User(target.UID); after.ExpiredAt != future {
		t.Fatalf("fractional days must not modify expiry: %d", after.ExpiredAt)
	}
}
