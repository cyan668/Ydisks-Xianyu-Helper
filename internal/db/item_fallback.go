package db

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
)

// ItemFallbackRule 保存一个商品的兜底文字、启停状态和发送一次约束。
type ItemFallbackRule struct {
	// CookieID 是所属闲鱼账号。
	CookieID string
	// ItemID 是唯一匹配的商品标识。
	ItemID string
	// Enabled 表示该商品规则是否参与兜底。
	Enabled bool
	// ReplyContent 保存可带变量和 `######` 分段符的原始模板。
	ReplyContent string
}

// ItemFallbackRecord 保存原会话的分段发送责任；同一买家和商品不得在另一会话再次领取。
type ItemFallbackRecord struct {
	// Status 区分发送中、送达、明确失败、未知结果和人工结束（closed）。
	Status string
	// SegmentsSent 是已由聊天应用明确确认的连续文字段数。
	SegmentsSent int
	// SegmentCount 是领取时冻结的文字段总数，用于拒绝规则被更改后继续旧进度。
	SegmentCount int
	// ContentSnapshot 是内存中解密的发送续发正文，不进入人工核对 DTO。
	ContentSnapshot string
	// contentSnapshotCiphertext 是账本原密文，只允许在存储比较条件中使用。
	contentSnapshotCiphertext string
	// TemplateSnapshot 保存触发时商品规则原文，识别用户编辑造成的模板版本变化。
	TemplateSnapshot string
}

// itemFallbackReviewDelay 让可预期的有限聊天投递在同机或多实例中收尾后再开放人工核对。
const itemFallbackReviewDelay = 5 * time.Minute

// ItemFallbacks 持久化商品兜底规则与一次性发送检查点。
type ItemFallbacks struct {
	DB      *sql.DB
	Dialect Dialect
	// codec 使用 XIANYU_DATA_KEY 加密买家消息变量的展开快照。
	codec *secretCodec
}

// Get 读取指定商品配置；没有配置时返回 ErrNotFound。
func (s *ItemFallbacks) Get(ctx context.Context, cookieID, itemID string) (ItemFallbackRule, error) {
	// enabled 是存储层的整数开关。
	var enabled int
	// rule 接收账号与商品的唯一配置快照。
	var rule ItemFallbackRule
	// err 保留不存在规则和底层 SQL 读取故障的区别。
	err := s.DB.QueryRowContext(ctx, `SELECT cookie_id,item_id,enabled,reply_content
		FROM item_fallback_rules WHERE cookie_id=? AND item_id=?`, cookieID, itemID).
		Scan(&rule.CookieID, &rule.ItemID, &enabled, &rule.ReplyContent)
	if errors.Is(err, sql.ErrNoRows) {
		return ItemFallbackRule{}, ErrNotFound
	}
	rule.Enabled = enabled != 0
	return rule, err
}

// ListForUser 只返回当前用户账号的商品回复配置，不返回投递记录或凭证。
func (s *ItemFallbacks) ListForUser(ctx context.Context, userID int64, cookieID string) ([]ItemFallbackRule, error) {
	// query 是按所有者和可选账号筛选的只读规则查询。
	query := `SELECT r.cookie_id,r.item_id,r.enabled,r.reply_content
		FROM item_fallback_rules r JOIN cookies c ON c.id=r.cookie_id WHERE c.user_id=?`
	// args 先绑定所有者，再按调用筛选条件追加账号标识。
	args := []any{userID}
	if strings.TrimSpace(cookieID) != "" {
		query += ` AND r.cookie_id=?`
		args = append(args, strings.TrimSpace(cookieID))
	}
	query += ` ORDER BY r.cookie_id,r.item_id`
	// rows、err 保存用户可见规则游标和查询故障。
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// rules 保存稳定排序后的用户可见商品规则。
	rules := make([]ItemFallbackRule, 0)
	for rows.Next() {
		// rule 保存当前读取的商品兜底规则。
		var rule ItemFallbackRule
		// enabled、replyOnce 保存数据库整数开关。
		var enabled int
		// err 表示当前兜底规则行未能完整解码。
		if err := rows.Scan(&rule.CookieID, &rule.ItemID, &enabled, &rule.ReplyContent); err != nil {
			return nil, err
		}
		rule.Enabled = enabled != 0
		rules = append(rules, rule)
	}
	return rules, rows.Err()
}

