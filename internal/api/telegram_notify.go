package api

// telegram_notify.go 集中"通过 Telegram 通知用户"的发信入口。
//
// 求片是唯一一类"必须通知到申请人"的业务动作：管理员受理 / 拒绝后，用户需要
// 在 Telegram 里收到结果。历史实现把 `TelegramID == 0` 当成"不允许求片"的前置
// 条件（`MEDIA_REQUEST_TG_REQUIRED`），导致没绑定 Telegram 的用户完全无法求片。
// 现在前端门槛已移除，通知链路改为"尽力而为"：
//
//   - 申请人是 Telegram 绑定用户且 Bot 可用时，提交后异步推送一条确认消息；
//   - 未绑定 Telegram / Bot 未配置 / 全局通知关闭时，**显式跳过**并写 Debug
//     运行时日志（reason 可诊断），绝不把 0 交给 Telegram API（那会是一次
//     必然失败的请求，还会在日志里留下无意义的错误）。
//
// 该文件只做"目标解析 + 跳过判定 + 有界异步发送"，不承载业务规则。

import (
	"context"
	"fmt"
	"strings"
	"time"

	"go.uber.org/zap"

	"github.com/prejudice-studio/twilight/internal/store"
)

// mediaRequestNotifyTimeout 是单条求片通知的总预算（含连接与响应）。
// 通知是副作用，不能拖住任何请求或批处理。
const mediaRequestNotifyTimeout = 10 * time.Second

// mediaRequestNotifySend 是真正的发送函数。抽成变量是为了让单元测试可以替换它，
// 从而断言"未绑定用户不会触发任何发送""已绑定用户收到的 chat_id 一定是正数"。
// 生产路径恒为 telegramSendMessage。
var mediaRequestNotifySend = func(a *App, ctx context.Context, chatID int64, text string) error {
	return a.telegramSendMessage(ctx, chatID, text)
}

// mediaRequestNotificationTarget 计算求片通知实际可用的 Telegram chat ID。
// 返回值 chatID <= 0 时，skipReason 说明跳过原因，调用方必须直接跳过：
//
//	telegram_unbound      申请人的本地账号没有绑定 Telegram（TelegramID == 0）
//	telegram_unavailable  Bot 未启用或未配置 Token
//	notifications_disabled 全局通知开关关闭
//
// 该判定是纯逻辑（只读配置与请求快照），可以在没有数据库的环境里单元测试。
func (a *App) mediaRequestNotificationTarget(req store.MediaRequest) (int64, string) {
	if req.TelegramID <= 0 {
		return 0, "telegram_unbound"
	}
	if !a.cfg().NotificationEnabled {
		return 0, "notifications_disabled"
	}
	if !a.telegramAvailable() {
		return 0, "telegram_unavailable"
	}
	return req.TelegramID, ""
}

// mediaRequestNotificationText 生成求片提交通知正文。标题已在创建路径按
// mediaRequestTitleMaxRunes 截断，这里再兜一次长度，避免异常数据把消息撑爆。
func mediaRequestNotificationText(req store.MediaRequest) string {
	title := truncateString(strings.TrimSpace(req.Title), mediaRequestTitleMaxRunes)
	if title == "" {
		title = "未命名条目"
	}
	var b strings.Builder
	b.WriteString("📥 求片已提交\n\n")
	b.WriteString("标题：")
	b.WriteString(title)
	if source := strings.TrimSpace(req.Source); source != "" {
		b.WriteString("\n来源：")
		b.WriteString(strings.ToUpper(source))
	}
	if key := strings.TrimSpace(req.RequireKey); key != "" {
		b.WriteString("\n单号：")
		b.WriteString(key)
	}
	b.WriteString("\n\n管理员处理后会通过本 Bot 继续通知你。")
	return b.String()
}

// notifyMediaRequestSubmitted 在求片创建成功后异步通知申请人。
//
// 语义保证：
//   - 未绑定 Telegram（req.TelegramID == 0）时**显式跳过**：写 Debug 日志
//     `media request notification skipped`（带 reason），不发起任何网络请求；
//   - 发送在独立 goroutine 内完成，带 panic 恢复与 mediaRequestNotifyTimeout，
//     因此不会阻塞 HTTP 响应，也不会因为 Bot 故障把请求打挂；
//   - 失败只记 Warn 日志，不写审计（通知是副作用，不是状态变更）。
func (a *App) notifyMediaRequestSubmitted(req store.MediaRequest) {
	chatID, skipReason := a.mediaRequestNotificationTarget(req)
	if chatID <= 0 {
		zap.L().Debug("media request notification skipped",
			zap.Int64("request_id", req.ID),
			zap.Int64("uid", req.UID),
			zap.String("reason", skipReason),
		)
		return
	}
	text := mediaRequestNotificationText(req)
	// 在启动 goroutine 前捕获发送函数：测试替换 seam 后立刻恢复也不会让已排队的
	// 通知改走生产发送路径。
	send := mediaRequestNotifySend
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				zap.L().Warn("media request notification panicked",
					zap.Int64("request_id", req.ID),
					zap.Int64("uid", req.UID),
					zap.String("panic", redactSensitiveText(fmt.Sprint(recovered))),
				)
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), mediaRequestNotifyTimeout)
		defer cancel()
		if err := send(a, ctx, chatID, text); err != nil {
			zap.L().Warn("media request notification failed",
				zap.Int64("request_id", req.ID),
				zap.Int64("uid", req.UID),
				zap.Error(err),
			)
		}
	}()
}
