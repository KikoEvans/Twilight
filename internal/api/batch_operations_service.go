package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/prejudice-studio/twilight/internal/store"
)

type batchOperationRequest struct {
	UIDs        []int64
	SelectAll   bool
	Filter      map[string]any
	ExcludeUIDs []int64
	Confirm     string
	Reason      string
	Days        int
	DeleteEmby  bool
	Scope       string
}

type batchOperationResult struct {
	Success     []int64        `json:"success"`
	Failed      []batchFailure `json:"failed"`
	SelectedAll bool           `json:"selected_all,omitempty"`
	Metadata    map[string]any `json:"metadata,omitempty"`
}

type batchFailure struct {
	UID     int64   `json:"uid"`
	Code    ErrCode `json:"code"`
	Message string  `json:"message"`
}

func (a *App) batchToggleUsers(ctx context.Context, req batchOperationRequest, enable bool, currentUID int64) (batchOperationResult, error) {
	result := batchOperationResult{
		Success:     make([]int64, 0),
		Failed:      make([]batchFailure, 0),
		SelectedAll: req.SelectAll,
		Metadata:    make(map[string]any),
	}

	for _, uid := range req.UIDs {
		target, okUser := a.store().User(uid)
		if !okUser {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrUserNotFound,
				Message: userNotFoundMessage,
			})
			continue
		}

		if a.userIsProtected(target) {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrUserProtected,
				Message: fmt.Sprintf("cannot batch toggle protected account: %s", a.protectedUserReason(target)),
			})
			continue
		}

		updated, err := a.store().SetUserActiveAtomic(uid, enable)
		if err == nil && !enable {
			if _, syncErr := a.disableRemoteEmbyForWebState(ctx, updated); syncErr != nil {
				err = syncErr
			}
		}

		if err != nil {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrInternal,
				Message: err.Error(),
			})
		} else {
			result.Success = append(result.Success, uid)
		}
	}

	return result, nil
}

// batchRenewalEmbyRequiredMessage 是批量续期/添加天数对单个未绑定 Emby 用户的失败文案。
const batchRenewalEmbyRequiredMessage = "该账号未绑定 Emby，不能续期或添加天数；请先让用户绑定或开通 Emby 后再操作"

// userMaintenanceFailureCode 把单用户维护操作（续期 / 添加天数）的 Store 错误映射
// 成批量响应里的结构化错误码与稳定文案，避免把 ErrEmbyRequired 这类业务拒绝
// 退化成通用 INTERNAL。
func userMaintenanceFailureCode(err error) (ErrCode, string) {
	switch {
	case errors.Is(err, store.ErrEmbyRequired):
		return ErrRenewRequiresEmby, batchRenewalEmbyRequiredMessage
	case errors.Is(err, errUserExpiryPermanent):
		return ErrUserExpiryPermanent, adminAddDaysPermanentMessage
	case errors.Is(err, errAddDaysInvalid):
		return ErrAddDaysInvalid, adminAddDaysDaysInvalidMessage
	case errors.Is(err, store.ErrNotFound):
		return ErrUserNotFound, userNotFoundMessage
	default:
		return ErrInternal, err.Error()
	}
}

func userMaintenanceBatchFailure(uid int64, err error) batchFailure {
	code, message := userMaintenanceFailureCode(err)
	return batchFailure{UID: uid, Code: code, Message: message}
}

func (a *App) batchRenewUsers(ctx context.Context, req batchOperationRequest) (batchOperationResult, error) {
	result := batchOperationResult{
		Success:     make([]int64, 0),
		Failed:      make([]batchFailure, 0),
		SelectedAll: req.SelectAll,
		Metadata:    map[string]any{"days": req.Days},
	}

	uids := uniqueInt64s(req.UIDs)
	now := time.Now()

	outcomes, batchErr := a.store().UpdateUsers(uids, func(u *store.User) error {
		// 管理员续期与自助续期同一约束：必须已有真实 Emby 绑定（非 pending-only）。
		if err := validateSelfServiceRenewalTarget(*u); err != nil {
			return err
		}
		// 永久账号保持永久：addDaysToExpiry 对永久哨兵会把 base 退化为 now，
		// 直接调用会把永久静默改成有限期。与单用户 handleAdminRenewUser 的
		// max(now, ExpiredAt) 语义对齐——永久 + N 天仍是永久，只按续期语义复位启用态。
		if expiryIsPermanent(u.ExpiredAt) {
			renewExpiryAndReactivate(u, u.ExpiredAt)
			return nil
		}
		renewExpiryAndReactivate(u, addDaysToExpiry(u.ExpiredAt, req.Days, now))
		return nil
	})

	if batchErr != nil {
		for _, uid := range uids {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrInternal,
				Message: batchErr.Error(),
			})
		}
	} else {
		for _, uid := range uids {
			if outcomes[uid] != nil {
				result.Failed = append(result.Failed, userMaintenanceBatchFailure(uid, outcomes[uid]))
			} else {
				result.Success = append(result.Success, uid)
			}
		}
	}

	return result, nil
}

