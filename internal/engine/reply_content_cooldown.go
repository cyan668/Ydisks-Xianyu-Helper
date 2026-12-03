package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"xianyu-go/internal/db"
	"xianyu-go/internal/xianyu/ws"
)

// replyContentClaimKey 携带单次处理的不可变领取证明；所有进展由数据库保存，不共享可变 Hook 状态。
type replyContentClaimKey struct{}

// claimReplyContent 在生成和商品首次回复前领取会话/入站正文，正文只形成隐私摘要，不写入日志或账本。
func (r *ReplyService) claimReplyContent(ctx context.Context, message ChatMessage) (context.Context, bool, error) {
	if r.store == nil || r.store.Chats == nil || message.ChatID == "" || strings.TrimSpace(message.Text) == "" || message.MessageType == "image" || buyerImageURL(message) != "" {
		return ctx, true, nil
	}
	// digest 为原始入站正文的幂等匹配摘要，不进行大小写或空白归一，避免改变“相同消息”的含义。
	digest := sha256.Sum256([]byte(message.Text))
	// claim、allowed、err 是当前账号/会话/内容的原子领取结果。
	claim, allowed, err := r.store.Chats.ClaimReplyContent(ctx, r.cookieID, message.ChatID, hex.EncodeToString(digest[:]), message.MessageID, time.Now().UnixMilli())
	if err != nil || !allowed || claim.ID == 0 {
		return ctx, allowed, err
	}
	return context.WithValue(ctx, replyContentClaimKey{}, append(replyContentClaims(ctx), claim)), true, nil
}

// replyContentClaims 只保存当前轮次各条原文的领取证明；禁用冷却时为空。
func replyContentClaims(ctx context.Context) []db.ReplyContentClaim {
	// claims 顺序对应本轮放行且受冷却保护的原始消息。
	claims, _ := ctx.Value(replyContentClaimKey{}).([]db.ReplyContentClaim)
	return claims
}

// carryReplyClaims 保留轮次上下文的取消行为，同时携带投递前必须验证的内容领取证明。
func carryReplyClaims(target, source context.Context) context.Context {
	if claims := replyContentClaims(source); len(claims) > 0 { // claims 随本轮生成和提交后的发送传递。
		return context.WithValue(target, replyContentClaimKey{}, claims)
	}
	return target
}

// beginReplyContentDelivery 在外部投递前落盘占用，旧租约即使晚生成了回复也不能开始发送。
func (r *ReplyService) beginReplyContentDelivery(ctx context.Context) error {
	return beginContentDelivery(ctx, r.store)
}

// beginContentDelivery 将普通规则和 Agent 的投递登记到同一个入站内容领取。
func beginContentDelivery(ctx context.Context, store *db.Store) error {
	// claims 是一次合并回复所覆盖的原文，全部领取有效才可启动外部投递。
	claims := replyContentClaims(ctx)
	if len(claims) == 0 {
		return nil
	}
	return store.Chats.BeginReplyContentDeliveries(ctx, claims, time.Now().UnixMilli())
}

// checkReplyContentGeneration 在首次回复之后核验占用，防止未知首次投递仍调用后续 API 或 AI。
func (r *ReplyService) checkReplyContentGeneration(ctx context.Context) error {
	// claim 是参与本次生成的单条买家消息，任一领取失效就停止整轮发送。
	for _, claim := range replyContentClaims(ctx) {
		if err := r.store.Chats.CheckReplyContentClaim(ctx, claim, time.Now().UnixMilli()); err != nil { // err 表明原文已失去领取权或无法核实。
			return err
		}
	}
	return nil
}

// observeReplyContentDelivery 按真实分段确认保存发送时间；未知结果始终隔离，确定未发送不消耗冷却。
func (r *ReplyService) observeReplyContentDelivery(ctx context.Context, sent ReplySendResult, sendErr error) error {
	return observeContentDelivery(ctx, r.store, sent, sendErr)
}

// observeContentDelivery 让每条 Agent 或规则回复共用实际送达收口；没有领取时不要求配置冷却。
func observeContentDelivery(ctx context.Context, store *db.Store, sent ReplySendResult, sendErr error) error {
	// claim 为本次内容领取身份。
	claims := replyContentClaims(ctx)
	if len(claims) == 0 {
		return nil
	}
	// transportErr 兼容传输层显式未知错误，不能把它当作可释放的失败。
	var transportErr *ws.SendError
	// uncertain 为调用方确认事实与底层传输分类的并集。
	uncertain := sent.Uncertain || errors.As(sendErr, &transportErr) && ws.SendResultKind(sendErr) == ws.SendUncertain
	// persistCtx、cancel 只给本地发送结果收口独立五秒窗口，不新增后台任务。
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyRecordPersistTimeout)
	defer cancel()
	// now 是同一投递结果的确认时刻；即使一条写入失败也继续收口其余已发原文。
	now := time.Now().UnixMilli()
	var progressErr error          // progressErr 汇总每条原文的进度写入结果。
	for _, claim := range claims { // claim 对应本次回复覆盖的一条原文。
		progressErr = errors.Join(progressErr, store.Chats.ObserveReplyContentDelivery(persistCtx, claim, sent.TextSent || sent.ImageSent, uncertain, now))
	}
	return progressErr
}

// finishReplyContent 收口整次入站处理，无匹配/未发送释放，崩溃或未知发送不因冷却到期自动解除。
func (r *ReplyService) finishReplyContent(ctx context.Context) error {
	// claim 为当前调用持有的证明，旧调用无法覆盖后来重领。
	claims := replyContentClaims(ctx)
	if len(claims) == 0 {
		return nil
	}
	// persistCtx、cancel 使账号停止或请求取消后仍能完成有界本地收口。
	persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyRecordPersistTimeout)
	defer cancel()
	var finishErr error            // finishErr 收集全部原文的本地收口错误。
	for _, claim := range claims { // claim 只允许更新当前轮次取得的版本。
		finishErr = errors.Join(finishErr, r.store.Chats.FinishReplyContent(persistCtx, claim))
	}
	return finishErr
}