// Upsert 新建或覆盖商品回复规则；调用方须在应用边界完成账号所有权校验。
func (s *ItemFallbacks) Upsert(ctx context.Context, rule ItemFallbackRule) error {
	// err 返回同一账号商品键下新增或覆盖配置的数据库结果。
	_, err := s.DB.ExecContext(ctx, `INSERT INTO item_fallback_rules
		(cookie_id,item_id,enabled,reply_content,updated_at)
		VALUES(?,?,?, ?,CURRENT_TIMESTAMP)`+dialectUpsert(s.Dialect, []string{"cookie_id", "item_id"}, map[string]string{
		"enabled": "EXCLUDED.enabled", "reply_content": "EXCLUDED.reply_content",
		"updated_at": "CURRENT_TIMESTAMP",
	}), rule.CookieID, rule.ItemID, boolToInt(rule.Enabled), rule.ReplyContent)
	return err
}

// Delete 移除指定商品规则，但保留买家一次性发送记录，防止删改后再次打扰已触发会话。
func (s *ItemFallbacks) Delete(ctx context.Context, cookieID, itemID string) error {
	// err 只描述配置行删除，发送保护账本由独立表保留。
	_, err := s.DB.ExecContext(ctx, `DELETE FROM item_fallback_rules WHERE cookie_id=? AND item_id=?`, cookieID, itemID)
	return err
}

