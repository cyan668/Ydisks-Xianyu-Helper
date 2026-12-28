package adapter

import (
	"context"
	"strings"

	"xianyu-go/internal/chat"
	"xianyu-go/internal/db"
	"xianyu-go/internal/engine"
	"xianyu-go/internal/logsafe"
	"xianyu-go/internal/xianyu/protocol"
)

// HandleChatMessage 将已解码的入站聊天消息转交给自动化与通知协作链，返回任一业务处理错误。
func (a *Adapter) HandleChatMessage(ctx context.Context, message engine.ChatMessage) error {
	if a.chat == nil {
		return nil
	}
	// Xianyu echoes messages sent by this account back over the same WS. Those
	// sends are already captured by HandleOutgoingChatMessage; recording the
	// echo as incoming would put our own bubble on the buyer side and duplicate it.
	// selfID 保存当前账号从 Cookie 解析出的平台用户标识，用于过滤同账号 WebSocket 回显。
	if selfID := protocol.TransCookies(message.CookieStr)["unb"]; selfID != "" &&
		strings.TrimSuffix(strings.TrimSpace(message.SenderUserID), "@goofish") == strings.TrimSuffix(strings.TrimSpace(selfID), "@goofish") {
		a.logger.Debug("忽略账号自身发送的聊天回显", "account", message.AccountID, "chat_id", message.ChatID, "sender_id", message.SenderUserID)
		return nil
	}
	// skipNotification 将自定义通知过滤限制为真实买家文本；系统事件保留既有展示与自动化处理。
	skipNotification := strings.TrimSpace(message.Text) == ""
	if !skipNotification && a.store != nil && a.store.MessageFilters != nil {
		// rules、filterErr 只读取该账号启用的跳过浏览器通知词表。
		rules, filterErr := a.store.MessageFilters.EnabledForAccount(ctx, message.AccountID, db.MessageFilterSkipNotification)
		if filterErr != nil {
			a.logger.Warn("读取浏览器通知过滤规则失败，保留默认提醒", "account", message.AccountID, "err", filterErr)
		} else {
			skipNotification = db.MatchEnabled(message.Text, rules)
		}
	}
	// stored、inserted、err 保存落库消息、是否首次插入及持久化错误。
	stored, inserted, err := a.chat.RecordIncoming(ctx, chat.Incoming{
		AccountID: message.AccountID, AccountUserID: protocol.TransCookies(message.CookieStr)["unb"], ChatID: message.ChatID, BuyerID: message.SenderUserID,
		BuyerName: message.SenderName, Text: message.Text, MessageID: message.MessageID, ItemID: message.ItemID, ObservedAt: message.ObservedAt, Raw: message.Raw, SkipNotification: skipNotification,
	})
	if stored != nil {
		a.logger.Debug("实时聊天消息已入库", "account", message.AccountID, "chat_id", message.ChatID,
			"message_key", stored.MessageKey, "message_type", stored.MessageType, "inserted", inserted)
	}
	if stored != nil && inserted && err == nil {
		a.notifyIncomingChatMessage(ctx, message, stored)
	}
	return err
}

// notifyIncomingChatMessage 把首次落库的买家消息交给可选新消息通知能力；系统消息、重复消息和缺失通知器均静默跳过。
// ctx 只用于通知入队与展示名称读取；通知侧任何失败都不得改变消息已成功落库的结果。
func (a *Adapter) notifyIncomingChatMessage(ctx context.Context, message engine.ChatMessage, stored *db.ChatMessage) {
	if a == nil || a.notifier == nil || stored == nil || stored.MessageType == "system" {
		return
	}
	// notifier 保存实现新消息提醒能力的通知器；旧通知器没有该方法时继续保留原有账号告警行为。
	notifier, ok := a.notifier.(notifyChatMessageNotifier)
	if !ok {
		return
	}
	// accountName 保存通知展示用的账号名称；读取失败时留空并由通知器回退账号 ID，不阻断消息落库。
	accountName := ""
	if a.store != nil && a.store.Cookies != nil {
		// name、lookupErr 保存账号备注/昵称回退链得到的展示名称及非敏感查询错误。
		name, lookupErr := a.store.Cookies.GetDisplayName(ctx, message.AccountID)
		if lookupErr != nil {
			a.logger.Warn("读取账号显示名称失败，消息通知回退账号 ID", "account", message.AccountID, "err", logsafe.Error(lookupErr))
		} else {
			accountName = name
		}
	}
	notifier.NotifyChatMessage(ctx, message.AccountID, accountName, message.ChatID, message.SenderName, message.SenderUserID, message.ItemID, stored.MessageType, stored.Content, stored.MessageKey)
}
