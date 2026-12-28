package db

import (
	"context"
	"errors"
	"strings"
)

// EnabledForAccount 返回账号启用的规则；按回复用途读取，空正文由调用方作为不命中处理。
func (s *MessageFilters) EnabledForAccount(ctx context.Context, cookieID string, action MessageFilterAction) ([]MessageFilterRule, error) {
	if action != MessageFilterSkipReply && action != MessageFilterSkipNotification {
		return nil, errors.New("消息过滤用途无效")
	}
	// rows 保存账号与动作匹配后的启用规则。
	rows, err := s.DB.QueryContext(ctx, `SELECT id,cookie_id,keyword,action,enabled FROM message_filter_rules
		WHERE cookie_id=? AND action=? AND enabled<>0 ORDER BY id`, cookieID, string(action))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// rules 保存稳定顺序的账号过滤规则。
	rules := make([]MessageFilterRule, 0)
	for rows.Next() {
		// rule 保存当前数据库行的匹配条件。
		var rule MessageFilterRule
		// enabled 是数据库中的整数开关。
		var enabled int
		// err 保存当前数据库规则行的完整读取结果。
		if err := rows.Scan(&rule.ID, &rule.CookieID, &rule.Keyword, &rule.Action, &enabled); err != nil {
			return nil, err
		}
		rule.Enabled = enabled != 0
		rules = append(rules, rule)
	}
	return rules, rows.Err()
}

// GetByID 查询单条过滤配置；管理应用层先校验账号与用户归属。
func (s *MessageFilters) GetByID(ctx context.Context, id int64) (MessageFilterRule, error) {
	// rule 接收由数据库主键唯一确定的过滤配置。
	var rule MessageFilterRule
	// enabled 是数据库整数开关。
	var enabled int
	// err 区分主键不存在与规则字段读取错误。
	err := s.DB.QueryRowContext(ctx, `SELECT id,cookie_id,keyword,action,enabled FROM message_filter_rules WHERE id=?`, id).
		Scan(&rule.ID, &rule.CookieID, &rule.Keyword, &rule.Action, &enabled)
	rule.Enabled = enabled != 0
	return rule, err
}

// DeleteOwned 删除一条属于指定用户任一账号的过滤规则。
func (s *MessageFilters) DeleteOwned(ctx context.Context, userID, id int64) error {
	// result、err 仅对账号仍属于当前用户的目标行执行删除。
	result, err := s.DB.ExecContext(ctx, `DELETE FROM message_filter_rules WHERE id=? AND cookie_id IN
		(SELECT id FROM cookies WHERE user_id=?)`, id, userID)
	if err != nil {
		return err
	}
	// affected、rowsErr 确认有一条当前用户规则被删除。
	affected, rowsErr := result.RowsAffected()
	if rowsErr != nil {
		return rowsErr
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// MatchEnabled 按 Unicode 无关大小写的子串语义判断文本是否命中规则。
func MatchEnabled(text string, rules []MessageFilterRule) bool {
	// textLower 将消息正文转换为供全部规则复用的大小写无关形式。
	text = strings.ToLower(text)
	// rule 是当前账号下参与消息过滤判断的一条规则。
	for _, rule := range rules {
		// keyword 是去除边界空白后的匹配词。
		keyword := strings.ToLower(strings.TrimSpace(rule.Keyword))
		if rule.Enabled && keyword != "" && strings.Contains(text, keyword) {
			return true
		}
	}
	return false
}
