package api

import (
	"context"

	"github.com/prejudice-studio/twilight/internal/store"
)

// deleteLocalUser 是 App 层删除本地用户的唯一入口：Store 级联删除 + 会话清理 +
// 工单附件目录清理。所有单用户/批量/调度/Telegram 删除路径都必须走这里。
func (a *App) deleteLocalUser(ctx context.Context, u store.User) error {
	// 工单元数据随用户一起被 Store.DeleteUser 删除，删除之后就再也查不到该用户的
	// 工单 ID。因此必须在删除前枚举工单 ID，删除成功后再逐个清理磁盘目录，
	// 否则 UploadDir/tickets/<id>/ 会永久成为孤儿（BIZ-001）。
	var ticketIDs []int64
	if u.UID > 0 {
		// TicketFilter 的 UID 过滤是 ">0 才生效"，传 0 会匹配全部工单；
		// 这里显式保证只枚举本用户名下的工单。
		for _, ticket := range a.store().ListTickets(store.TicketFilter{UID: u.UID}) {
			ticketIDs = append(ticketIDs, ticket.ID)
		}
	}
	if err := a.store().DeleteUser(u.UID); err != nil {
		return err
	}
	if ctx != nil {
		a.sessions().DeleteUser(ctx, u.UID)
	}
	// 附件清理是 best-effort：removeTicketAttachmentDir 内部只记日志、不返回错误，
	// 目录清理失败不得改变删除结果（工单元数据已随用户删除，残留文件只能靠日志追查）。
	for _, ticketID := range ticketIDs {
		a.removeTicketAttachmentDir(ticketID)
	}
	return nil
}
