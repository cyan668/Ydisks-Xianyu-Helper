package engine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"xianyu-go/internal/db"
	"xianyu-go/internal/xianyu/ws"
)

// fallbackSnapshotPrefix 区分显式段数组与旧稿按分隔符拼接的展开正文。
const fallbackSnapshotPrefix = "segments:v1:"

// deliverItemFallback 在持久化领取后逐段发送，并在每段确认后立刻保存检查点；未知结果保持人工核对。
func (r *ReplyService) deliverItemFallback(ctx context.Context, message ChatMessage, reply *ReplyResult) error {
	if r.store == nil || r.store.ItemFallbacks == nil || r.delivery == nil || message.ChatID == "" || message.ItemID == "" {
		return errors.New("商品兜底回复依赖未初始化")
	}
	// snapshot、err 冻结展开后的段数组，买家原话中的分隔符不能改变段边界。
	snapshot, err := json.Marshal(reply.FallbackSegments)
	if err != nil {
		return err
	}
	// record、claimed、err 原子领取首次发送或原会话的同模板续发。
	record, claimed, err := r.store.ItemFallbacks.Claim(ctx, r.cookieID, message.ChatID, message.ItemID, len(reply.FallbackSegments), reply.RuleSnapshot, fallbackSnapshotPrefix+string(snapshot))
	if err != nil {
		return err
	}
	if !claimed {
		return nil
	}
	// fallbackSegments 使用账本冻结正文而不是刚加载的规则，确保续发内容版本一致。
	fallbackSegments := reply.FallbackSegments
	if record.SegmentsSent > 0 {
		fallbackSegments, err = decodeFallbackSnapshot(record)
		if err != nil {
			return errors.Join(err, r.store.ItemFallbacks.MarkUncertain(ctx, r.cookieID, message.ChatID, message.ItemID))
		}
	}
	// index 表示待发送分段在固定回复快照中的零基序号。
	for index := record.SegmentsSent; index < len(fallbackSegments); index++ {
		// gate、gateErr 让每段都遵守最新接管范围；失败此时还未尝试向买家发送。
		gate, gateErr := readReplyGateWithTracker(ctx, r.store, r.manualTakeover, r.cookieID, message.ChatID, message.ObservedAt)
		if gateErr != nil || gate.skipAll() {
			return errors.Join(gateErr, ErrReplyTakeover, r.store.ItemFallbacks.MarkFailed(ctx, r.cookieID, message.ChatID, message.ItemID))
		}
		// claimErr 在每段发送前登记内容冷却检查点，不能让崩溃后的同文请求重放。
		if claimErr := r.beginReplyContentDelivery(ctx); claimErr != nil {
			return errors.Join(claimErr, r.store.ItemFallbacks.MarkFailed(ctx, r.cookieID, message.ChatID, message.ItemID))
		}
		// sent、sendErr 是当前文字段的完整聊天应用确认结果。
		sent, sendErr := r.delivery.SendReply(ctx, ReplyMessage{
			ObservedAt: message.ObservedAt, AccountID: r.cookieID, ChatID: message.ChatID,
			ToUserID: message.SenderUserID, Text: fallbackSegments[index],
		})
		// 未明确未发送的错误视为未知，即使发送端没有主动设置 Uncertain。
		sent.Uncertain = sent.Uncertain || sendErr != nil && !errors.Is(sendErr, ErrReplyTakeover) && !replySendDefinitelyNotSent(sendErr)
		// progressErr 为发送成功或未知结果的冷却持久化故障，不允许自动重发。
		progressErr := r.observeReplyContentDelivery(ctx, sent, sendErr)
		if progressErr != nil {
			return errors.Join(progressErr, sendErr, r.store.ItemFallbacks.MarkUncertain(ctx, r.cookieID, message.ChatID, message.ItemID))
		}
		if sent.Uncertain {
			// persistCtx 允许取消上下文后仍有界地保留未知外部结果。
			persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyRecordPersistTimeout)
			// markErr 保存未知外部发送结果的隔离写入状态。
			markErr := r.store.ItemFallbacks.MarkUncertain(persistCtx, r.cookieID, message.ChatID, message.ItemID)
			cancel()
			return errors.Join(sendErr, markErr, errors.New("商品兜底发送结果未知，需人工核对"))
		}
		if errors.Is(sendErr, ErrReplyTakeover) {
			// persistCtx 将人工接管前尚未开始的平台动作明确标记为未发送，后续会话允许接续剩余段。
			persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyRecordPersistTimeout)
			// markErr 保存接管竞争下尚未开始发送的段落。
			markErr := r.store.ItemFallbacks.MarkFailed(persistCtx, r.cookieID, message.ChatID, message.ItemID)
			cancel()
			return errors.Join(sendErr, markErr)
		}
		if sendErr != nil || !sent.TextSent {
			// 明确未发送允许下一条买家消息重新领取；已经成功的前段不应被再发。
			persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyRecordPersistTimeout)
			// markErr 保存平台明确未接收文字段的可续发状态。
			markErr := r.store.ItemFallbacks.MarkFailed(persistCtx, r.cookieID, message.ChatID, message.ItemID)
			cancel()
			return errors.Join(sendErr, markErr, errors.New("商品兜底回复文字段未得到发送确认"))
		}
		// err 表示本段平台确认后推进本地连续进度失败。
		if err := r.store.ItemFallbacks.MarkSegmentSent(ctx, r.cookieID, message.ChatID, message.ItemID, index); err != nil {
			// segmentMarkErr 是平台确认成功后本地检查点失败，必须转人工核对而非重放该段。
			persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyRecordPersistTimeout)
			// uncertainErr 保存本地检查点故障后的人工核对保护结果。
			uncertainErr := r.store.ItemFallbacks.MarkUncertain(persistCtx, r.cookieID, message.ChatID, message.ItemID)
			cancel()
			return errors.Join(err, uncertainErr)
		}
	}
	return r.store.ItemFallbacks.MarkFinished(ctx, r.cookieID, message.ChatID, message.ItemID, len(fallbackSegments))
}

