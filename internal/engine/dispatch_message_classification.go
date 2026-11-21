package engine

import (
	"encoding/json"
	"strings"
)

// isNonUserChatNotice 判断闲鱼 IM 中不应进入自动回复的系统提示或交易卡片。
// 典型样本：
// - contentType=14：“有蚂蚁森林能量可领”“不想宝贝被砍价?设置不砍价回复”“退款成功”
// - contentType=26：交易卡片，如“我已拍下，待付款”“我发起了退款申请”
// - contentType=25：确认收货后的评价提醒，如“快给ta一个评价吧～”
// 付款待发货卡片已经在 handleMessage 前半段进入 automation.Center，这里不能再进入聊天回复链。
func isNonUserChatNotice(m1, m10 map[string]any, reminder string) bool {
	if strings.TrimSuffix(strings.TrimSpace(toString(m10["senderUserId"])), "@goofish") == "1400" {
		return true
	}
	if strings.TrimSpace(reminder) == "发来一条新消息" {
		return true
	}
	if strings.TrimSpace(reminder) == "快给ta一个评价吧～" || strings.TrimSpace(reminder) == "快给ta一个评价吧~" {
		return true
	}
	if // sessionType 用于本次流程后续判断的会话类型
	sessionType := strings.TrimSpace(toString(m10["sessionType"])); sessionType != "" && sessionType != "1" {
		return true
	}
	// contentType 用于本次流程后续判断的内容类型
	contentType := messageContentType(m1, m10)
	switch contentType {
	case "14":
		return true
	case "25", "26":
		return true
	}
	return false
}

// messageContentType 从扩展 JSON 或紧凑 6.3 协议字段读取闲鱼消息类型。
func messageContentType(m1, m10 map[string]any) string {
	if // ext 保存平台扩展中的消息 JSON
	ext, _ := m10["extJson"].(string); ext != "" {
		// extJSON 保存解析后的平台扩展对象。
		var extJSON map[string]any
		if json.Unmarshal([]byte(ext), &extJSON) == nil {
			if // contentType 保存扩展中的消息类型
			contentType := toString(extJSON["contentType"]); contentType != "" {
				return contentType
			}
		}
	}
	// m6 是紧凑消息协议的第六组正文元数据。
	m6, _ := m1["6"].(map[string]any)
	if m6 == nil {
		return ""
	}
	// m63 是紧凑协议 6.3 正文对象。
	m63, _ := m6["3"].(map[string]any)
	if m63 == nil {
		return ""
	}
	if // contentType 保存紧凑协议直接编码的消息类型
	contentType := toString(m63["4"]); contentType != "" {
		return contentType
	}
	if // contentJSON 保存兼容历史帧中内嵌的正文 JSON
	contentJSON, _ := m63["5"].(string); contentJSON != "" {
		// content 是消息正文 JSON 的类型字段载体。
		var content map[string]any
		if json.Unmarshal([]byte(contentJSON), &content) == nil {
			return toString(content["contentType"])
		}
	}
	return ""
}
