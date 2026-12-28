package engine

import (
	"context"
	"time"

	"xianyu-go/internal/db"
)

// prepareReplyInputs 在原始消息上应用过滤、接管与同文冷却，再合并可回复的内容。
// 返回的上下文包含已经取得的全部领取，准备中途失败时也由 Handle 收口。
func (r *ReplyService) prepareReplyInputs(ctx context.Context, message ChatMessage) (ChatMessage, context.Context, bool, error) {
	// parts 是本轮真实买家输入，直接调用的单条消息保留原文及全部元数据。
	parts := message.Parts
	if len(parts) == 0 {
		parts = []ChatMessage{message}
	}
	// rules 在一次回复轮次内共享，只读取当前账号的跳过回复规则。
	var rules []db.MessageFilterRule
	if r.store != nil && r.store.MessageFilters != nil {
		// err 表示过滤规则读取失败，此时不能放行发送。
		var err error
		rules, err = r.store.MessageFilters.EnabledForAccount(ctx, r.cookieID, db.MessageFilterSkipReply)
		if err != nil {
			return message, ctx, false, err
		}
	}
	// eligible 保留最近一次人工接管边界之后仍可处理的原文，不改变已入库聊天。
	eligible := make([]ChatMessage, 0, len(parts))
	// fixedOnly 标记上一条原文是否只能匹配固定规则，跨过人工接管边界时重新组成一批。
	var fixedOnly bool
	for _, part := range parts { // part 携带独立的平台消息标识、原文和接纳时刻。
		if part.MessageType != "system" && db.MatchEnabled(part.Text, rules) {
			continue
		}
		if part.ObservedAt <= 0 {
			part.ObservedAt = time.Now().UnixMilli()
		}
		// gate、err 把人工介入与这条原文比较，旧消息不能借用新消息的时间进入生成。
		gate, err := readReplyGateWithTracker(ctx, r.store, r.manualTakeover, r.cookieID, part.ChatID, part.ObservedAt)
		if err != nil {
			return message, ctx, false, err
		}
		if gate.skipAll() {
			if rule := r.keywordReply(ctx, part); rule != nil && rule.NotifyManual { // rule 允许暂停期间继续呼叫人工。
				r.requestManualReply(ctx, part, ManualTriggerKeyword)
			}
			continue
		}
		if len(eligible) > 0 && fixedOnly != gate.skipGenerative() {
			eligible = eligible[:0]
		}
		fixedOnly = gate.skipGenerative()
		eligible = append(eligible, part)
	}
	// kept 复用这次创建的切片，只将领取成功或无需冷却的原文发给规则或模型。
	kept := eligible[:0]
	for _, part := range eligible { // part 的原始空白和大小写参与匹配。
		// next、allowed、err 记录是否取得这一条的回复权，其他已成功领取的原文继续保留。
		next, allowed, err := r.claimReplyContent(ctx, part)
		if err != nil {
			return message, ctx, false, err
		}
		ctx = next
		if allowed {
			kept = append(kept, part)
		}
	}
	if len(kept) == 0 {
		return message, ctx, false, nil
	}
	if len(message.Parts) == 0 {
		return kept[0], ctx, true, nil
	}
	return mergeChatMessages(kept, message.Turn), ctx, true, nil
}
