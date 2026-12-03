package engine

import (
	"context"
	"strconv"
	"testing"
	"time"

	"xianyu-go/internal/db"
)

// TestDispatcherFiltersAndCoolsOriginalMessages 验证实际入站链逐条保存，仅合并未被过滤或冷却的正文。
func TestDispatcherFiltersAndCoolsOriginalMessages(t *testing.T) {
	// ai 记录送入生成服务的文字和每次实际参与合并的原文数。
	ai := &batchRecordingAI{}
	// dispatcher、delivery、observer、cleanup 分别验证合并、发送、逐条记录及任务清理。
	dispatcher, delivery, observer, cleanup := newMergeFixture(t, ai)
	defer cleanup()
	// ctx、store 仅用于此测试的隔离数据库，无真实账号。
	ctx, store := context.Background(), dispatcher.reply.store
	// err 保障每条入站消息都可关联到其买家会话。
	if err := store.Chats.UpsertSession(ctx, db.ChatSession{CookieID: "cid", ChatID: "merge-chat", BuyerID: "buyer"}); err != nil {
		t.Fatal(err)
	}
	// err 启用该账号一小时的相同内容冷却。
	if err := store.Chats.SetSameContentCooldownSeconds(ctx, "cid", 3600); err != nil {
		t.Fatal(err)
	}
	// err 保存用于测试的逐条回复过滤规则。
	if _, err := store.MessageFilters.Save(ctx, 1, db.MessageFilterRule{CookieID: "cid", Keyword: "静默", Action: db.MessageFilterSkipReply, Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// seq 为每条新入站消息生成独立标识，使同文测试真正跨消息生效。
	seq := 0
	// batch 使用生产接收与超时回调，同步触发最后一个计时器以免依赖墙上时钟。
	batch := func(texts ...string) {
		t.Helper()
		for _, text := range texts { // text 是一条独立的买家原话。
			seq++
			// message 保留每条原文的空白，使代码无法用合并文字代替原文匹配。
			message := buyerMsg(text)
			message.MessageID = strconv.Itoa(seq)
			dispatcher.receiveChat(ctx, message)
		}
		dispatcher.debounceMu.Lock()
		// entry 是本轮最后一次收消息登记的有效计时器。
		entry := dispatcher.debounceTimers["merge-chat"]
		entry.timer.Stop()
		dispatcher.debounceMu.Unlock()
		dispatcher.fireDebounced("merge-chat", entry.deadline)
	}
	batch("请静默", "问题 ", "怎么安装", "静默")
	batch("怎么安装", "问题 ")
	batch("问题")
	if ai.calls() != 2 || delivery.count() != 2 || ai.seen[0] != "问题\n怎么安装" || ai.parts[0] != 2 || ai.seen[1] != "问题" {
		t.Fatalf("生成=%q 原文条数=%v 发送=%d", ai.seen, ai.parts, delivery.count())
	}
	if len(observer.chats) != 7 {
		t.Fatalf("聊天入口应收到全部七条原文，实际 %d", len(observer.chats))
	}
}

// TestAgentBatchCommitsCooldownForEveryInput 覆盖 Agent 使用轮次上下文自行发送后，每条原文都开始冷却。
func TestAgentBatchCommitsCooldownForEveryInput(t *testing.T) {
	// f 只有一个可成功投递的本地响应，任何多余的 Agent 请求都可观测。
	f := newAgentFixture(t, scriptedResponse{body: `{"handled":true,"replies":[{"text":"一起答复"}]}`})
	// ctx 管理本测试的隔离服务和数据库。
	ctx := context.Background()
	// err 为重复买家会话建立真实数据库记录。
	if err := f.store.Chats.UpsertSession(ctx, db.ChatSession{CookieID: "cid", ChatID: "chat-1", BuyerID: "buyer"}); err != nil {
		t.Fatal(err)
	}
	// err 设置该账号的实际内容冷却时长。
	if err := f.store.Chats.SetSameContentCooldownSeconds(ctx, "cid", 3600); err != nil {
		t.Fatal(err)
	}
	// service 负责真实的轮次提交和领取收口。
	service := NewReplyService("cid", f.store, f.delivery, f.replier, nil, nil)
	// parts 按三次独立轮次输入，两次重复消息均不得再次调用 Agent。
	for _, parts := range [][]string{{"如何安装", "还要多久"}, {"如何安装"}, {"还要多久"}} {
		for _, text := range parts { // text 是该轮的一条独立正文。
			service.enqueueIncoming(chatMsg(text, "", "chat-1"))
		}
		// err 验证批次处理与真实回复链保持一致。
		if err := service.HandleBatch(ctx, "chat-1"); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.agent.seen()) != 1 || f.delivery.count() != 1 {
		t.Fatalf("Agent 请求=%d，发送=%d", len(f.agent.seen()), f.delivery.count())
	}
}

// TestReplyBatchAfterManualResume 验证重启后仍遵守接管，运行中恢复后仅把新的买家消息发给 AI。
func TestReplyBatchAfterManualResume(t *testing.T) {
	// f 提供官方账号配置和四个独立会话，本测试只使用第一个。
	f := newManualTakeoverFixture(t, 10, db.ManualTakeoverScopeAI)
	f.pause(t, "chat-1")
	// ctx、ai 和 service 表示同一数据库上的新运行实例，人工接管不依赖旧进程的计时器。
	ctx, ai := context.Background(), &batchRecordingAI{}
	// service 模拟服务重启后的新回复链实例。
	service := NewReplyService("cid", f.store, f.delivery, nil, ai, nil)
	// err 检查暂停生效时生成次数保持为零。
	if err := service.Handle(ctx, chatMsg("接管中", "", "chat-1")); err != nil || ai.calls() != 0 {
		t.Fatalf("重建服务后应继续暂停: %v", err)
	}
	// 恢复操作发生在仍保存外端回显记录的运行实例上，验证内存记录不会覆盖数据库中的恢复结果。
	// markedAt 和跟踪器时钟对齐到本轮实际接纳时间，避免旧测试日期掩盖时序错误。
	markedAt := time.Now()
	f.tracker.now = func() time.Time { return markedAt }
	f.tracker.markManual("chat-1", markedAt)
	service = f.service
	service.ai = ai
	// version 是当前聊天页面要恢复的接管快照，过时版本不能放行。
	_, version, err := f.store.Chats.ConversationReplyState(ctx, "cid", "chat-1")
	if err != nil {
		t.Fatal(err)
	}
	// err 表示基于当前会话版本恢复暂停的本地结果。
	if err := f.store.Chats.ResumeReply(ctx, "cid", "chat-1", version); err != nil {
		t.Fatal(err)
	}
	// before、after 分别在人工接管之前和恢复之后接纳，模拟等待轮次跨过这个边界。
	before, after := chatMsg("接管前的旧问题", "", "chat-1"), chatMsg("恢复后的新问题", "", "chat-1")
	before.ObservedAt, after.ObservedAt = markedAt.Add(-time.Second).UnixMilli(), markedAt.Add(time.Millisecond).UnixMilli()
	service.enqueueIncoming(before)
	service.enqueueIncoming(after)
	// err 验证恢复后仅处理合法的新消息。
	if err := service.HandleBatch(ctx, "chat-1"); err != nil {
		t.Fatal(err)
	}
	if ai.calls() != 1 || ai.seen[0] != after.Text || len(f.delivery.messages) != 1 {
		t.Fatalf("恢复后生成输入=%q，发送条数=%d", ai.seen, len(f.delivery.messages))
	}
}
