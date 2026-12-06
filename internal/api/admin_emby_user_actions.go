package api

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"go.uber.org/zap"

	"github.com/prejudice-studio/twilight/internal/store"
)

// kickEmbySessions stops active playback and revokes the devices backing the
// user's current Emby sessions. Emby does not expose /Sessions/{id}/Logout;
// device deletion is the administrator API that also clears offline access.
func (a *App) kickEmbySessions(ctx context.Context, embyID string) int {
	if !a.embyConfigured() || strings.TrimSpace(embyID) == "" {
		return 0
	}
	sessions, err := a.embySessionsSnapshot(ctx, true)
	if err != nil {
		return 0
	}
	deviceIDs := map[string]struct{}{}
	for _, session := range sessions {
		if asString(session["UserId"]) != embyID {
			continue
		}
		if sid := asString(session["Id"]); sid != "" {
			if _, playing := embySessionNowPlaying(session); playing {
				var ignored map[string]any
				_ = a.embyPost(ctx, "/Sessions/"+urlPathEscape(sid)+"/Playing/Stop", map[string]any{"Command": "Stop"}, &ignored)
			}
		}
		if deviceID := strings.TrimSpace(asString(session["DeviceId"])); deviceID != "" {
			deviceIDs[deviceID] = struct{}{}
		}
	}
	kicked := 0
	for deviceID := range deviceIDs {
		if err := a.embyDelete(ctx, "/Devices?Id="+url.QueryEscape(deviceID)); err == nil {
			kicked++
		}
	}
	if kicked > 0 {
		a.invalidateEmbySessionsSnapshot()
	}
	return kicked
}

// handleAdminEmbyUserToggle 按 Emby 用户 ID 单独启停 Emby 账号，服务设备/IP 审查页对
// 用户的快速处置（含未关联本地账号的 Emby 账号）。守卫：
//   - Emby 未配置 → 拒绝；远端账号不存在 → 404；
//   - 远端是 Emby 管理员 → 拒绝（避免锁死服务器管理员）；
//   - 若该 Emby 已关联本地用户：受保护账号拒绝、启用方向必须满足 embyShouldEnableUser
//     （不得绕过 Web 禁用/有效期），并同步本地 EmbyDisabled 镜像；
//   - 未关联本地用户（unlinked，典型来源：用户前台自助解绑后遗留的远端禁用账号）：
//     允许管理员显式启用/停用。这类账号没有可被绕过的 Web 状态，因此不套
//     embyShouldEnableUser —— 否则向从前台解绑的账号将永远无法恢复。
//
// 写入成功后必须**回读远端**确认 IsDisabled 真的等于目标状态：Emby 对
// /Users/{id}/Policy 是整份覆盖写，个别版本/插件会忽略部分字段，若只信 2xx
// 就返回成功，前端会表现为"点了启用但状态没变"（问题 4 的第二个成因）。
func (a *App) handleAdminEmbyUserToggle(w http.ResponseWriter, r *http.Request, params Params) {
	enable := strings.HasSuffix(r.URL.Path, "/enable")
	embyID := strings.TrimSpace(params["embyId"])
	if embyID == "" {
		failWithCode(w, http.StatusBadRequest, ErrBadRequest, "缺少 Emby 用户 ID")
		return
	}
	if !a.embyConfigured() {
		failWithCode(w, http.StatusBadGateway, ErrEmbyNotConfigured, "Emby URL 或 API Token 未配置")
		return
	}
	remote, found, err := a.embyUserByID(r.Context(), embyID)
	if err != nil {
		failWithCode(w, http.StatusBadGateway, ErrEmbyUserLookupFailed, "读取 Emby 用户失败")
		return
	}
	if !found {
		failWithCode(w, http.StatusNotFound, ErrEmbyUserNotFound, "Emby 用户不存在")
		return
	}
	if policy, okPolicy := remote["Policy"].(map[string]any); okPolicy && boolish(policy["IsAdministrator"]) {
		failWithCode(w, http.StatusForbidden, ErrEmbyAdminBlocked, "禁止操作 Emby 管理员账号")
		return
	}
	beforeDisabled := boolish(embyPolicy(remote)["IsDisabled"])
	linked, isLinked := a.store().FindUserByEmbyID(embyID)
	if decision := a.embyToggleDecision(linked, isLinked, enable); !decision.Allowed {
		failWithCode(w, decision.Status, decision.Code, decision.Message)
		return
	}
	if isLinked {
		// 已关联本地用户：沿用本地侧的保护与有效期约束，并维护 EmbyDisabled 镜像。
		if err := a.embyApplyEnabledState(r.Context(), linked.UID, embyID, enable); err != nil {
			failWithCode(w, http.StatusBadGateway, ErrEmbyDisableFailed, "Emby 状态更新失败")
			return
		}
	} else if err := a.embySetUserEnabled(r.Context(), embyID, enable); err != nil {
		// 未关联本地用户：没有 Web 状态可绕过，管理员显式启停即最终状态。
		failWithCode(w, http.StatusBadGateway, ErrEmbyDisableFailed, "Emby 状态更新失败")
		return
	}

	// 回读校验：目标状态 = !enable 的 IsDisabled。远端没落地就返回失败，而不是
	// 让管理员对着一个"成功"提示反复点击。
	wantDisabled := !enable
	verified, stillFound, verifyErr := a.embyUserByID(r.Context(), embyID)
	afterDisabled := true
	if stillFound {
		afterDisabled = boolish(embyPolicy(verified)["IsDisabled"])
	}
	if verifyErr != nil || !stillFound || afterDisabled != wantDisabled {
		zap.L().Warn("emby user toggle did not reach the requested state",
			zap.String("emby_user_id", embyID),
			zap.Bool("requested_enabled", enable),
			zap.Bool("before_is_disabled", beforeDisabled),
			zap.Bool("after_is_disabled", afterDisabled),
			zap.Bool("found_after_write", stillFound),
			zap.Bool("linked", isLinked),
			zap.String("verify_error", embyToggleVerifyErrorText(verifyErr)),
		)
		failWithCode(w, http.StatusBadGateway, ErrEmbyDisableFailed, "Emby 未接受本次状态变更，请在 Emby 端确认该账号状态后重试")
		return
	}

	targetUID := int64(0)
	if isLinked {
		targetUID = linked.UID
	}
	syncStatus := "unlinked"
	if isLinked {
		syncStatus = "synced"
	}
	a.audit(r, map[bool]string{true: "emby_user_enable", false: "emby_user_disable"}[enable], "admin", targetUID, map[string]any{
		"emby_user_id":       embyID,
		"linked":             isLinked,
		"sync_status":        syncStatus,
		"before_is_disabled": beforeDisabled,
		"after_is_disabled":  afterDisabled,
	})
	ok(w, "Emby 状态已更新", map[string]any{
		"emby_user_id": embyID,
		"emby_enabled": enable,
		"is_disabled":  afterDisabled,
		"linked":       isLinked,
		"sync_status":  syncStatus,
	})
}

