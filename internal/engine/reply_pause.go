package engine

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"xianyu-go/internal/db"
)

// ErrReplyTakeover 表示发送前发生人工接管，调用方跳过自动回复而非报告发送成功或不确定。
var ErrReplyTakeover = errors.New("人工接管已阻止本次自动回复")

// readReplyGate 在生成及发送前读取持久化的会话保护；读取故障不能放行自动客服。
func readReplyGate(ctx context.Context, store *db.Store, accountID, chatID string, observedAt int64) (manualTakeoverGate, error) {
	if store == nil || store.Chats == nil || chatID == "" {
		return manualTakeoverGate{}, nil
	}
	// blocked、all、err 读取同一快照中的会话接管水位与账号设置范围。
	blocked, all, err := store.Chats.AutomaticReplyGate(ctx, accountID, chatID, observedAt)
	return manualTakeoverGate{paused: blocked, scopeAll: all}, err
}

// readReplyGateWithTracker 以数据库决定暂停窗口，并用实时人工标记拦住人工发送前已接纳的消息。
// 内存标记可覆盖接管尚未落库的短暂间隔，手动恢复后到达的新消息只遵守持久化状态。
func readReplyGateWithTracker(ctx context.Context, store *db.Store, tracker *manualTakeoverTracker, accountID, chatID string, observedAt int64) (manualTakeoverGate, error) {
	// gate、err 保存数据库事务读取的持久化暂停状态及其错误。
	gate, err := readReplyGate(ctx, store, accountID, chatID, observedAt)
	if err != nil || gate.paused || tracker == nil || store == nil || store.Cookies == nil || observedAt <= 0 {
		return gate, err
	}
	// markedAt、found 标识最近一次实时人工发送；该标记只补充发生在它之前的买家消息。
	markedAt, found := tracker.manualSince(chatID)
	if !found || markedAt.UnixMilli() < observedAt {
		return gate, nil
	}
	// setting、settingErr 确定尚未落库的人工发送适用的账号暂停范围。
	setting, settingErr := store.Cookies.GetManualTakeoverSetting(ctx, accountID)
	if settingErr != nil || setting.Minutes <= 0 || tracker.now().Sub(markedAt) >= time.Duration(setting.Minutes)*time.Minute {
		return gate, settingErr
	}
	return manualTakeoverGate{paused: true, scopeAll: setting.Scope == db.ManualTakeoverScopeAll}, nil
}

const (
	// ManualTriggerKeyword 表示“请求人工客服”由关键词规则触发。
	ManualTriggerKeyword = "keyword"
	// ManualTriggerAI 表示“请求人工客服”由 AI 回复自行判断触发。
	ManualTriggerAI = "ai"
)

// ChatManualRequest 是关键词或 AI 请求人工介入时交给业务层的通知摘要。
type ChatManualRequest struct {
	// AccountID 是收到消息的卖家账号标识。
	AccountID string
	// ChatID 是平台会话标识。
	ChatID string
	// BuyerID 是买家平台用户标识。
	BuyerID string
	// BuyerName 是买家昵称，可能为空。
	BuyerName string
	// ItemID 是会话关联的商品标识，可能为空。
	ItemID string
	// Text 是买家原话，用于让人工客服判断紧急程度；不含任何凭证。
	Text string
	// Trigger 区分关键词与 AI 转人工，供通知端选择标题。
	Trigger string
}

// chatManualRequestHandler 是业务处理器可选实现的“请求人工客服”通知端口；实现方负责通知渠道选择和失败降级。
type chatManualRequestHandler interface {
	RequestManualReply(ctx context.Context, request ChatManualRequest) error
}

// manualTakeoverGate 是一次回复处理读取到的人工介入暂停状态。
type manualTakeoverGate struct {
	// paused 表示会话当前处于人工介入暂停窗口内。
	paused bool
	// scopeAll 表示暂停范围为全部自动回复；false 时只暂停 Agent 与 AI。
	scopeAll bool
}

// skipAll 判断本次是否跳过全部自动回复。
func (g manualTakeoverGate) skipAll() bool { return g.paused && g.scopeAll }

// skipGenerative 判断本次是否跳过 Agent 与 AI 生成式回复；两种暂停范围都包含它们。
func (g manualTakeoverGate) skipGenerative() bool { return g.paused }

// requestManualReply 在 ctx 对应的轮次结束时，为 m 所属会话记录接管。trigger 未指定时按关键词通知。
// 通知失败只记录日志，不影响本条消息的回复结果。
func (r *ReplyService) requestManualReply(ctx context.Context, m ChatMessage, trigger string) {
	if strings.TrimSpace(m.ChatID) == "" {
		return
	}
	if trigger == "" {
		trigger = ManualTriggerKeyword
	}
	if r.manualTakeover != nil {
		// 在写库前挡住更早的在途生成；手动恢复后的新消息仍以持久化状态为准。
		r.manualTakeover.markManual(m.ChatID, r.manualTakeover.now())
	}
	if r.store != nil && r.store.Chats != nil {
		// key 保留买家消息稳定标识；无标识时按本次接纳时刻与会话区分。
		key := m.MessageID
		if key == "" {
			key = strconv.FormatInt(m.ObservedAt, 10)
		}
		// now 是请求人工实际处理的毫秒时间；暂停状态与真实人工发送共用去重与恢复入口。
		now := time.Now().UnixMilli()
		// persistCtx、cancel 只给本地状态与通知收口保留有界时间。
		persistCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), replyRecordPersistTimeout)
		defer cancel()
		ctx = persistCtx
		// err 记录保存会话接管状态时的故障，不影响旁路通知尝试。
		if err := r.store.Chats.RecordManualReply(ctx, r.cookieID, m.ChatID, "handoff:"+m.ChatID+":"+key, now, now); err != nil {
			r.logger.WarnContext(ctx, "保存转人工接管失败", "err", err)
		}
	}
	if r.manualTakeover != nil {
		if !r.manualTakeover.claimManualNotification(m.ChatID) {
			r.logger.DebugContext(ctx, "会话已在去重窗口内通知过人工客服，跳过重复通知")
			return
		}
	}
	// handler 是当前业务处理器；未装配或未实现通知端口时只记录日志。
	var handler Handler
	if r.manualRequests != nil {
		handler = r.manualRequests()
	}
	// notifier、supported 是可选的人工客服通知端口及其实现判断。
	notifier, supported := handler.(chatManualRequestHandler)
	if !supported {
		r.logger.WarnContext(ctx, "买家请求人工客服，但当前未装配通知端口")
		return
	}
	// err 保存通知发送失败原因；通知是旁路，不阻断回复。
	if err := notifier.RequestManualReply(ctx, ChatManualRequest{AccountID: r.cookieID, ChatID: m.ChatID, BuyerID: m.SenderUserID, BuyerName: m.SenderName, ItemID: m.ItemID, Text: m.Text, Trigger: trigger}); err != nil {
		r.logger.WarnContext(ctx, "发送买家请求人工客服通知失败", "err", err)
		return
	}
	r.logger.InfoContext(ctx, "买家请求人工客服，已发送通知")
}
