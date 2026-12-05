package api

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"testing"
)

// TestDeleteLocalUserRemovesTicketAttachmentDirs 回归 BIZ-001：
// 删除本地用户时必须同时清理该用户名下工单的图片目录，否则
// UploadDir/tickets/<ticketID>/ 会永久成为孤儿——保留期清理任务
// (cleanup_ticket_images) 只枚举仍然存在的工单，工单行随用户删除后
// 就再也扫不到这些目录。
//
// 该用例依赖 PostgreSQL（newTestApp），未设置 TWILIGHT_TEST_DSN 时会 skip；
// DB 回归由 captain 统一执行。
func TestDeleteLocalUserRemovesTicketAttachmentDirs(t *testing.T) {
	app := newTestApp(t)
	enableTicketSystem(t, app, nil)
	owner := registerAndLogin(t, app, "ticket-delete-owner", "Owner123456")
	other := registerAndLogin(t, app, "ticket-delete-other", "Other123456")

	ownerTicket := createTicket(t, app, "owner ticket", "owner content", owner)
	otherTicket := createTicket(t, app, "other ticket", "other content", other)
	if rr := uploadTicketImage(t, app, ownerTicket, "owner.png", pngBytes(), owner); rr.Code != http.StatusCreated {
		t.Fatalf("upload owner image status = %d body=%s", rr.Code, rr.Body.String())
	}
	if rr := uploadTicketImage(t, app, otherTicket, "other.png", pngBytes(), other); rr.Code != http.StatusCreated {
		t.Fatalf("upload other image status = %d body=%s", rr.Code, rr.Body.String())
	}
	ownerDir, err := app.ticketAttachmentDir(ownerTicket)
	if err != nil {
		t.Fatalf("ticketAttachmentDir(owner): %v", err)
	}
	otherDir, err := app.ticketAttachmentDir(otherTicket)
	if err != nil {
		t.Fatalf("ticketAttachmentDir(other): %v", err)
	}
	if _, err := os.Stat(ownerDir); err != nil {
		t.Fatalf("owner attachment dir should exist before delete: %v", err)
	}

	target, found := app.store().FindUserByUsername("ticket-delete-owner")
	if !found {
		t.Fatal("owner user not found")
	}
	if err := app.deleteLocalUser(context.Background(), target); err != nil {
		t.Fatalf("deleteLocalUser: %v", err)
	}

	if _, err := os.Stat(ownerDir); !os.IsNotExist(err) {
		t.Fatalf("owner ticket attachment dir should be removed after user delete, stat err = %v", err)
	}
	if _, err := os.Stat(otherDir); err != nil {
		t.Fatalf("other user's ticket attachment dir must be preserved: %v", err)
	}
	if _, found := app.store().Ticket(ownerTicket); found {
		t.Fatal("owner ticket row should be deleted with the user")
	}
	if _, found := app.store().User(target.UID); found {
		t.Fatal("owner user should be deleted")
	}
}

// TestBatchDeleteUsersRemovesTicketAttachmentDirs 验证批量删除入口同样清理工单
// 附件目录：handleBatchDeleteUsers（以及 V2 delegate）最终复用 deleteLocalUser，
// 不能只修单用户删除路径。同样依赖 PostgreSQL，无 DSN 时 skip。
func TestBatchDeleteUsersRemovesTicketAttachmentDirs(t *testing.T) {
	app := newTestApp(t)
	enableTicketSystem(t, app, nil)
	admin := registerAdmin(t, app, "ticket-batch-admin", "Admin123456")
	owner := registerAndLogin(t, app, "ticket-batch-owner", "Owner123456")

	ticketID := createTicket(t, app, "batch ticket", "batch content", owner)
	if rr := uploadTicketImage(t, app, ticketID, "batch.png", pngBytes(), owner); rr.Code != http.StatusCreated {
		t.Fatalf("upload image status = %d body=%s", rr.Code, rr.Body.String())
	}
	dir, err := app.ticketAttachmentDir(ticketID)
	if err != nil {
		t.Fatalf("ticketAttachmentDir: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("attachment dir should exist before delete: %v", err)
	}

	target, found := app.store().FindUserByUsername("ticket-batch-owner")
	if !found {
		t.Fatal("owner user not found")
	}
	body := `{"uids":[` + strconv.FormatInt(target.UID, 10) + `],"confirm":` + strconv.Quote(confirmBatchDeleteUsers) + `,"delete_emby":false}`
	rr := doJSON(app, http.MethodPost, "/api/v1/batch/users/delete", body, admin)
	if rr.Code != http.StatusOK {
		t.Fatalf("batch delete status = %d body=%s", rr.Code, rr.Body.String())
	}
	if _, found := app.store().User(target.UID); found {
		t.Fatal("owner user should be deleted by batch delete")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("batch delete should remove ticket attachment dir, stat err = %v", err)
	}
}
