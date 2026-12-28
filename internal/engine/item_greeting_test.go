package engine

import (
	"context"
	"errors"
	"testing"

	"xianyu-go/internal/db"
	"xianyu-go/internal/xianyu/ws"
)

// TestItemFallbackRunsOnlyAfterLegacyReplyMisses 验证旧商品回复优先级、分段变量替换、一次性保护和过滤动作。
func TestItemFallbackRunsOnlyAfterLegacyReplyMisses(t *testing.T) {
	// testKey 只加密本测试模板展开快照，不使用任何真实账号密钥。
	t.Setenv("XIANYU_DATA_KEY", "item-fallback-engine-test-key")
	// store、cleanup 提供当前用例的迁移后隔离数据库与关闭责任。
	store, cleanup := newReplyStore(t)
	defer cleanup()
	// ctx 用于本次规则写入与回复处理。
	ctx := context.Background()
	// chatIDs 是本用例需要满足发送账本外键的本地会话集合。
	chatIDs := []string{"chat-fallback", "chat-old", "chat-filter"}
	for _, chatID := range chatIDs { // chatID 是本次需要满足数据库外键的测试会话。
		// err 保存会话夹具写入失败，避免测试绕过真实发送账本约束。
		if _, err := store.DB.ExecContext(ctx, `INSERT INTO chat_sessions(cookie_id,chat_id,buyer_id) VALUES(?,?,?)`, "cid", chatID, "buyer"); err != nil {
			t.Fatal(err)
		}
	}
	// err 保存独立兜底模板的数据库写入结果。
	if err := store.ItemFallbacks.Upsert(ctx, db.ItemFallbackRule{CookieID: "cid", ItemID: "item1", Enabled: true, ReplyContent: "你好 {send_user_name}######问题 {send_message}"}); err != nil {
		t.Fatal(err)
	}
	// delivery 记录独立文字段，结果明确为已发送。
	delivery := &recordingReplyDelivery{result: ReplySendResult{TextSent: true}}
	// api、ai 是生成次数会被断言的空响应替身。
	api, ai := &fakeAPIReplier{}, &fakeAIReplier{}
	// service 使用本地数据库、模拟生成器和不访问平台的发送替身。
	service := NewReplyService("cid", store, delivery, api, ai, nil)
	// err 验证兜底成功不会改变正常回复入口的错误语义。
	if err := service.Handle(ctx, chatMsg("问价", "item1", "chat-fallback")); err != nil {
		t.Fatal(err)
	}
	if len(delivery.messages) != 2 || delivery.messages[0].Text != "你好 买家" || delivery.messages[1].Text != "问题 问价" {
		t.Fatalf("商品兜底分段与变量替换=%+v", delivery.messages)
	}
	// err 确认同一会话再次咨询不会造成重复兜底发送。
	if err := service.Handle(ctx, chatMsg("再问", "item1", "chat-fallback")); err != nil || len(delivery.messages) != 2 {
		t.Fatalf("一次性商品会话被重复兜底 sent=%d err=%v", len(delivery.messages), err)
	}
	// err 保存历史商品回复，使下方断言检验新兜底不会抢占旧规则。
	if err := store.ItemReps.Set(ctx, "cid", "item2", "旧商品回复"); err != nil {
		t.Fatal(err)
	}
	// err 保存与旧规则并存的新兜底配置。
	if err := store.ItemFallbacks.Upsert(ctx, db.ItemFallbackRule{CookieID: "cid", ItemID: "item2", Enabled: true, ReplyContent: "新兜底"}); err != nil {
		t.Fatal(err)
	}
	// got 是完整回复优先级解析结果，旧商品回复必须先于新增兜底。
	if got := service.resolve(ctx, chatMsg("任意", "item2", "chat-old")); got == nil || got.Source == "商品兜底" || got.Text != "旧商品回复" {
		t.Fatalf("既有商品回复必须保持优先: %+v", got)
	}
	// err 保存本地跳过自动回复过滤词。
	if _, err := store.MessageFilters.Save(ctx, 1, db.MessageFilterRule{CookieID: "cid", Keyword: "静默", Action: db.MessageFilterSkipReply, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// before 保存本次过滤消息处理前的真实发送次数。
	before := len(delivery.messages)
	// apiCalls、aiCalls 是过滤前的历史生成次数，确保新消息命中后不再增加。
	apiCalls, aiCalls := api.called, ai.called
	// err 确认过滤消息被接收但不进入生成或投递链路。
	if err := service.Handle(ctx, chatMsg("请静默处理", "item2", "chat-filter")); err != nil {
		t.Fatal(err)
	}
	if len(delivery.messages) != before || api.called != apiCalls || ai.called != aiCalls {
		t.Fatalf("过滤后仍触发生成或兜底 sent=%d api=%d ai=%d", len(delivery.messages)-before, api.called, ai.called)
	}
}

// TestItemFallbackResumesExplicitFailureAndLocksUncertainResult 验证明确失败只接续未发送段，未知结果绝不自动重放。
func TestItemFallbackResumesExplicitFailureAndLocksUncertainResult(t *testing.T) {
	// testKey 为本地失败续发账本加密变量展开正文。
	t.Setenv("XIANYU_DATA_KEY", "item-fallback-resume-test-key")
	// store、cleanup 管理失败续发与人工核对共用的本地 SQLite 资源。
	store, cleanup := newReplyStore(t)
	defer cleanup()
	// ctx、chatIDs 建立两个一次性投递状态分别覆盖明确失败和未知结果。
	ctx := context.Background()
	// chatIDs 是分别承载明确失败与结果未知的两个外键会话。
	chatIDs := []string{"chat-resume", "chat-unknown"}
	for _, chatID := range chatIDs { // chatID 标识失败接续或结果未知场景的独立外键会话。
		// err 保存当前隔离会话的写入结果。
		if _, err := store.DB.ExecContext(ctx, `INSERT INTO chat_sessions(cookie_id,chat_id,buyer_id) VALUES(?,?,?)`, "cid", chatID, "buyer"); err != nil {
			t.Fatal(err)
		}
	}
	// err 写入需要按段续发的商品回复模板。
	if err := store.ItemFallbacks.Upsert(ctx, db.ItemFallbackRule{CookieID: "cid", ItemID: "item1", Enabled: true, ReplyContent: "A######B {send_message}"}); err != nil {
		t.Fatal(err)
	}
	// delivery 在第一次发送确认 A 后明确失败 B，下一消息只再次尝试 B。
	delivery := &scriptedFallbackDelivery{results: []fallbackDeliveryResult{{result: ReplySendResult{TextSent: true}}, {err: &ws.SendError{Kind: ws.SendNotSent, Err: errors.New("本地明确失败")}}, {result: ReplySendResult{TextSent: true}}}}
	// service 将显式 not_sent 结果与后续安全续发绑定到同一会话。
	service := NewReplyService("cid", store, delivery, nil, nil, nil)
	// err 确认第二段明确未发送时返回失败，让新入站消息接续。
	if err := service.Handle(ctx, chatMsg("买家原话######保留", "item1", "chat-resume")); err == nil {
		t.Fatal("第二段明确失败应回传错误")
	}
	// err 证明明确失败允许安全继续发送未确认段。
	if err := service.Handle(ctx, chatMsg("再问", "item1", "chat-resume")); err != nil {
		t.Fatal(err)
	}
	if len(delivery.messages) != 3 || delivery.messages[0].Text != "A" || delivery.messages[1].Text != "B 买家原话######保留" || delivery.messages[2].Text != "B 买家原话######保留" {
		t.Fatalf("只应接续未发送段: %+v", delivery.messages)
	}
	// err 建立独立商品规则，用于验证不确定结果被永久隔离。
	if err := store.ItemFallbacks.Upsert(ctx, db.ItemFallbackRule{CookieID: "cid", ItemID: "item2", Enabled: true, ReplyContent: "未知"}); err != nil {
		t.Fatal(err)
	}
	// uncertain 端口代表平台可能已执行但本地没有确定回执。
	uncertain := &recordingReplyDelivery{result: ReplySendResult{Uncertain: true}, err: errors.New("未知结果")}
	// unknownService 单独运行结果未知分支，避免与明确失败账本混合。
	unknownService := NewReplyService("cid", store, uncertain, nil, nil, nil)
	// err 保留真实发送故障供人工核对，同时锁住一次性记录。
	if err := unknownService.Handle(ctx, chatMsg("问", "item2", "chat-unknown")); err == nil {
		t.Fatal("未知发送结果必须回报人工核对状态")
	}
	// err 确认未知责任再次领取时静默跳过而不自动重发。
	if err := unknownService.Handle(ctx, chatMsg("再问", "item2", "chat-unknown")); err != nil {
		t.Fatal(err)
	}
	if len(uncertain.messages) != 1 {
		t.Fatalf("未知结果不得重发: %d", len(uncertain.messages))
	}
}

// fallbackDeliveryResult 保存单段兜底消息的测试确认结果。
type fallbackDeliveryResult struct {
	// result 是聊天应用的明确文字或未知结果标记。
	result ReplySendResult
	// err 是本段发送失败原因。
	err error
}

// scriptedFallbackDelivery 依序回放兜底分段结果并收集实际发送文本。
type scriptedFallbackDelivery struct {
	// results 保存每次文字段调用的预设结果。
	results []fallbackDeliveryResult
	// messages 保存引擎交给聊天应用的独立文字段。
	messages []ReplyMessage
}

// SendReply 记录一次文字段投递并返回对应脚本结果；调用方串行使用该测试替身。
func (d *scriptedFallbackDelivery) SendReply(_ context.Context, message ReplyMessage) (ReplySendResult, error) {
	d.messages = append(d.messages, message)
	// index 按调用顺序选取预设的发送确认结果。
	index := len(d.messages) - 1
	if index >= len(d.results) {
		return ReplySendResult{}, errors.New("测试发送步骤耗尽")
	}
	return d.results[index].result, d.results[index].err
}

// seedGreeting 为测试账号创建覆盖 item1 的商品首次回复规则。
func seedGreeting(t *testing.T, store *db.Store, enabled bool, content string) {
	t.Helper()
	// err 保存 Create 的返回错误，非空时按该分支处理。
	if _, err := store.ItemGreetings.Create(context.Background(), db.ItemGreetingRule{CookieID: "cid", Name: "g", Enabled: enabled, ReplyContent: content, ItemIDs: []string{"item1"}}); err != nil {
		t.Fatal(err)
	}
}

// sentTexts 提取投递端口收到的全部文字，便于断言顺序。
func sentTexts(delivery *recordingReplyDelivery) []string {
	// texts 保存按发送顺序排列的文字。
	texts := make([]string, 0, len(delivery.messages))
	// message 是投递端口记录的一条回复消息。
	for _, message := range delivery.messages {
		texts = append(texts, message.Text)
	}
	return texts
}

// TestItemGreetingSentOncePerChatBeforeNormalReply 首条消息先发首次回复再走关键词；同会话第二条只走关键词。
func TestItemGreetingSentOncePerChatBeforeNormalReply(t *testing.T) {
	// store、cleanup 是迁移后的隔离测试数据库聚合和资源释放函数。
	store, cleanup := newReplyStore(t)
	defer cleanup()
	// ctx 是本用例共用的请求上下文。
	ctx := context.Background()
	seedGreeting(t, store, true, "欢迎咨询 {item_id}")
	store.DB.ExecContext(ctx, `INSERT INTO keywords (cookie_id,keyword,reply,type) VALUES ('cid','在吗','在的','text')`)
	// delivery 记录发送顺序；result 表示文字已确认。
	delivery := &recordingReplyDelivery{result: ReplySendResult{TextSent: true}}
	// service 是被测的服务实例，绑定本用例的测试依赖。
	service := NewReplyService("cid", store, delivery, nil, nil, nil)

	// err 保存 Handle 的返回错误，非空时按该分支处理。
	if err := service.Handle(ctx, chatMsg("在吗", "item1", "chat1")); err != nil {
		t.Fatal(err)
	}
	// err 保存 Handle 的返回错误，非空时按该分支处理。
	if err := service.Handle(ctx, chatMsg("在吗", "item1", "chat1")); err != nil {
		t.Fatal(err)
	}
	// want 是期望的发送序列：首次回复、关键词、关键词。
	got := sentTexts(delivery)
	if len(got) != 3 || got[0] != "欢迎咨询 item1" || got[1] != "在的" || got[2] != "在的" {
		t.Fatalf("发送序列异常: %v", got)
	}
	// 另一个会话再次触发。
	if err := service.Handle(ctx, chatMsg("在吗", "item1", "chat2")); err != nil {
		t.Fatal(err)
	}
	// got 保存 sentTexts 的返回值。
	if got := sentTexts(delivery); len(got) != 5 || got[3] != "欢迎咨询 item1" {
		t.Fatalf("新会话应再次触发首次回复: %v", got)
	}
}

// TestItemGreetingSkippedWhenNotApplicable 停用规则、其他商品、无 ItemID 或无 ChatID 都不触发。
func TestItemGreetingSkippedWhenNotApplicable(t *testing.T) {
	// store、cleanup 是迁移后的隔离测试数据库聚合和资源释放函数。
	store, cleanup := newReplyStore(t)
	defer cleanup()
	// ctx 是本用例共用的请求上下文。
	ctx := context.Background()
	seedGreeting(t, store, false, "不应发送")
	// delivery 是记录或模拟消息投递结果的端口替身。
	delivery := &recordingReplyDelivery{result: ReplySendResult{TextSent: true}}
	// service 是被测的服务实例，绑定本用例的测试依赖。
	service := NewReplyService("cid", store, delivery, nil, nil, nil)
	// m 是当前待处理的买家消息。
	for _, m := range []ChatMessage{chatMsg("hi", "item1", "c"), chatMsg("hi", "other", "c"), chatMsg("hi", "", "c"), chatMsg("hi", "item1", "")} {
		// err 保存 Handle 的返回错误，非空时按该分支处理。
		if err := service.Handle(ctx, m); err != nil {
			t.Fatal(err)
		}
	}
	if len(delivery.messages) != 0 {
		t.Fatalf("不应发送: %v", sentTexts(delivery))
	}
	// 启用后无 ChatID 仍不触发（无法去重）。
	store.DB.ExecContext(ctx, `UPDATE item_greeting_rules SET enabled=1`)
	// err 保存 Handle 的返回错误，非空时按该分支处理。
	if err := service.Handle(ctx, chatMsg("hi", "item1", "")); err != nil || len(delivery.messages) != 0 {
		t.Fatalf("无 ChatID 不应触发 err=%v msgs=%d", err, len(delivery.messages))
	}
}

// TestItemGreetingFailureDoesNotBlockNormalReply 首次回复确定失败后关键词回复照常发送，且下次仍可重试。
func TestItemGreetingFailureDoesNotBlockNormalReply(t *testing.T) {
	// store、cleanup 是迁移后的隔离测试数据库聚合和资源释放函数。
	store, cleanup := newReplyStore(t)
	defer cleanup()
	// ctx 是本用例共用的请求上下文。
	ctx := context.Background()
	seedGreeting(t, store, true, "欢迎")
	store.DB.ExecContext(ctx, `INSERT INTO keywords (cookie_id,keyword,reply,type) VALUES ('cid','在吗','在的','text')`)
	// failing 让第一次投递失败（首次回复），之后成功。
	delivery := &failFirstDelivery{}
	// service 是被测的服务实例，绑定本用例的测试依赖。
	service := NewReplyService("cid", store, delivery, nil, nil, nil)
	// err 保存 Handle 的返回错误，非空时按该分支处理。
	if err := service.Handle(ctx, chatMsg("在吗", "item1", "chat1")); err != nil {
		t.Fatalf("普通回复应成功: %v", err)
	}
	if len(delivery.texts) != 2 || delivery.texts[1] != "在的" {
		t.Fatalf("关键词回复应继续发送: %v", delivery.texts)
	}
	// 确定失败记录为 failed，下一条消息可重试首次回复。
	if err := service.Handle(ctx, chatMsg("在吗", "item1", "chat1")); err != nil {
		t.Fatal(err)
	}
	if len(delivery.texts) != 4 || delivery.texts[2] != "欢迎" {
		t.Fatalf("失败后应可重试首次回复: %v", delivery.texts)
	}
}

// failFirstDelivery 第一次发送返回确定失败，其余成功，并记录每次尝试的文字。
type failFirstDelivery struct {
	// texts 保存每次发送尝试的文字。
	texts []string
}

// SendReply 第一次尝试返回错误，之后确认文字送达。
func (d *failFirstDelivery) SendReply(_ context.Context, message ReplyMessage) (ReplySendResult, error) {
	d.texts = append(d.texts, message.Text)
	if len(d.texts) == 1 {
		return ReplySendResult{}, errors.New("发送失败")
	}
	return ReplySendResult{TextSent: true}, nil
}

// TestItemGreetingUncertainResultNeverResent 结果不确定时隔离记录，后续消息不再重发首次回复。
func TestItemGreetingUncertainResultNeverResent(t *testing.T) {
	// store、cleanup 是迁移后的隔离测试数据库聚合和资源释放函数。
	store, cleanup := newReplyStore(t)
	defer cleanup()
	// ctx 是本用例共用的请求上下文。
	ctx := context.Background()
	seedGreeting(t, store, true, "欢迎")
	// delivery 是记录或模拟消息投递结果的端口替身。
	delivery := &recordingReplyDelivery{result: ReplySendResult{Uncertain: true}, err: errors.New("超时")}
	// service 是被测的服务实例，绑定本用例的测试依赖。
	service := NewReplyService("cid", store, delivery, nil, nil, nil)
	// i 是当前循环序号。
	for i := 0; i < 2; i++ {
		// err 保存 Handle 的返回错误，非空时按该分支处理。
		if err := service.Handle(ctx, chatMsg("hi", "item1", "chat1")); err != nil {
			t.Fatal(err)
		}
	}
	if len(delivery.messages) != 1 {
		t.Fatalf("不确定结果不得重发: %d", len(delivery.messages))
	}
}

// TestDefaultReplyOnceYieldsToItemGreeting 已触发商品首次回复的会话不再发送账号级仅一次默认回复；非仅一次的默认回复不受影响。
func TestDefaultReplyOnceYieldsToItemGreeting(t *testing.T) {
	// store、cleanup 是迁移后的隔离测试数据库聚合和资源释放函数。
	store, cleanup := newReplyStore(t)
	defer cleanup()
	// ctx 是本用例共用的请求上下文。
	ctx := context.Background()
	seedGreeting(t, store, true, "商品欢迎")
	store.DB.ExecContext(ctx, `INSERT INTO default_replies (cookie_id,enabled,reply_content,reply_once) VALUES ('cid',1,'账号默认',1)`)
	// delivery 是记录或模拟消息投递结果的端口替身。
	delivery := &recordingReplyDelivery{result: ReplySendResult{TextSent: true}}
	// service 是被测的服务实例，绑定本用例的测试依赖。
	service := NewReplyService("cid", store, delivery, nil, nil, nil)
	// err 保存 Handle 的返回错误，非空时按该分支处理。
	if err := service.Handle(ctx, chatMsg("随便", "item1", "chat1")); err != nil {
		t.Fatal(err)
	}
	// got 保存 sentTexts 的返回值。
	if got := sentTexts(delivery); len(got) != 1 || got[0] != "商品欢迎" {
		t.Fatalf("商品级应覆盖账号级: %v", got)
	}
	// 其他商品的会话没有首次回复记录，账号默认回复照常发送。
	if err := service.Handle(ctx, chatMsg("随便", "other", "chat2")); err != nil {
		t.Fatal(err)
	}
	// got 保存 sentTexts 的返回值。
	if got := sentTexts(delivery); len(got) != 2 || got[1] != "账号默认" {
		t.Fatalf("无首次回复记录时默认回复应发送: %v", got)
	}
	// 非仅一次的默认回复在已触发首次回复的会话中仍然发送。
	store.DB.ExecContext(ctx, `UPDATE default_replies SET reply_once=0`)
	// err 保存 Handle 的返回错误，非空时按该分支处理。
	if err := service.Handle(ctx, chatMsg("再问", "item1", "chat1")); err != nil {
		t.Fatal(err)
	}
	// got 保存 sentTexts 的返回值。
	if got := sentTexts(delivery); len(got) != 3 || got[2] != "账号默认" {
		t.Fatalf("非仅一次默认回复不应被覆盖: %v", got)
	}
}