// Claim 在账号内串行化同一买家、商品的领取；旧记录只允许原会话接续，其他会话不得重复触发。
func (s *ItemFallbacks) Claim(ctx context.Context, cookieID, chatID, itemID string, segmentCount int, templateSnapshot, contentSnapshot string) (ItemFallbackRecord, bool, error) {
	// stored、err 只保存展开正文的密文；未配置加密密钥不能开始发送。
	stored, err := s.encryptContentSnapshot(cookieID, chatID, itemID, contentSnapshot)
	if err != nil {
		return ItemFallbackRecord{}, false, err
	}
	// tx、err 序列化不同会话的首段领取；事务内只访问数据库，提交后才允许外部发送。
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return ItemFallbackRecord{}, false, err
	}
	defer tx.Rollback()
	// err 在读取同买家会话前锁定所属账号；不能依赖只涵盖会话的唯一约束。
	if _, err := tx.ExecContext(ctx, `UPDATE cookies SET id=id WHERE id=?`, cookieID); err != nil {
		return ItemFallbackRecord{}, false, err
	}
	// buyerID 从当前会话读取真实对端身份；历史记录缺少身份时不猜测跨会话关联。
	var buyerID string
	// err 保留真实会话对端身份查询失败，不能绕过一次性门禁。
	if err := tx.QueryRowContext(ctx, `SELECT buyer_id FROM chat_sessions WHERE cookie_id=? AND chat_id=?`, cookieID, chatID).Scan(&buyerID); err != nil {
		return ItemFallbackRecord{}, false, err
	}
	buyerID = strings.TrimSuffix(strings.TrimSpace(buyerID), "@goofish")
	if buyerID != "" {
		// sibling 只检查同账号、同商品、同买家的其他会话，任何既有投递责任都能阻止重复发送。
		var sibling int
		// err 核对买家别名和其他会话是否已有投递占用。
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM item_fallback_records r JOIN chat_sessions c ON c.cookie_id=r.cookie_id AND c.chat_id=r.chat_id
			WHERE r.cookie_id=? AND r.item_id=? AND r.chat_id<>? AND c.buyer_id IN (?,?)`, cookieID, itemID, chatID, buyerID, buyerID+"@goofish").Scan(&sibling); err != nil {
			return ItemFallbackRecord{}, false, err
		}
		if sibling > 0 {
			return ItemFallbackRecord{}, false, nil
		}
	}
	// record 与 err 区分首次领取、已知失败、未知和数据库故障。
	record, err := s.getRecord(ctx, tx, cookieID, chatID, itemID)
	if errors.Is(err, sql.ErrNoRows) {
		// err 持久化首次发送责任，写入失败不得继续向买家发送。
		if _, err := tx.ExecContext(ctx, `INSERT INTO item_fallback_records(cookie_id,chat_id,item_id,status,segments_sent,segment_count,template_snapshot,content_snapshot)
			VALUES(?,?,?,'sending',0,?,?,?)`, cookieID, chatID, itemID, segmentCount, templateSnapshot, stored); err != nil {
			return ItemFallbackRecord{}, false, err
		}
		return ItemFallbackRecord{Status: "sending", SegmentCount: segmentCount, ContentSnapshot: contentSnapshot, TemplateSnapshot: templateSnapshot}, true, tx.Commit()
	}
	if err != nil || record.Status != "failed" {
		return record, false, err
	}
	if record.SegmentsSent > 0 && record.TemplateSnapshot != templateSnapshot {
		// err 将已发旧前缀标记为待核对；不得把不同配置版本的段发到同一聊天。
		if _, err := tx.ExecContext(ctx, `UPDATE item_fallback_records SET status='uncertain',updated_at=CURRENT_TIMESTAMP
			WHERE cookie_id=? AND chat_id=? AND item_id=? AND status='failed'`, cookieID, chatID, itemID); err != nil {
			return ItemFallbackRecord{}, false, err
		}
		record.Status = "uncertain"
		return record, false, tx.Commit()
	}
	if record.SegmentsSent == 0 {
		// 没有已确认的旧消息时可以冻结当前规则；部分送达必须完全复用旧展开正文。
		record.SegmentCount, record.TemplateSnapshot, record.ContentSnapshot = segmentCount, templateSnapshot, contentSnapshot
		record.contentSnapshotCiphertext = stored
	}
	// result、err 比较并交换原失败责任，避免赶在人为核对后用过期状态开始发送。
	result, err := tx.ExecContext(ctx, `UPDATE item_fallback_records SET status='sending',segment_count=?,template_snapshot=?,content_snapshot=?,updated_at=CURRENT_TIMESTAMP
		WHERE cookie_id=? AND chat_id=? AND item_id=? AND status='failed'`, record.SegmentCount, record.TemplateSnapshot, record.contentSnapshotCiphertext, cookieID, chatID, itemID)
	if err != nil {
		return ItemFallbackRecord{}, false, err
	}
	// changed、err 只在仍持有原失败责任时允许发下一段。
	changed, err := result.RowsAffected()
	if err != nil || changed != 1 {
		return ItemFallbackRecord{}, false, err
	}
	record.Status = "sending"
	return record, true, tx.Commit()
}

// encryptContentSnapshot 使用账号/会话/商品范围加密展开回复正文，未配置密钥时拒绝落盘。
func (s *ItemFallbacks) encryptContentSnapshot(cookieID, chatID, itemID, content string) (string, error) {
	if content == "" {
		return "", errors.New("商品兜底回复正文不能为空")
	}
	if s.codec == nil || s.codec.currentAEAD() == nil {
		return "", errors.New("保存商品兜底回复快照需要配置 XIANYU_DATA_KEY")
	}
	return s.codec.encrypt("item-fallback-content", cookieID+"\x00"+chatID+"\x00"+itemID, content)
}

// MarkFailed 仅记录已明确未发送的当前段，保留此前已确认发送的连续段数供后续消息接续。
func (s *ItemFallbacks) MarkFailed(ctx context.Context, cookieID, chatID, itemID string) error {
	// result、err 只释放明确未发送的当前责任并保留连续段数。
	result, err := s.DB.ExecContext(ctx, `UPDATE item_fallback_records SET status='failed',updated_at=CURRENT_TIMESTAMP
		WHERE cookie_id=? AND chat_id=? AND item_id=? AND status='sending'`, cookieID, chatID, itemID)
	if err != nil {
		return err
	}
	// affected、rowsErr 确认失败收口的是当前仍由本调用持有的发送责任。
	affected, rowsErr := result.RowsAffected()
	if rowsErr != nil {
		return rowsErr
	}
	if affected != 1 {
		return errors.New("商品兜底回复发送责任已变化")
	}
	return nil
}

// GetRecord 读取商品一次性记录；缺失项返回 sql.ErrNoRows。
func (s *ItemFallbacks) GetRecord(ctx context.Context, cookieID, chatID, itemID string) (ItemFallbackRecord, error) {
	return s.getRecord(ctx, s.DB, cookieID, chatID, itemID)
}

// fallbackRecordReader 允许同一查询在领取事务内执行，避免读取另一连接的旧状态。
type fallbackRecordReader interface {
	// QueryRowContext 只读取当前账号、会话、商品对应的单条记录。
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

// getRecord 读取并在发送状态机内部解密快照，不向查询或核对 API 返回密文或正文。
func (s *ItemFallbacks) getRecord(ctx context.Context, reader fallbackRecordReader, cookieID, chatID, itemID string) (ItemFallbackRecord, error) {
	// record 是指定商品会话的分段状态。
	var record ItemFallbackRecord
	// err 区分缺失会话记录和读取状态失败。
	err := reader.QueryRowContext(ctx, `SELECT status,segments_sent,segment_count,template_snapshot,content_snapshot FROM item_fallback_records
		WHERE cookie_id=? AND chat_id=? AND item_id=?`, cookieID, chatID, itemID).
		Scan(&record.Status, &record.SegmentsSent, &record.SegmentCount, &record.TemplateSnapshot, &record.ContentSnapshot)
	if err != nil {
		return ItemFallbackRecord{}, err
	}
	// contentSnapshot 只在发送状态机读取路径解密；人工核对 API 使用不取正文的摘要查询。
	if record.ContentSnapshot != "" {
		// contentSnapshotCiphertext 在解密前保留数据库原密文供领取条件比较。
		record.contentSnapshotCiphertext = record.ContentSnapshot
		// codec 是当前 Store 使用的数据密钥；缺少密钥或密文损坏都停止续发。
		record.ContentSnapshot, err = s.codec.decrypt("item-fallback-content", cookieID+"\x00"+chatID+"\x00"+itemID, record.ContentSnapshot)
	}
	return record, err
}

// MarkSegmentSent 只推进发送中记录的连续文字段确认序号。
func (s *ItemFallbacks) MarkSegmentSent(ctx context.Context, cookieID, chatID, itemID string, segment int) error {
	// result、err 用比较并交换推进当前确认段，拒绝并发乱序覆盖。
	result, err := s.DB.ExecContext(ctx, `UPDATE item_fallback_records SET segments_sent=?,updated_at=CURRENT_TIMESTAMP
		WHERE cookie_id=? AND chat_id=? AND item_id=? AND status='sending' AND segments_sent=?`,
		segment+1, cookieID, chatID, itemID, segment)
	if err != nil {
		return err
	}
	// affectedErr、affected 确认没有旧代次或乱序写入覆盖当前检查点。
	affected, affectedErr := result.RowsAffected()
	if affectedErr != nil {
		return affectedErr
	}
	if affected != 1 {
		return errors.New("商品兜底回复发送检查点已变化")
	}
	return nil
}

// MarkFinished 收口所有文字段均已确认送达的商品回复。
func (s *ItemFallbacks) MarkFinished(ctx context.Context, cookieID, chatID, itemID string, segments int) error {
	// result、err 只有全部段数相等时才把责任标记为完成。
	result, err := s.DB.ExecContext(ctx, `UPDATE item_fallback_records SET status='sent',updated_at=CURRENT_TIMESTAMP
		WHERE cookie_id=? AND chat_id=? AND item_id=? AND status='sending' AND segments_sent=? AND segment_count=?`,
		cookieID, chatID, itemID, segments, segments)
	if err != nil {
		return err
	}
	// affected、rowsErr 验证完整段数且当前记录仍由此调用持有。
	affected, rowsErr := result.RowsAffected()
	if rowsErr != nil {
		return rowsErr
	}
	if affected != 1 {
		return errors.New("商品兜底回复未确认全部文字段")
	}
	return nil
}

// MarkUncertain 把无法确认外部结果或本地检查点写入失败的责任转为永久人工核对状态。
func (s *ItemFallbacks) MarkUncertain(ctx context.Context, cookieID, chatID, itemID string) error {
	// err 将发送结果未知的责任转入禁止自动重放的状态。
	_, err := s.DB.ExecContext(ctx, `UPDATE item_fallback_records SET status='uncertain',updated_at=CURRENT_TIMESTAMP
		WHERE cookie_id=? AND chat_id=? AND item_id=? AND status='sending'`, cookieID, chatID, itemID)
	return err
}

// ListPendingForUser 查询该用户尚未人工处理的兜底发送责任，不包含消息正文。
func (s *ItemFallbacks) ListPendingForUser(ctx context.Context, userID int64, cookieID string) ([]ItemFallbackRecordSummary, error) {
	// staleBefore 用 SQLite 当前时间相同的 UTC 字面格式比较，适配 TEXT、MySQL TIMESTAMP 与 PostgreSQL TIMESTAMP。
	staleBefore := time.Now().UTC().Add(-itemFallbackReviewDelay).Format("2006-01-02 15:04:05")
	// changed 使用精确正文比较；MySQL 默认排序规则可能忽略大小写及重音。
	changed := `r.template_snapshot<>COALESCE(rule.reply_content,'')`
	if s.Dialect == DialectMySQL {
		changed = `CAST(r.template_snapshot AS BINARY)<>CAST(COALESCE(rule.reply_content,'') AS BINARY)`
	}
	// query 只选择未知、过期发送中或部分送达后配置变更的摘要，不读取回复正文。
	query := `SELECT r.id,r.cookie_id,r.chat_id,r.item_id,r.status,r.segments_sent,r.segment_count, CASE WHEN ` + changed + ` THEN 1 ELSE 0 END
		FROM item_fallback_records r JOIN cookies c ON c.id=r.cookie_id
		LEFT JOIN item_fallback_rules rule ON rule.cookie_id=r.cookie_id AND rule.item_id=r.item_id
		WHERE c.user_id=? AND (r.status='uncertain' OR (r.status='sending' AND r.updated_at<?) OR (r.status='failed' AND r.segments_sent>0 AND ` + changed + `))`
	// args 先限制所属用户及过期责任，再按需收窄账号。
	args := []any{userID, staleBefore}
	if strings.TrimSpace(cookieID) != "" {
		query += ` AND r.cookie_id=?`
		args = append(args, strings.TrimSpace(cookieID))
	}
	query += ` ORDER BY r.id DESC`
	// rows、err 保存本人需要核对的记录游标和查询故障。
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// records 保存当前用户待人工核对的发送状态摘要。
	records := make([]ItemFallbackRecordSummary, 0)
	for rows.Next() {
		// record 保存当前被授权用户的单条核对摘要。
		var record ItemFallbackRecordSummary
		// templateChanged 是当前规则正文与触发快照比较结果的数据库布尔整数。
		var templateChanged int
		// recordStatus 暂存状态列，供以下模板差异分支共同使用。
		var recordStatus string
		// err 表示待核对摘要行读取失败。
		if err := rows.Scan(&record.ID, &record.CookieID, &record.ChatID, &record.ItemID, &recordStatus, &record.SegmentsSent, &record.SegmentCount, &templateChanged); err != nil {
			return nil, err
		}
		if recordStatus == "sending" || templateChanged != 0 && record.SegmentsSent > 0 {
			// 已送达的旧版本前缀不能安全续发，界面展示为必须核对的未知状态。
			record.Status = "uncertain"
			record.TemplateChanged = true
		} else {
			record.Status = recordStatus
			record.TemplateChanged = templateChanged != 0
		}
		records = append(records, record)
	}
	return records, rows.Err()
}

// ResolveUncertain 在用户核对平台聊天记录后，原子清除或确认一次性保护。
func (s *ItemFallbacks) ResolveUncertain(ctx context.Context, userID, id int64, confirmedSent bool) error {
	// staleBefore 使用统一的 UTC 秒级字面值，避免 SQLite TEXT 对连接时间值的字典序误判。
	staleBefore := time.Now().UTC().Add(-itemFallbackReviewDelay).Format("2006-01-02 15:04:05")
	// activeTemplate 只用于在原会话确认后决定是否还能续发旧版本，正文不离开数据库。
	activeTemplate := `COALESCE((SELECT r.reply_content FROM item_fallback_rules r WHERE r.cookie_id=item_fallback_records.cookie_id AND r.item_id=item_fallback_records.item_id),'')`
	// changed 为当前规则与旧发送版本的精确差异，部分送达且改版时该责任只能结束，不能自动继续。
	changed := `template_snapshot<>` + activeTemplate
	if s.Dialect == DialectMySQL {
		changed = `CAST(template_snapshot AS BINARY)<>CAST(` + activeTemplate + ` AS BINARY)`
	}
	// result、err 保存人工结论；已送达或改版部分送达保留永久保护，其余允许后续新消息接续。
	result, err := s.DB.ExecContext(ctx, `UPDATE item_fallback_records
		SET status=CASE WHEN ?=1 THEN 'sent' WHEN segments_sent>0 AND (`+changed+`) THEN 'closed' ELSE 'failed' END,
			updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND (status='uncertain' OR (status='sending' AND updated_at<?) OR (status='failed' AND segments_sent>0 AND (`+changed+`)))
		AND cookie_id IN (SELECT id FROM cookies WHERE user_id=?)`, boolToInt(confirmedSent), id, staleBefore, userID)
	if err != nil {
		return err
	}
	// affected、rowsErr 确认核对请求命中了用户仍拥有的未知结果。
	affected, rowsErr := result.RowsAffected()
	if rowsErr != nil {
		return rowsErr
	}
	if affected == 0 {
		return ErrNotFound
	}
	return nil
}

// MessageFilterAction 是两种不会互相覆盖的过滤目的。
type MessageFilterAction string

const (
	// MessageFilterSkipReply 只跳过自动回复，不影响聊天展示。
	MessageFilterSkipReply MessageFilterAction = "skip_reply"
	// MessageFilterSkipNotification 只跳过后台浏览器消息提醒。
	MessageFilterSkipNotification MessageFilterAction = "skip_notify"
)

// MessageFilterRule 保存一条按账号作用域匹配的文字过滤规则。
type MessageFilterRule struct {
	// ID 是过滤规则数据库主键。
	ID int64
	// CookieID 是规则所属账号。
	CookieID string
	// Keyword 是按不区分大小写的包含语义匹配的词组。
	Keyword string
	// Action 指明仅跳过回复或仅跳过通知。
	Action MessageFilterAction
	// Enabled 控制规则是否参与匹配。
	Enabled bool
}

// MessageFilters 保存消息过滤规则。
type MessageFilters struct {
	DB      *sql.DB
	Dialect Dialect
}

// ListForUser 查询当前用户过滤规则；cookieID 为空时返回其所有账号。
func (s *MessageFilters) ListForUser(ctx context.Context, userID int64, cookieID string) ([]MessageFilterRule, error) {
	// query 限定当前用户可见的过滤词，cookieID 仅用于进一步缩小范围。
	query := `SELECT r.id,r.cookie_id,r.keyword,r.action,r.enabled FROM message_filter_rules r
		JOIN cookies c ON c.id=r.cookie_id WHERE c.user_id=?`
	// args 保存先强制用户归属、再按需追加的查询参数。
	args := []any{userID}
	if strings.TrimSpace(cookieID) != "" {
		query += ` AND r.cookie_id=?`
		args = append(args, strings.TrimSpace(cookieID))
	}
	query += ` ORDER BY r.cookie_id,r.action,r.id`
	// rows、err 保存用户过滤规则游标和读取故障。
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	// rules 保存稳定排序后的过滤配置。
	rules := make([]MessageFilterRule, 0)
	for rows.Next() {
		// rule 保存当前读取的过滤项。
		var rule MessageFilterRule
		// enabled 是数据库中的整数开关。
		var enabled int
		// err 表示当前过滤规则行字段无法完整解码。
		if err := rows.Scan(&rule.ID, &rule.CookieID, &rule.Keyword, &rule.Action, &enabled); err != nil {
			return nil, err
		}
		rule.Enabled = enabled != 0
		rules = append(rules, rule)
	}
	return rules, rows.Err()
}

// ClearOwned 删除指定用户账号的所有过滤规则。
func (s *MessageFilters) ClearOwned(ctx context.Context, userID int64, cookieID string) error {
	// err 按用户和账号双重条件清理规则。
	_, err := s.DB.ExecContext(ctx, `DELETE FROM message_filter_rules WHERE cookie_id=? AND cookie_id IN
		(SELECT id FROM cookies WHERE user_id=?)`, cookieID, userID)
	return err
}

// Save 创建或更新所属账号的一条规则；所有权在应用层检查后再次由 WHERE cookie_id 限定。
func (s *MessageFilters) Save(ctx context.Context, userID int64, rule MessageFilterRule) (MessageFilterRule, error) {
	// err 拒绝调用者修改其他用户账号下的规则。
	if err := s.CheckAccountOwnership(ctx, userID, rule.CookieID); err != nil {
		return MessageFilterRule{}, err
	}
	if rule.ID <= 0 {
		// id、err 保存新增规则的主键及插入错误。
		// id、err 保存新建过滤规则的主键与插入错误。
		id, err := insertReturningID(ctx, s.DB, s.Dialect, `INSERT INTO message_filter_rules(cookie_id,keyword,action,enabled,updated_at)
			VALUES(?,?,?,?,CURRENT_TIMESTAMP)`, rule.CookieID, rule.Keyword, string(rule.Action), boolToInt(rule.Enabled))
		if err != nil {
			return MessageFilterRule{}, err
		}
		rule.ID = id
		return rule, nil
	}
	// result、err 保存按账号及用户约束后的规则更新状态。
	result, err := s.DB.ExecContext(ctx, `UPDATE message_filter_rules SET keyword=?,action=?,enabled=?,updated_at=CURRENT_TIMESTAMP
		WHERE id=? AND cookie_id=? AND cookie_id IN (SELECT id FROM cookies WHERE user_id=?)`,
		rule.Keyword, rule.Action, boolToInt(rule.Enabled), rule.ID, rule.CookieID, userID)
	if err != nil {
		return MessageFilterRule{}, err
	}
	// affected、rowsErr 验证更新确实属于当前用户。
	affected, rowsErr := result.RowsAffected()
	if rowsErr != nil {
		return MessageFilterRule{}, rowsErr
	}
	if affected == 0 {
		return MessageFilterRule{}, ErrNotFound
	}
	return rule, nil
}

// Delete 只删除当前用户账号中的所选过滤规则。
func (s *MessageFilters) Delete(ctx context.Context, userID, id int64) error {
	// err 仅在规则仍由当前用户持有时删除。
	_, err := s.DB.ExecContext(ctx, `DELETE FROM message_filter_rules WHERE id=? AND cookie_id IN
		(SELECT id FROM cookies WHERE user_id=?)`, id, userID)
	return err
}

// CheckAccountOwnership 对过滤配置前的账号操作返回非敏感归属结论。
func (s *MessageFilters) CheckAccountOwnership(ctx context.Context, userID int64, cookieID string) error {
	// actualOwner 是仅含账号 ID 和所有者 ID 的查询结果。
	var actualOwner int64
	// err 查询非敏感所有者标识，不读取账号凭证。
	err := s.DB.QueryRowContext(ctx, `SELECT user_id FROM cookies WHERE id=?`, cookieID).Scan(&actualOwner)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	if actualOwner != userID {
		return ErrForbidden
	}
	return nil
}

// ItemFallbackRecordSummary 是待核对列表中不包含回复正文的状态视图。
type ItemFallbackRecordSummary struct {
	// ID 是投递检查点主键。
	ID int64
	// CookieID、ChatID、ItemID 定位已通过用户所有权过滤的会话与商品。
	CookieID, ChatID, ItemID string
	// Status、SegmentsSent、SegmentCount 表示未知发送位置。
	Status                     string
	SegmentsSent, SegmentCount int
	// TemplateChanged 表示现行规则原文与触发时快照不同。
	TemplateChanged bool
}
