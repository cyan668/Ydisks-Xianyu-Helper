package server

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"xianyu-go/internal/db"
)

// TestReplyFallbackAndMessageFiltersContract 验证商品兜底与两种消息过滤动作的真实路由、回读和删除。
func TestReplyFallbackAndMessageFiltersContract(t *testing.T) {
	// testKey 为本地服务数据库中的发送正文快照提供隔离密钥。
	t.Setenv("XIANYU_DATA_KEY", "item-fallback-contract-test-key")
	// srv、store、cleanup 提供完整 Router 与隔离 SQLite 数据库。
	srv, store, cleanup := newTestServer(t)
	defer cleanup()
	// handler、session 是本地认证会话和真实路由树。
	handler := srv.Router()
	// session 是登录后的同一用户身份，所有 API 请求均通过真实鉴权中间件。
	session := loginHelper(t, handler)
	// ctx 是账号夹具写入使用的本地上下文。
	ctx := context.Background()
	// err 保存停用账号摘要的本地数据库写入结果。
	if _, err := store.DB.ExecContext(ctx, `INSERT OR IGNORE INTO cookies(id,value,user_id) VALUES('acc1','cookie-value',1)`); err != nil {
		t.Fatal(err)
	}
	// itemID 是通过测试商品 API 创建的本地商品，商品兜底配置必须通过真实商品所有权校验。
	if err := store.Items.Upsert(ctx, &db.ItemInfoRow{CookieID: "acc1", ItemID: "item-1", ItemTitle: "fixture"}); err != nil {
		t.Fatal(err)
	}

	// fallback 保存独立商品兜底配置；账号依旧是数据库中的停用夹具。
	if response := greetingRequest(t, handler, session, http.MethodPut, "/api/v1/reply-rules/fallback/acc1/item-1", `{"enabled":true,"reply_content":"你好######请发送订单号"}`); response.Code != http.StatusOK {
		t.Fatalf("fallback save status=%d body=%s", response.Code, response.Body.String())
	}
	// response 回读商品兜底 DTO，验证正文与写入后的配置一致。
	if response := greetingRequest(t, handler, session, http.MethodGet, "/api/v1/reply-rules/fallback?cookie_id=acc1", ""); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "请发送订单号") {
		t.Fatalf("fallback list status=%d body=%s", response.Code, response.Body.String())
	}
	// response 删除配置成功但发送保护由独立数据库表保存。
	if response := greetingRequest(t, handler, session, http.MethodDelete, "/api/v1/reply-rules/fallback/acc1/item-1", ""); response.Code != http.StatusOK {
		t.Fatalf("fallback delete status=%d body=%s", response.Code, response.Body.String())
	}
	// err 为发送账本创建会话外键，不代表该账号或会话已启用。
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO chat_sessions(cookie_id,chat_id,buyer_id) VALUES(?,?,?)`, "acc1", "review-chat", "buyer-1"); err != nil {
		t.Fatal(err)
	}
	// ruleSnapshot、contentSnapshot 保存当前停用兜底规则的文本版本夹具。
	ruleSnapshot, contentSnapshot := "你好######请发送订单号", "你好######请发送订单号"
	// claimErr 经真实仓储创建加密快照，测试不访问未导出的加密实现。
	if _, claimed, claimErr := store.ItemFallbacks.Claim(ctx, "acc1", "review-chat", "item-1", 2, ruleSnapshot, contentSnapshot); claimErr != nil || !claimed {
		t.Fatalf("claim pending fixture: claimed=%v err=%v", claimed, claimErr)
	}
	// markErr 让首段确认后转入未知状态，供真实核对接口读取。
	if markErr := store.ItemFallbacks.MarkSegmentSent(ctx, "acc1", "review-chat", "item-1", 0); markErr != nil {
		t.Fatal(markErr)
	}
	// markErr 将已确认首段的夹具隔离为待人工核对。
	if markErr := store.ItemFallbacks.MarkUncertain(ctx, "acc1", "review-chat", "item-1"); markErr != nil {
		t.Fatal(markErr)
	}
	// pendingID 是待核对账本真实主键，用于断言两个互斥结论的本地收口行为。
	var pendingRows []db.ItemFallbackRecordSummary
	// pendingRows、pendingErr 保存账本真实 ID 与隔离数据库查询结果。
	pendingRows, pendingErr := store.ItemFallbacks.ListPendingForUser(ctx, 1, "acc1")
	if pendingErr != nil || len(pendingRows) != 1 {
		t.Fatalf("pending rows=%+v err=%v", pendingRows, pendingErr)
	}
	// changedRule 回读夹具商品当前已保存的模板。
	// listPending 是只含会话定位字段的成功 HTTP 摘要。
	listPending := greetingRequest(t, handler, session, http.MethodGet, "/api/v1/reply-rules/fallback-pending?cookie_id=acc1", "")
	if listPending.Code != http.StatusOK || strings.Contains(listPending.Body.String(), "你好") || !strings.Contains(listPending.Body.String(), "review-chat") || !strings.Contains(listPending.Body.String(), `"template_changed":true`) {
		t.Fatalf("fallback pending status=%d body=%s", listPending.Code, listPending.Body.String())
	}
	// resolve 是用户核对后确认已送达的本地状态更新，不发送旧消息。
	resolvePath := "/api/v1/reply-rules/fallback-pending/" + itoa(pendingRows[0].ID) + "/resolve"
	// response 保存人工未送达确认接口的状态更新结果。
	if response := greetingRequest(t, handler, session, http.MethodPost, resolvePath, `{"confirmed_sent":true}`); response.Code != http.StatusOK {
		t.Fatalf("fallback pending resolve status=%d body=%s", response.Code, response.Body.String())
	}
	// recordAfterReview、recordErr 确认未送达结论只留下可续发的本地失败状态。
	recordAfterReview, recordErr := store.ItemFallbacks.GetRecord(ctx, "acc1", "review-chat", "item-1")
	if recordErr != nil || recordAfterReview.Status != "sent" || recordAfterReview.SegmentsSent != 1 {
		t.Fatalf("未送达核对结果=%+v err=%v", recordAfterReview, recordErr)
	}

	// filter 创建只跳过回复，浏览器通知用途由另一条 action 明确区分。
	created := greetingRequest(t, handler, session, http.MethodPost, "/api/v1/message-filters", `{"cookie_id":"acc1","keyword":"验证码","action":"skip_reply","enabled":true}`)
	if created.Code != http.StatusOK || !strings.Contains(created.Body.String(), "skip_reply") {
		t.Fatalf("filter create status=%d body=%s", created.Code, created.Body.String())
	}
	// response 回读当前账号过滤词，校验列表 endpoint 的 DTO。
	if response := greetingRequest(t, handler, session, http.MethodGet, "/api/v1/message-filters?cookie_id=acc1", ""); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "验证码") {
		t.Fatalf("filter list status=%d body=%s", response.Code, response.Body.String())
	}
	// filterID 保存真实新增过滤规则主键，用于更新和删除端点的完整成功契约。
	var filterRow messageFilterResponse
	// err 解码新增响应，以服务端主键调用更新和删除 endpoint。
	if err := json.Unmarshal(created.Body.Bytes(), &filterRow); err != nil || filterRow.ID == 0 {
		t.Fatalf("filter response=%+v err=%v", filterRow, err)
	}
	// response 验证更新后唯一 action 已变更为 skip_notify。
	if response := greetingRequest(t, handler, session, http.MethodPut, "/api/v1/message-filters/"+itoa(filterRow.ID), `{"cookie_id":"acc1","keyword":"验证码","action":"skip_notify","enabled":false}`); response.Code != http.StatusOK || !strings.Contains(response.Body.String(), "skip_notify") {
		t.Fatalf("filter update status=%d body=%s", response.Code, response.Body.String())
	}
	// response 删除本用户已回读主键对应的过滤规则。
	if response := greetingRequest(t, handler, session, http.MethodDelete, "/api/v1/message-filters/"+itoa(filterRow.ID), ""); response.Code != http.StatusOK {
		t.Fatalf("filter delete status=%d body=%s", response.Code, response.Body.String())
	}
}
