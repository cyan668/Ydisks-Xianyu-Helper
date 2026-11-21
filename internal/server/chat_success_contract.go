package server

import chatapp "xianyu-go/internal/application/chat"

// newChatMessageDTOFromApplication 将聊天应用层消息转换为稳定 snake_case DTO。
func newChatMessageDTOFromApplication(message *chatapp.Message) chatMessageDTO {
	if message == nil {
		return chatMessageDTO{}
	}
	return chatMessageDTO{
		ID: message.ID, AccountID: message.AccountID, ChatID: message.ChatID,
		MessageKey: message.MessageKey, Direction: message.Direction,
		SenderID: message.SenderID, SenderName: message.SenderName,
		MessageType: message.MessageType, Content: message.Content, MediaDuration: message.MediaDuration,
		Status: message.Status, ReadStatus: message.ReadStatus, ReadAt: message.ReadAt, SentAt: message.SentAt,
	}
}

// newChatMessageDTOsFromApplication 批量转换聊天历史消息，避免暴露数据库模型。
func newChatMessageDTOsFromApplication(messages []chatapp.Message) []chatMessageDTO {
	// result 保存按原顺序转换出的消息 DTO。
	result := make([]chatMessageDTO, 0, len(messages))
	// message 是当前待转换的聊天历史应用模型。
	for _, message := range messages {
		result = append(result, chatMessageDTO{
			ID: message.ID, AccountID: message.AccountID, ChatID: message.ChatID,
			MessageKey: message.MessageKey, Direction: message.Direction, SenderID: message.SenderID,
			SenderName: message.SenderName, MessageType: message.MessageType, Content: message.Content, MediaDuration: message.MediaDuration,
			Status: message.Status, ReadStatus: message.ReadStatus, ReadAt: message.ReadAt, SentAt: message.SentAt,
		})
	}
	return result
}

// chatEventDTO 是聊天 WebSocket 独有的具名事件 DTO，过滤决策不进入聊天消息历史。
type chatEventDTO struct {
	// Type 是实时事件类型。
	Type string `json:"type"`
	// Message 是事件关联消息。
	Message *chatMessageDTO `json:"message,omitempty"`
	// Session 是事件关联会话。
	Session *chatSessionDTO `json:"session,omitempty"`
	// SkipNotification 只控制后台浏览器通知，不影响消息展示或未读状态。
	SkipNotification bool `json:"skip_notification,omitempty"`
}

// newChatEventDTOFromApplication 转换 WebSocket 事件并携带后台提醒过滤标记。
func newChatEventDTOFromApplication(event chatapp.Event) chatEventDTO {
	// result 保存转换后的实时 DTO；过滤决策不写入消息记录。
	result := chatEventDTO{Type: event.Type, SkipNotification: event.SkipNotification}
	if event.Message != nil {
		// message 是经过字段白名单转换的事件消息 DTO。
		message := newChatMessageDTOFromApplication(event.Message)
		result.Message = &message
	}
	if event.Session != nil {
		// session 是与聊天 HTTP 接口同构的事件会话 DTO。
		session := newChatSessionDTOFromApplication(*event.Session)
		result.Session = &session
	}
	return result
}
