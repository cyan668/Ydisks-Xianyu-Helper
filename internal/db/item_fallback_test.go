package db

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"
)

// TestItemFallbackRulesAndRecords 验证商品规则、会话商品唯一发送领取及分段检查点。
func TestItemFallbackRulesAndRecords(t *testing.T) {
	// testKey 为本用例数据库快照加密提供隔离密钥，不与生产数据共享。
	t.Setenv("XIANYU_DATA_KEY", "item-fallback-test-key")
	// store、cleanup 是当前测试隔离数据库与资源释放函数。
	store, cleanup := newTestDB(t)
	defer cleanup()
	// ownerID、cookieID 是当前用户归属的测试账号。
	_, cookieID := seedAccount(t, store)
	// ctx 在全部本地数据库调用中保持同一测试上下文。
	ctx := context.Background()
	// err 确认第一个会话父记录满足一次性账本外键。
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO chat_sessions(cookie_id,chat_id,buyer_id) VALUES(?,?,?)`, cookieID, "chat-1", "buyer"); err != nil {
		t.Fatal(err)
	}
	// err 为第二个独立会话建立账本外键。
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO chat_sessions(cookie_id,chat_id,buyer_id) VALUES(?,?,?)`, cookieID, "chat-2", "other-buyer"); err != nil {
		t.Fatal(err)
	}
	// rule 是待验证的分段兜底模板及启用状态。
	rule := ItemFallbackRule{CookieID: cookieID, ItemID: "item-1", Enabled: true, ReplyContent: "第一段######第二段"}
	// err 确认模板能通过账号商品键写入。
	if err := store.ItemFallbacks.Upsert(ctx, rule); err != nil {
		t.Fatal(err)
	}
	// got、err 验证持久化规则字段无损回读。
	if got, err := store.ItemFallbacks.Get(ctx, cookieID, rule.ItemID); err != nil || got != rule {
		t.Fatalf("商品规则回读=%+v err=%v", got, err)
	}
	// contentSnapshot 是本用例展开后逐段发送的文字版本。
	contentSnapshot := "第一段######第二段"
	// claimed、err 验证模板快照下首次会话只由一个处理器领取。
	if _, claimed, err := store.ItemFallbacks.Claim(ctx, cookieID, "chat-1", rule.ItemID, 2, rule.ReplyContent, contentSnapshot); err != nil || !claimed {
		t.Fatalf("首次领取 claimed=%t err=%v", claimed, err)
	}
	// claimed、err 验证同会话二次领取被一次性约束挡住。
	if _, claimed, err := store.ItemFallbacks.Claim(ctx, cookieID, "chat-1", rule.ItemID, 2, rule.ReplyContent, contentSnapshot); err != nil || claimed {
		t.Fatalf("同会话重复领取 claimed=%t err=%v", claimed, err)
	}
	// claimed、err 验证不同聊天会话有独立发送权。
	if _, claimed, err := store.ItemFallbacks.Claim(ctx, cookieID, "chat-2", rule.ItemID, 2, rule.ReplyContent, contentSnapshot); err != nil || !claimed {
		t.Fatalf("不同会话应可独立领取 claimed=%t err=%v", claimed, err)
	}
	// err 模拟同一买家以另一会话标识咨询同一商品，协议后缀不得绕过一次性保护。
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO chat_sessions(cookie_id,chat_id,buyer_id) VALUES(?,?,?)`, cookieID, "alias-chat", "buyer@goofish"); err != nil {
		t.Fatal(err)
	}
	// claimed、err 表明同买家另一会话不会重复领取。
	if _, claimed, err := store.ItemFallbacks.Claim(ctx, cookieID, "alias-chat", rule.ItemID, 2, rule.ReplyContent, contentSnapshot); err != nil || claimed {
		t.Fatalf("买家跨会话重复领取 claimed=%t err=%v", claimed, err)
	}
	// err 推进第一段已确认发送检查点。
	if err := store.ItemFallbacks.MarkSegmentSent(ctx, cookieID, "chat-1", rule.ItemID, 0); err != nil {
		t.Fatal(err)
	}
	// err 验证相同段序号不能重复推进持久化检查点。
	if err := store.ItemFallbacks.MarkSegmentSent(ctx, cookieID, "chat-1", rule.ItemID, 0); err == nil {
		t.Fatal("不能重复提交或覆盖分段检查点")
	}
	// failedErr 标记明确未发送的第二段以验证恢复不重发第一段。
	if failedErr := store.ItemFallbacks.MarkFailed(ctx, cookieID, "chat-1", rule.ItemID); failedErr != nil {
		t.Fatal(failedErr)
	}
	// record、claimed、err 验证重领从已确认的第一段继续。
	if record, claimed, err := store.ItemFallbacks.Claim(ctx, cookieID, "chat-1", rule.ItemID, 2, rule.ReplyContent, contentSnapshot); err != nil || !claimed || record.SegmentsSent != 1 {
		t.Fatalf("失败段接续 record=%+v claimed=%t err=%v", record, claimed, err)
	}
	// err 把无法确认平台结果的续发责任转入人工核对状态。
	if err := store.ItemFallbacks.MarkUncertain(ctx, cookieID, "chat-1", rule.ItemID); err != nil {
		t.Fatal(err)
	}
	// record、err 确认未知状态仍保留已发送进度。
	if record, err := store.ItemFallbacks.GetRecord(ctx, cookieID, "chat-1", rule.ItemID); err != nil || record.Status != "uncertain" || record.SegmentsSent != 1 {
		t.Fatalf("未知投递记录=%+v err=%v", record, err)
	}
	// claimed、err 确认未知状态不得由自动流程重新领取。
	if _, claimed, err := store.ItemFallbacks.Claim(ctx, cookieID, "chat-1", rule.ItemID, 2, rule.ReplyContent, contentSnapshot); err != nil || claimed {
		t.Fatalf("未知状态不能自动重放 claimed=%t err=%v", claimed, err)
	}
	// err 验证未发送完成的记录不能被正常流程标记为 sent。
	if err := store.ItemFallbacks.MarkFinished(ctx, cookieID, "chat-1", rule.ItemID, 2); err == nil {
		t.Fatal("未知投递状态不能被正常流程收口 sent")
	}
	// err 收口一条明确失败的测试账本，以验证模板变化不能继承旧段数。
	if _, err := store.DB.ExecContext(ctx, `UPDATE item_fallback_records SET status='failed' WHERE cookie_id=? AND chat_id=? AND item_id=?`, cookieID, "chat-1", rule.ItemID); err != nil {
		t.Fatal(err)
	}
	// changedTemplate 模拟在旧版首段已经送达后编辑配置，不能用新版后段覆盖。
	changedTemplate := "新版本首段######新版本后段"
	// changedRecord、claimed、err 验证编辑后的模板不会混用旧版进度。
	changedRecord, claimed, err := store.ItemFallbacks.Claim(ctx, cookieID, "chat-1", rule.ItemID, 2, changedTemplate, changedTemplate)
	if err != nil || claimed || changedRecord.Status != "uncertain" {
		t.Fatalf("发送前未核对结果不能被新消息猜测为未送达 record=%+v claimed=%v err=%v", changedRecord, claimed, err)
	}
	// pending、pendingErr 通过公开摘要查询取得当前人工核对责任的稳定主键。
	pending, pendingErr := store.ItemFallbacks.ListPendingForUser(ctx, 1, cookieID)
	if pendingErr != nil || len(pending) != 1 {
		t.Fatalf("pending: rows=%+v err=%v", pending, pendingErr)
	}
	// err 确认零进度旧记录才可从当前模板重新领取，本测试用例随后覆盖部分送达改版。
	if _, err := store.DB.ExecContext(ctx, `UPDATE item_fallback_records SET segments_sent=0 WHERE id=?`, pending[0].ID); err != nil {
		t.Fatal(err)
	}
	// err 用隔离夹具把旧未知段重置成没有确认任何送达。
	if err := store.ItemFallbacks.ResolveUncertain(ctx, 1, pending[0].ID, false); err != nil {
		t.Fatal(err)
	}
	changedRecord, claimed, err = store.ItemFallbacks.Claim(ctx, cookieID, "chat-1", rule.ItemID, 2, rule.ReplyContent, contentSnapshot)
	if err != nil || !claimed || changedRecord.SegmentsSent != 0 {
		t.Fatalf("人工确认未送达后下一条消息应从头安全领取 record=%+v claimed=%v err=%v", changedRecord, claimed, err)
	}
	// err 模拟新模板首段已送达，随后第二段明确失败并保留混合版本风险。
	if err := store.ItemFallbacks.MarkSegmentSent(ctx, cookieID, "chat-1", rule.ItemID, 0); err != nil {
		t.Fatal(err)
	}
	// err 推进新版第一段，后续改版时已发送前缀不能丢失。
	if err := store.ItemFallbacks.MarkFailed(ctx, cookieID, "chat-1", rule.ItemID); err != nil {
		t.Fatal(err)
	}
	// changedRecord、claimed、err 验证已有发送前缀时改版会升级为人工核对。
	// err 确认已有前缀后修改商品规则仍需人工处理，不得拼接新模板后缀。
	if err := store.ItemFallbacks.Upsert(ctx, ItemFallbackRule{CookieID: cookieID, ItemID: rule.ItemID, Enabled: true, ReplyContent: "第三种模板######后续"}); err != nil {
		t.Fatal(err)
	}
	// pendingRows、pendingErr 返回非正文摘要，已发送前缀必须升级为人工核对。
	pendingRows, pendingErr := store.ItemFallbacks.ListPendingForUser(ctx, 1, cookieID)
	if pendingErr != nil || len(pendingRows) != 1 || !pendingRows[0].TemplateChanged {
		t.Fatalf("规则变化后的核对摘要=%+v err=%v", pendingRows, pendingErr)
	}
	// err 保存人工核对后的最终保护。
	if err := store.ItemFallbacks.ResolveUncertain(ctx, 1, pendingRows[0].ID, false); err != nil {
		t.Fatal(err)
	}
	changedRecord, claimed, err = store.ItemFallbacks.Claim(ctx, cookieID, "chat-1", rule.ItemID, 2, "第三种模板######后续", "第三种模板######后续")
	if err != nil || claimed || changedRecord.Status != "closed" {
		t.Fatalf("部分送达后改版并人工核对不得自动续发新模板 record=%+v claimed=%v err=%v", changedRecord, claimed, err)
	}
}

// TestItemFallbackConcurrentClaim 验证多条相同消息并发时只有一个处理器取得商品兜底发送责任。
func TestItemFallbackConcurrentClaim(t *testing.T) {
	// testKey 为并发领取快照提供仅限本测试数据库的加密密钥。
	t.Setenv("XIANYU_DATA_KEY", "item-fallback-concurrent-test-key")
	// store、cleanup 管理并发领取测试的隔离数据库。
	store, cleanup := newTestDB(t)
	defer cleanup()
	// cookieID 是当前本地测试账号的唯一键。
	_, cookieID := seedAccount(t, store)
	// ctx 供父会话写入和所有并发领取共享。
	ctx := context.Background()
	// err 建立满足发送台账外键的共享聊天会话。
	if _, err := store.DB.ExecContext(ctx, `INSERT INTO chat_sessions(cookie_id,chat_id,buyer_id) VALUES(?,?,?)`, cookieID, "same-chat", "buyer"); err != nil {
		t.Fatal(err)
	}
	// ready、start、results 同步并发领取并收集唯一胜者。
	ready := make(chan struct{}, 12)
	// start 在所有协程就绪后同时释放以制造唯一键竞争。
	start := make(chan struct{})
	// results 收集每个并发调用是否独占领取成功。
	results := make(chan bool, 12)
	// wait 确保全部领取协程退出后再检查结果。
	var wait sync.WaitGroup
	// index 是当前正在启动的并发领取协程序号。
	for index := 0; index < cap(ready); index++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			ready <- struct{}{}
			<-start
			// claimed、err 记录此协程是否获得唯一发送责任。
			_, claimed, err := store.ItemFallbacks.Claim(ctx, cookieID, "same-chat", "item", 1, "唯一测试规则", "唯一测试正文")
			results <- err == nil && claimed
		}()
	}
	// index 确认每个领取协程都到达统一起跑点。
	for index := 0; index < cap(ready); index++ {
		<-ready
	}
	close(start)
	wait.Wait()
	close(results)
	// winners 统计唯一键竞争中实际领取成功的调用数。
	winners := 0
	// claimed 表示当前并发结果是否成功取得发送责任。
	for claimed := range results {
		if claimed {
			winners++
		}
	}
	if winners != 1 {
		t.Fatalf("并发领取者数量=%d，预期 1", winners)
	}
}

// TestMessageFilterRules 验证两种过滤动作独立、账号隔离及固定大小写不敏感包含匹配。
func TestMessageFilterRules(t *testing.T) {
	// store、cleanup 管理过滤规则测试的隔离数据库。
	store, cleanup := newTestDB(t)
	defer cleanup()
	// ownerID、cookieID 提供规则所有者和本地账号范围。
	ownerID, cookieID := seedAccount(t, store)
	// ctx 供规则写入、匹配读取和所有权拒绝共用。
	ctx := context.Background()
	// rule 是本用例分别覆盖启用回复、启用通知和停用状态的配置。
	for _, rule := range []MessageFilterRule{
		{CookieID: cookieID, Keyword: "验证码", Action: MessageFilterSkipReply, Enabled: true},
		{CookieID: cookieID, Keyword: "订单已完成", Action: MessageFilterSkipNotification, Enabled: true},
		{CookieID: cookieID, Keyword: "停用词", Action: MessageFilterSkipReply, Enabled: false},
	} {
		// err 保存当前过滤用途配置。
		if _, err := store.MessageFilters.Save(ctx, ownerID, rule); err != nil {
			t.Fatal(err)
		}
	}
	// replyRules、replyErr 限定只取回复过滤动作。
	replyRules, replyErr := store.MessageFilters.EnabledForAccount(ctx, cookieID, MessageFilterSkipReply)
	if replyErr != nil || len(replyRules) != 1 || !MatchEnabled("请问验证码在哪里", replyRules) || MatchEnabled("订单已完成", replyRules) {
		t.Fatalf("跳过回复规则=%+v err=%v", replyRules, replyErr)
	}
	// notifyRules、notifyErr 限定只取通知过滤动作。
	notifyRules, notifyErr := store.MessageFilters.EnabledForAccount(ctx, cookieID, MessageFilterSkipNotification)
	if notifyErr != nil || len(notifyRules) != 1 || !MatchEnabled("提示：订单已完成", notifyRules) || MatchEnabled("验证码", notifyRules) {
		t.Fatalf("跳过通知规则=%+v err=%v", notifyRules, notifyErr)
	}
	// err 必须拒绝用不相干用户身份向当前账号写规则。
	if _, err := store.MessageFilters.Save(ctx, ownerID+100, MessageFilterRule{CookieID: cookieID, Keyword: "跨用户", Action: MessageFilterSkipReply, Enabled: true}); err == nil {
		t.Fatal("不允许用其他用户身份创建账号过滤规则")
	}
	// err 必须拒绝未知用途，不能混合两个过滤动作。
	if _, err := store.MessageFilters.EnabledForAccount(ctx, cookieID, MessageFilterAction("bad")); err == nil {
		t.Fatal("不允许未知过滤动作")
	}
	// missing、missingErr 证明缺失商品发送记录按 sql.ErrNoRows 与已保护记录区分。
	_, missingErr := store.ItemFallbacks.GetRecord(ctx, cookieID, "missing-chat", "item")
	if !errors.Is(missingErr, sql.ErrNoRows) {
		t.Fatalf("缺失投递记录错误=%v", missingErr)
	}
}

// TestItemFallbackInterruptedBecomesReviewable 验证进程中断不会重放平台动作，且本地仍能查到待核对进度。
func TestItemFallbackInterruptedBecomesReviewable(t *testing.T) {
	// 仅为本地展开快照设置隔离密钥。
	t.Setenv("XIANYU_DATA_KEY", "fallback-restart-fixture-key")
	// store、cleanup 拥有临时 SQLite，模拟服务中途退出留下的发送中状态。
	store, cleanup := newTestDB(t)
	defer cleanup()
	// userID、accountID 是核对列表使用的实际账号归属。
	userID, accountID := seedAccount(t, store)
	// ctx 限定为本地进度写入和后续恢复，不包含平台 I/O。
	ctx := context.Background()
	// err 写入账本会话外键。
	if err := store.Chats.UpsertSession(ctx, ChatSession{CookieID: accountID, ChatID: "restart-chat", BuyerID: "buyer"}); err != nil {
		t.Fatal(err)
	}
	// err 确保已展开快照对应唯一且仍启用的当前规则。
	if err := store.ItemFallbacks.Upsert(ctx, ItemFallbackRule{CookieID: accountID, ItemID: "item", Enabled: true, ReplyContent: "模板"}); err != nil {
		t.Fatal(err)
	}
	// claimed、err 要求启动前已经取得发送责任。
	if _, claimed, err := store.ItemFallbacks.Claim(ctx, accountID, "restart-chat", "item", 2, "模板", "第一段######第二段"); err != nil || !claimed {
		t.Fatalf("领取=%v err=%v", claimed, err)
	}
	// err 记下已确认首段，进程重启恢复不能把该进度清掉。
	if err := store.ItemFallbacks.MarkSegmentSent(ctx, accountID, "restart-chat", "item", 0); err != nil {
		t.Fatal(err)
	}
	// freshRows 确认不触碰仍可能由另一实例发送的最新检查点。
	freshRows, err := store.ItemFallbacks.ListPendingForUser(ctx, userID, accountID)
	if err != nil || len(freshRows) != 0 {
		t.Fatalf("活动发送不应被提前标为待核对=%+v err=%v", freshRows, err)
	}
	// staleAt 模拟超过有限平台发送预算而中断的最后检查点。
	staleAt := time.Now().Add(-itemFallbackReviewDelay - time.Second)
	// err 只回拨虚构 SQLite 记录，证明过期发送责任无需任何启动写入即可发现。
	if _, err := store.DB.ExecContext(ctx, `UPDATE item_fallback_records SET updated_at=? WHERE cookie_id=? AND chat_id=? AND item_id=?`, staleAt.UTC().Format("2006-01-02 15:04:05"), accountID, "restart-chat", "item"); err != nil {
		t.Fatal(err)
	}
	// rows、err 证明原责任出现在人工核对列表，已确认段仍然保留。
	rows, err := store.ItemFallbacks.ListPendingForUser(ctx, userID, accountID)
	if err != nil || len(rows) != 1 || rows[0].SegmentsSent != 1 || rows[0].Status != "uncertain" {
		t.Fatalf("核对列表=%+v err=%v", rows, err)
	}
	// claimed、err 证明未人工核对前，下一条消息不能抢回已中断的发送责任。
	if _, claimed, err := store.ItemFallbacks.Claim(ctx, accountID, "restart-chat", "item", 2, "模板", "第一段######第二段"); err != nil || claimed {
		t.Fatalf("意外重领=%v err=%v", claimed, err)
	}
}
