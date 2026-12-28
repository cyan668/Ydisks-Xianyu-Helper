package engine

import (
	"context"
	"testing"
	"time"

	"xianyu-go/internal/db"
)

// TestAgentReplySharesCooldownAndStopsOnTakeover 使用真实 HTTP Agent 替身验证同文冷却及轮询中的持久化接管。
func TestAgentReplySharesCooldownAndStopsOnTakeover(t *testing.T) {
	// f 逐轮返回已接手响应；第二种正文会进入轮询阶段。
	f := newAgentFixture(t,
		scriptedResponse{body: `{"handled":true,"replies":[{"text":"第一条"}]}`},
		scriptedResponse{body: `{"handled":true,"working":true,"replies":[{"text":"先确认"}]}`},
		scriptedResponse{body: `{"handled":true,"replies":[{"text":"不应接着发送"}]}`})
	// ctx 只控制本地测试 Agent、数据库和记录型投递器。
	ctx := context.Background()
	// err 通过生产存储建立冷却和接管共同使用的会话。
	if err := f.store.Chats.UpsertSession(ctx, db.ChatSession{CookieID: "cid", ChatID: "chat-1", BuyerID: "buyer"}); err != nil {
		t.Fatal(err)
	}
	// err 启用实际的内容领取账本，而非在 Agent 替身伪造冷却。
	if err := f.store.Chats.SetSameContentCooldownSeconds(ctx, "cid", 3600); err != nil {
		t.Fatal(err)
	}
	// err 让后续测试人工事件产生持久化全链暂停。
	if err := f.store.Chats.SetManualReplyPauseMinutes(ctx, "cid", 10); err != nil {
		t.Fatal(err)
	}
	// service 共享一个投递端口与同内容领取，验证 Agent 自行投递不会绕过保护。
	service := newReplyService("cid", f.store, f.delivery, f.replier, nil, nil)
	// first 标识一条正常买家消息，下一条的相同正文只能命中冷却。
	first := chatMsg("什么时候发货", "", "chat-1")
	// err 表示 Agent 首轮生成和投递失败。
	if err := service.Handle(ctx, first); err != nil {
		t.Fatal(err)
	}
	first.MessageID = "second-id"
	// err 表示重复正文经过冷却门禁后的处理结果。
	if err := service.Handle(ctx, first); err != nil {
		t.Fatal(err)
	}
	if f.delivery.count() != 1 || len(f.agent.seen()) != 1 {
		t.Fatal("Agent 的真实回复必须启动冷却；同文不能再次请求 Agent")
	}
	f.replier.pollSleep = func(_ context.Context, _ time.Duration) error { // 在轮询等待点模拟人工接管，不等待真实时钟。
		// now 是本次人工介入的接纳和实际发送时间，以毫秒保存。
		now := time.Now().UnixMilli()
		return f.store.Chats.RecordManualReply(ctx, "cid", "chat-1", "operator-took-over", now, now)
	}
	// err 表示轮询等待期间接管后，已确认首条回复的正常收口错误。
	if err := service.Handle(ctx, chatMsg("另一个问题", "", "chat-1")); err != nil {
		t.Fatal(err)
	}
	if f.delivery.count() != 2 || len(f.agent.seen()) != 2 {
		t.Fatal("人工接管后不得继续轮询或向买家发 Agent 回复")
	}
}