// batchAddDaysUsers 是"添加天数"的批量实现：在 max(now, ExpiredAt) 上叠加 N 天，
// 与管理员续期共享绑定/永久账号/天数边界约束，并复用 batchOperationResult。
func (a *App) batchAddDaysUsers(ctx context.Context, req batchOperationRequest) (batchOperationResult, error) {
	result := batchOperationResult{
		Success:     make([]int64, 0),
		Failed:      make([]batchFailure, 0),
		SelectedAll: req.SelectAll,
		Metadata:    map[string]any{"days": req.Days},
	}

	uids := uniqueInt64s(req.UIDs)
	now := time.Now()

	outcomes, batchErr := a.store().UpdateUsers(uids, func(u *store.User) error {
		newExpiry, err := addDaysToUserExpiry(*u, req.Days, now)
		if err != nil {
			return err
		}
		if err := validateSelfServiceRenewalTarget(*u); err != nil {
			return err
		}
		renewExpiryAndReactivate(u, newExpiry)
		return nil
	})

	if batchErr != nil {
		for _, uid := range uids {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrInternal,
				Message: batchErr.Error(),
			})
		}
	} else {
		for _, uid := range uids {
			if outcomes[uid] != nil {
				result.Failed = append(result.Failed, userMaintenanceBatchFailure(uid, outcomes[uid]))
			} else {
				result.Success = append(result.Success, uid)
			}
		}
	}

	return result, nil
}

func (a *App) batchDeleteUsers(ctx context.Context, req batchOperationRequest, currentUID int64) (batchOperationResult, error) {
	result := batchOperationResult{
		Success:     make([]int64, 0),
		Failed:      make([]batchFailure, 0),
		SelectedAll: req.SelectAll,
		Metadata:    make(map[string]any),
	}

	for _, uid := range req.UIDs {
		if uid == currentUID {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrBatchSelfTarget,
				Message: "cannot delete current admin",
			})
			continue
		}

		target, okUser := a.store().User(uid)
		if !okUser {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrUserNotFound,
				Message: userNotFoundMessage,
			})
			continue
		}

		if a.userIsProtected(target) {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrUserProtected,
				Message: fmt.Sprintf("cannot batch delete protected account: %s", a.protectedUserReason(target)),
			})
			continue
		}

		if req.DeleteEmby && target.EmbyID != "" {
			if !a.embyConfigured() {
				result.Failed = append(result.Failed, batchFailure{
					UID:     uid,
					Code:    ErrEmbyNotConfigured,
					Message: "delete_emby: emby not configured",
				})
				continue
			}
			if err := a.embyDelete(ctx, "/Users/"+urlPathEscape(target.EmbyID)); err != nil {
				if !strings.Contains(err.Error(), "remote status 404") {
					result.Failed = append(result.Failed, batchFailure{
						UID:     uid,
						Code:    ErrInternal,
						Message: err.Error(),
					})
					continue
				}
			}
		}

		if err := a.deleteLocalUser(context.WithoutCancel(ctx), target); err != nil {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrInternal,
				Message: err.Error(),
			})
		} else {
			result.Success = append(result.Success, uid)
		}
	}

	return result, nil
}

func (a *App) batchToggleEmby(ctx context.Context, req batchOperationRequest, enable bool) (batchOperationResult, error) {
	result := batchOperationResult{
		Success:     make([]int64, 0),
		Failed:      make([]batchFailure, 0),
		SelectedAll: req.SelectAll,
		Metadata:    map[string]any{"emby_enabled": enable, "skipped_no_emby": 0},
	}

	if !a.embyConfigured() {
		return result, fmt.Errorf("Emby URL 或 API Token 未配置")
	}

	skippedNoEmby := 0
	for _, uid := range req.UIDs {
		target, okUser := a.store().User(uid)
		if !okUser {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrUserNotFound,
				Message: userNotFoundMessage,
			})
			continue
		}

		if a.userIsProtected(target) {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrUserProtected,
				Message: fmt.Sprintf("cannot batch toggle Emby for protected account: %s", a.protectedUserReason(target)),
			})
			continue
		}

		if strings.TrimSpace(target.EmbyID) == "" {
			skippedNoEmby++
			continue
		}

		if enable && !a.embyShouldEnableUser(target) {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrConflict,
				Message: "web account disabled or expired; refusing to enable Emby",
			})
			continue
		}

		if err := a.embyApplyEnabledState(ctx, uid, target.EmbyID, enable); err != nil {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrInternal,
				Message: err.Error(),
			})
		} else {
			result.Success = append(result.Success, uid)
		}
	}

	result.Metadata["skipped_no_emby"] = skippedNoEmby
	return result, nil
}

func (a *App) batchRefreshStatus(ctx context.Context, req batchOperationRequest) (batchOperationResult, error) {
	result := batchOperationResult{
		Success:     make([]int64, 0),
		Failed:      make([]batchFailure, 0),
		SelectedAll: req.SelectAll,
		Metadata:    map[string]any{"telegram_updated": 0, "emby_disabled": 0},
	}

	tgUpdated, embyDisabled := 0, 0
	scope := normalizeRefreshScope(req.Scope)

	for _, uid := range req.UIDs {
		target, okUser := a.store().User(uid)
		if !okUser {
			result.Failed = append(result.Failed, batchFailure{
				UID:     uid,
				Code:    ErrUserNotFound,
				Message: userNotFoundMessage,
			})
			continue
		}

		summary := a.refreshUserExternalStatus(ctx, target, scope)
		if boolish(summary["telegram_username_updated"]) {
			tgUpdated++
		}
		if boolish(summary["emby_disabled_synced"]) {
			embyDisabled++
		}

		result.Success = append(result.Success, uid)
	}

	result.Metadata["telegram_updated"] = tgUpdated
	result.Metadata["emby_disabled"] = embyDisabled
	return result, nil
}