// decodeFallbackSnapshot 以历史确认段数验证旧快照和新段数组；不一致时禁止猜测分段边界。
func decodeFallbackSnapshot(record db.ItemFallbackRecord) ([]string, error) {
	// segments 只在投递过程中解密使用，不输出到日志和管理 API。
	var segments []string
	// raw、versioned 分别是段数组的正文和格式标记结果。
	if raw, versioned := strings.CutPrefix(record.ContentSnapshot, fallbackSnapshotPrefix); versioned {
		// err 表示账本的段结构已无法可靠解析，必须核对实际聊天结果。
		if err := json.Unmarshal([]byte(raw), &segments); err != nil {
			return nil, errors.New("商品兜底快照段结构不可读")
		}
	} else {
		segments = strings.Split(record.ContentSnapshot, "######")
	}
	if len(segments) != record.SegmentCount || record.SegmentsSent > len(segments) {
		return nil, errors.New("商品兜底快照段数与已确认进度不一致")
	}
	return segments, nil
}

// replySendDefinitelyNotSent 识别本地验证或平台明确拒绝的结果；未知传输错误不会被误分类。
func replySendDefinitelyNotSent(err error) bool {
	if err == nil || errors.Is(err, ErrReplyTakeover) {
		return false
	}
	// sendErr 只接收聊天传输层携带的可判定发送阶段结果。
	var sendErr *ws.SendError
	return errors.As(err, &sendErr) && ws.SendResultKind(err) == ws.SendNotSent
}

// itemFallback 在固定的商品兜底优先级读取规则，模板分段后才展开买家与商品变量。
func (r *ReplyService) itemFallback(ctx context.Context, m ChatMessage) *ReplyResult {
	if m.ItemID == "" || m.ChatID == "" || r.store == nil || r.store.ItemFallbacks == nil {
		return nil
	}
	// rule、err 保存账号内该商品的兜底配置；未知本地状态 fail-closed。
	rule, err := r.store.ItemFallbacks.Get(ctx, r.cookieID, m.ItemID)
	if errors.Is(err, db.ErrNotFound) {
		return nil
	}
	if err != nil {
		r.logger.ErrorContext(ctx, "读取商品兜底回复规则失败", "err", err)
		return &ReplyResult{Skip: true, Source: "商品兜底"}
	}
	if !rule.Enabled {
		return nil
	}
	// segments 的边界来自卖家模板；买家内容不会产生额外发送段。
	segments := splitFallbackReply(rule.ReplyContent)
	// index、segment 表示实际发送的第几段及其尚未展开的模板内容。
	for index, segment := range segments {
		segments[index] = formatReplyWithItem(segment, m)
	}
	if len(segments) == 0 {
		return nil
	}
	return &ReplyResult{Source: "商品兜底", ItemFallback: true, RuleSnapshot: rule.ReplyContent, FallbackSegments: segments}
}

// splitFallbackReply 按六井号分隔模板，忽略连续或首尾空段。
func splitFallbackReply(content string) []string {
	// segments 是按原始顺序切开的模板文本候选段。
	segments := strings.Split(content, "######")
	// result 只保留去空白后仍有正文的独立聊天消息。
	result := make([]string, 0, len(segments))
	// segment 是模板中当前一段待发送正文。
	for _, segment := range segments {
		// normalized 是移除模板边界空格后的消息正文。
		if normalized := strings.TrimSpace(segment); normalized != "" {
			result = append(result, normalized)
		}
	}
	return result
}