// embyToggleVerifyErrorText 把回读阶段的错误压成有界、脱敏的日志字段。
// Token / 上游地址不得出现在日志里，因此只保留 redactSensitiveText 之后的前 200 字符。
func embyToggleVerifyErrorText(err error) string {
	if err == nil {
		return ""
	}
	return truncateString(redactSensitiveText(err.Error()), 200)
}

// embyToggleDecision 是"按 Emby ID 启停"的本地守卫决策，与远端调用解耦，
// 因此可以在没有 PostgreSQL 的环境里用纯函数单测覆盖安全边界：
//
//   - 未关联本地用户（unlinked，前台解绑后遗留的远端账号）：允许管理员显式启停。
//     这类账号没有可被绕过的 Web 状态，若强行套 embyShouldEnableUser，向从前台
//     解绑的账号将永远无法恢复（问题 4 的根因之一）。
//   - 已关联本地用户：受保护账号（管理员/白名单/配置管理员）拒绝；启用方向必须
//     满足 embyShouldEnableUser（Web 启用、未过期、无进行中的 Telegram 换绑）。
//     禁用方向不受此限制，管理员随时可以单独关停。
type embyToggleDecision struct {
	Allowed bool
	Status  int
	Code    ErrCode
	Message string
}

func (a *App) embyToggleDecision(linked store.User, isLinked, enable bool) embyToggleDecision {
	if !isLinked {
		return embyToggleDecision{Allowed: true}
	}
	if a.userIsProtected(linked) {
		return embyToggleDecision{Status: http.StatusForbidden, Code: ErrUserProtected, Message: "受保护账号禁止单独修改 Emby 状态"}
	}
	if enable && !a.embyShouldEnableUser(linked) {
		return embyToggleDecision{Status: http.StatusConflict, Code: ErrConflict, Message: "Web 账号已禁用或已过期，禁止绕过有效期直接启用 Emby"}
	}
	return embyToggleDecision{Allowed: true}
}

// handleAdminEmbyUserKick 按 Emby 用户 ID 踢出其全部在线会话，用于审查页快速断连。
func (a *App) handleAdminEmbyUserKick(w http.ResponseWriter, r *http.Request, params Params) {
	embyID := strings.TrimSpace(params["embyId"])
	if embyID == "" {
		failWithCode(w, http.StatusBadRequest, ErrBadRequest, "缺少 Emby 用户 ID")
		return
	}
	if !a.embyConfigured() {
		failWithCode(w, http.StatusBadGateway, ErrEmbyNotConfigured, "Emby URL 或 API Token 未配置")
		return
	}
	kicked := a.kickEmbySessions(r.Context(), embyID)
	targetUID := int64(0)
	if linked, okLinked := a.store().FindUserByEmbyID(embyID); okLinked {
		targetUID = linked.UID
	}
	a.audit(r, "emby_user_kick", "admin", targetUID, map[string]any{"emby_user_id": embyID, "kicked_count": kicked})
	ok(w, "会话踢出完成", map[string]any{"emby_user_id": embyID, "kicked_count": kicked})
}
