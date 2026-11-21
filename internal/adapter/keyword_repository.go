package adapter

import (
	"context"
	"errors"

	keywordsapp "xianyu-go/internal/application/keywords"
	"xianyu-go/internal/db"
)

// KeywordRepository 将关键词和指定商品回复数据库操作适配为应用层 Port。
type KeywordRepository struct {
	// store 保存数据库聚合入口；敏感账号字段不会被本适配器读取。
	store *db.Store
}

// NewKeywordRepository 创建关键词数据库适配器。
func NewKeywordRepository(store *db.Store) *KeywordRepository {
	return &KeywordRepository{store: store}
}

// List 查询指定用户账号的关键词规则，并转换为应用模型。
func (r *KeywordRepository) List(ctx context.Context, userID int64, cookieID string) ([]keywordsapp.Keyword, error) {
	// err 表示账号归属校验失败，阻止跨用户读取规则。
	if err := r.authorize(ctx, userID, cookieID); err != nil {
		return nil, err
	}
	// rows 保存数据库返回的关键词规则行。
	rows, err := r.store.Keywords.AllRows(ctx, cookieID)
	if err != nil {
		return nil, err
	}
	// result 保存转换后的应用层关键词模型，不携带数据库对象。
	result := make([]keywordsapp.Keyword, 0, len(rows))
	// row 表示当前待转换的关键词数据库行。
	for _, row := range rows {
		result = append(result, keywordModel(row))
	}
	return result, nil
}

// Add 创建一条指定用户账号的关键词规则，并兼容只提供旧 Keyword 字段的调用方。
func (r *KeywordRepository) Add(ctx context.Context, userID int64, cookieID string, draft keywordsapp.Draft) (int64, error) {
	// err 表示账号归属校验失败。
	if err := r.authorize(ctx, userID, cookieID); err != nil {
		return 0, err
	}
	// expressions 保存新多表达式字段；旧调用方未提供时回退为单元素集合。
	expressions := draft.Expressions
	if len(expressions) == 0 {
		expressions = []string{draft.Keyword}
	}
	// guardErr 保存图片库图片归属校验的失败原因，非空时拒绝写入。
	if guardErr := r.ensureLibraryImages(ctx, userID, draft); guardErr != nil {
		return 0, guardErr
	}
	return r.store.Keywords.AddRow(ctx, db.KeywordRow{
		CookieID: cookieID, Expressions: expressions, Reply: draft.Reply, ItemID: draft.ItemID, Type: draft.Type,
		MatchType: draft.MatchType, ImageURL: draft.ImageURL, LibraryImageID: draft.LibraryImageID, NotifyManual: draft.NotifyManual,
	})
}

// Replace 原子覆盖指定用户账号的全部关键词规则。
func (r *KeywordRepository) Replace(ctx context.Context, userID int64, cookieID string, drafts []keywordsapp.Draft) error {
	// err 表示账号归属校验失败。
	if err := r.authorize(ctx, userID, cookieID); err != nil {
		return err
	}
	// guardErr 保存图片库图片归属校验的失败原因，非空时拒绝写入。
	if guardErr := r.ensureLibraryImages(ctx, userID, drafts...); guardErr != nil {
		return guardErr
	}
	// rows 保存转换后的数据库关键词写入行。
	rows := make([]db.KeywordRow, 0, len(drafts))
	// draft 表示当前待转换的应用层关键词草稿。
	for _, draft := range drafts {
		rows = append(rows, db.KeywordRow{
			CookieID:       cookieID,
			Keyword:        draft.Keyword,
			Expressions:    draft.Expressions,
			MatchType:      draft.MatchType,
			Reply:          draft.Reply,
			ItemID:         draft.ItemID,
			Type:           draft.Type,
			ImageURL:       draft.ImageURL,
			LibraryImageID: draft.LibraryImageID,
			NotifyManual:   draft.NotifyManual,
		})
	}
	return r.store.Keywords.ReplaceForCookie(ctx, cookieID, rows)
}

// Update 更新指定用户账号的一条关键词规则。
func (r *KeywordRepository) Update(ctx context.Context, userID int64, cookieID string, id int64, draft keywordsapp.Draft) error {
	// err 表示账号归属校验失败。
	if err := r.authorize(ctx, userID, cookieID); err != nil {
		return err
	}
	// guardErr 保存图片库图片归属校验的失败原因，非空时拒绝写入。
	if guardErr := r.ensureLibraryImages(ctx, userID, draft); guardErr != nil {
		return guardErr
	}
	// err 表示数据库更新错误或目标规则不存在。
	err := r.store.Keywords.UpdateByID(ctx, db.KeywordRow{
		ID: id, CookieID: cookieID, Keyword: draft.Keyword, Expressions: draft.Expressions, MatchType: draft.MatchType,
		Reply: draft.Reply, ItemID: draft.ItemID, Type: draft.Type, ImageURL: draft.ImageURL, LibraryImageID: draft.LibraryImageID, NotifyManual: draft.NotifyManual,
	})
	if errors.Is(err, db.ErrNotFound) {
		return keywordsapp.ErrNotFound
	}
	return err
}

// DeleteByID 按 ID 删除指定用户账号的一条关键词规则。
func (r *KeywordRepository) DeleteByID(ctx context.Context, userID int64, cookieID string, id int64) error {
	// err 表示账号归属校验失败。
	if err := r.authorize(ctx, userID, cookieID); err != nil {
		return err
	}
	// err 表示数据库删除错误或目标规则不存在。
	err := r.store.Keywords.DeleteByID(ctx, cookieID, id)
	if errors.Is(err, db.ErrNotFound) {
		return keywordsapp.ErrNotFound
	}
	return err
}

// DeleteByIndex 按稳定 ID 顺序的零基索引删除关键词规则。
func (r *KeywordRepository) DeleteByIndex(ctx context.Context, userID int64, cookieID string, index int) error {
	// err 表示账号归属校验失败。
	if err := r.authorize(ctx, userID, cookieID); err != nil {
		return err
	}
	// err 表示数据库删除错误或索引没有对应规则。
	err := r.store.Keywords.DeleteByIndex(ctx, cookieID, index)
	if errors.Is(err, db.ErrNotFound) {
		return keywordsapp.ErrNotFound
	}
	return err
}

// ListItemReplies 查询当前用户所有账号的商品回复，并保持数据库返回顺序。
func (r *KeywordRepository) ListItemReplies(ctx context.Context, userID int64) ([]keywordsapp.ItemReply, error) {
	// err 表示适配器依赖或用户身份校验失败。
	if err := r.validateUser(userID); err != nil {
		return nil, err
	}
	// cookieIDs 保存当前用户拥有的账号标识，不包含账号凭证。
	cookieIDs, err := r.store.Cookies.ListOwnedIDs(ctx, userID)
	if err != nil {
		return nil, err
	}
	// result 保存跨账号聚合后的商品回复应用模型。
	result := make([]keywordsapp.ItemReply, 0)
	// cookieID 表示当前遍历的用户账号。
	for _, cookieID := range cookieIDs {
		// queryErr 表示当前账号商品回复读取失败。
		// rows 保存当前账号的商品回复数据库行。
		rows, queryErr := r.store.ItemReps.AllForUser(ctx, cookieID)
		if queryErr != nil {
			return nil, queryErr
		}
		// row 表示当前待转换的商品回复行。
		for _, row := range rows {
			result = append(result, itemReplyModel(row))
		}
	}
	return result, nil
}

// GetItemReply 读取指定用户账号和商品的商品回复。
func (r *KeywordRepository) GetItemReply(ctx context.Context, userID int64, cookieID, itemID string) (keywordsapp.ItemReply, error) {
	// err 表示账号归属校验失败。
	if err := r.authorize(ctx, userID, cookieID); err != nil {
		return keywordsapp.ItemReply{}, err
	}
	// row、err 保存商品回复数据库行及读取错误。
	row, err := r.store.ItemReps.Get(ctx, cookieID, itemID)
	if errors.Is(err, db.ErrNotFound) {
		return keywordsapp.ItemReply{}, keywordsapp.ErrNotFound
	}
	if err != nil {
		return keywordsapp.ItemReply{}, err
	}
	return itemReplyModel(*row), nil
}

// SetItemReply 覆盖指定用户账号和商品的商品回复。
func (r *KeywordRepository) SetItemReply(ctx context.Context, userID int64, cookieID, itemID, content string) error {
	// err 表示账号归属校验失败。
	if err := r.authorize(ctx, userID, cookieID); err != nil {
		return err
	}
	return r.store.ItemReps.Set(ctx, cookieID, itemID, content)
}

// DeleteItemReply 删除指定用户账号和商品的商品回复。
func (r *KeywordRepository) DeleteItemReply(ctx context.Context, userID int64, cookieID, itemID string) error {
	// err 表示账号归属校验失败。
	if err := r.authorize(ctx, userID, cookieID); err != nil {
		return err
	}
	return r.store.ItemReps.Delete(ctx, cookieID, itemID)
}

// ListItemFallbacks 查询已核验账号归属的商品兜底规则。
func (r *KeywordRepository) ListItemFallbacks(ctx context.Context, userID int64, cookieID string) ([]keywordsapp.ItemFallback, error) {
	// err 校验未按账号筛选时的当前用户身份。
	if err := r.validateUser(userID); err != nil {
		return nil, err
	}
	if cookieID != "" {
		// err 拒绝读取不属于当前用户的账号配置。
		if err := r.authorize(ctx, userID, cookieID); err != nil {
			return nil, err
		}
	}
	// rows、err 保存账号范围内的商品兜底规则及查询故障。
	rows, err := r.store.ItemFallbacks.ListForUser(ctx, userID, cookieID)
	if err != nil {
		return nil, err
	}
	// result 隐藏数据库仓储模型，只输出可编辑的商品兜底字段。
	result := make([]keywordsapp.ItemFallback, 0, len(rows))
	// row 是当前待转换为应用服务字段的持久化商品规则。
	for _, row := range rows {
		result = append(result, keywordsapp.ItemFallback{CookieID: row.CookieID, ItemID: row.ItemID, Enabled: row.Enabled, ReplyContent: row.ReplyContent})
	}
	return result, nil
}

// SaveItemFallback 检查账号归属后写入独立的商品兜底表，不改动历史 item_replay 配置。
func (r *KeywordRepository) SaveItemFallback(ctx context.Context, userID int64, rule keywordsapp.ItemFallback) error {
	// err 核验账号所有权后才允许写入新表。
	if err := r.authorize(ctx, userID, rule.CookieID); err != nil {
		return err
	}
	return r.store.ItemFallbacks.Upsert(ctx, db.ItemFallbackRule{CookieID: rule.CookieID, ItemID: rule.ItemID, Enabled: rule.Enabled, ReplyContent: rule.ReplyContent})
}

// DeleteItemFallback 删除独立商品兜底配置，保留已发生的发送账本。
func (r *KeywordRepository) DeleteItemFallback(ctx context.Context, userID int64, cookieID, itemID string) error {
	// err 防止删除其他用户账号的配置。
	if err := r.authorize(ctx, userID, cookieID); err != nil {
		return err
	}
	return r.store.ItemFallbacks.Delete(ctx, cookieID, itemID)
}

// ListItemFallbackPending 将用户授权范围内的未知发送摘要转换为应用模型。
func (r *KeywordRepository) ListItemFallbackPending(ctx context.Context, userID int64, cookieID string) ([]keywordsapp.ItemFallbackPending, error) {
	// err 校验无账号筛选的用户级查询身份。
	if err := r.validateUser(userID); err != nil {
		return nil, err
	}
	if cookieID != "" {
		// err 拒绝按其他用户账号读取未知发送摘要。
		if err := r.authorize(ctx, userID, cookieID); err != nil {
			return nil, err
		}
	}
	// rows、err 保存用户范围内不含正文的待核对状态和读取故障。
	rows, err := r.store.ItemFallbacks.ListPendingForUser(ctx, userID, cookieID)
	if err != nil {
		return nil, err
	}
	// result 只转换人工定位所需的标识和已确认段数。
	result := make([]keywordsapp.ItemFallbackPending, 0, len(rows))
	// row 是当前待转换的未知发送账本摘要。
	for _, row := range rows {
		result = append(result, keywordsapp.ItemFallbackPending{
			ID: row.ID, CookieID: row.CookieID, ChatID: row.ChatID, ItemID: row.ItemID,
			SegmentsSent: row.SegmentsSent, SegmentCount: row.SegmentCount, TemplateChanged: row.TemplateChanged,
		})
	}
	return result, nil
}

// ResolveItemFallbackPending 把已核对结论写回本人未知发送账本，不接触消息发送端口。
func (r *KeywordRepository) ResolveItemFallbackPending(ctx context.Context, userID, id int64, confirmedSent bool) error {
	// err 确认适配器和账本依赖已经装配。
	if err := r.validateUser(userID); err != nil {
		return err
	}
	if r.store == nil || r.store.ItemFallbacks == nil {
		return errors.New("商品兜底核对仓储未初始化")
	}
	// err 保留账本不存在、用户越权或写入失败的准确结果。
	err := r.store.ItemFallbacks.ResolveUncertain(ctx, userID, id, confirmedSent)
	if errors.Is(err, db.ErrNotFound) {
		return keywordsapp.ErrNotFound
	}
	return err
}

// ListMessageFilters 查询已核验账号范围的自定义消息过滤规则。
func (r *KeywordRepository) ListMessageFilters(ctx context.Context, userID int64, cookieID string) ([]keywordsapp.MessageFilter, error) {
	// err 校验没有账号筛选的用户级查询身份。
	if err := r.validateUser(userID); err != nil {
		return nil, err
	}
	if cookieID != "" {
		// err 防止账号过滤条件跨越用户边界。
		if err := r.authorize(ctx, userID, cookieID); err != nil {
			return nil, err
		}
	}
	// rows、err 保存当前用户的过滤规则和数据库读取结果。
	rows, err := r.store.MessageFilters.ListForUser(ctx, userID, cookieID)
	if err != nil {
		return nil, err
	}
	// result 转换规则字段，不暴露 SQL 行和创建时间。
	result := make([]keywordsapp.MessageFilter, 0, len(rows))
	// row 是当前待映射为应用模型的过滤规则存储行。
	for _, row := range rows {
		result = append(result, keywordsapp.MessageFilter{ID: row.ID, CookieID: row.CookieID, Keyword: row.Keyword, Action: keywordsapp.MessageFilterAction(row.Action), Enabled: row.Enabled})
	}
	return result, nil
}

// SaveMessageFilter 写入一条当前用户账号过滤规则。
func (r *KeywordRepository) SaveMessageFilter(ctx context.Context, userID int64, rule keywordsapp.MessageFilter) (keywordsapp.MessageFilter, error) {
	// err 在数据库调用前复核账号归属。
	if err := r.authorize(ctx, userID, rule.CookieID); err != nil {
		return keywordsapp.MessageFilter{}, err
	}
	// row、err 保存经所有权条件约束的数据库规则和写入错误。
	row, err := r.store.MessageFilters.Save(ctx, userID, db.MessageFilterRule{ID: rule.ID, CookieID: rule.CookieID, Keyword: rule.Keyword, Action: db.MessageFilterAction(rule.Action), Enabled: rule.Enabled})
	if err != nil {
		return keywordsapp.MessageFilter{}, err
	}
	return keywordsapp.MessageFilter{ID: row.ID, CookieID: row.CookieID, Keyword: row.Keyword, Action: keywordsapp.MessageFilterAction(row.Action), Enabled: row.Enabled}, nil
}

// DeleteMessageFilter 删除当前用户的一条规则，其他账号的 ID 不产生副作用。
func (r *KeywordRepository) DeleteMessageFilter(ctx context.Context, userID int64, id int64) error {
	// err 验证用户有效后再删除其拥有的规则。
	if err := r.validateUser(userID); err != nil {
		return err
	}
	return r.store.MessageFilters.DeleteOwned(ctx, userID, id)
}

// authorize 只查询账号归属，不读取或解密任何凭证字段。
func (r *KeywordRepository) authorize(ctx context.Context, userID int64, cookieID string) error {
	// err 表示适配器依赖或用户身份校验失败。
	if err := r.validateUser(userID); err != nil {
		return err
	}
	if cookieID == "" {
		return keywordsapp.ErrInvalidInput
	}
	// owned、err 保存当前用户对账号的直接归属结果及查询错误。
	owned, err := r.store.Cookies.ExistsOwned(ctx, userID, cookieID)
	if err != nil {
		return err
	}
	if owned {
		return nil
	}
	// ownerID、err 保存账号所有者标识及读取错误，用于区分不存在和跨用户访问。
	ownerID, err := r.store.Cookies.GetOwnerID(ctx, cookieID)
	if errors.Is(err, db.ErrNotFound) {
		return keywordsapp.ErrNotFound
	}
	if err != nil {
		return err
	}
	if ownerID != userID {
		return keywordsapp.ErrForbidden
	}
	return nil
}

// validateUser 检查数据库适配器和用户身份是否可用。
func (r *KeywordRepository) validateUser(userID int64) error {
	if r == nil || r.store == nil || r.store.Cookies == nil || r.store.Keywords == nil || r.store.ItemReps == nil || r.store.ItemFallbacks == nil {
		return errors.New("关键词数据库适配器未初始化")
	}
	if userID <= 0 {
		return keywordsapp.ErrInvalidUser
	}
	return nil
}

// keywordModel 将数据库关键词行转换为应用模型。
func keywordModel(row db.KeywordRow) keywordsapp.Keyword {
	return keywordsapp.Keyword{ID: row.ID, CookieID: row.CookieID, Keyword: row.Keyword, Expressions: row.Expressions, MatchType: row.MatchType, Reply: row.Reply, ItemID: row.ItemID, Type: row.Type, ImageURL: row.ImageURL, LibraryImageID: row.LibraryImageID, NotifyManual: row.NotifyManual}
}

// itemReplyModel 将数据库商品回复行转换为应用模型。
func itemReplyModel(row db.ItemReply) keywordsapp.ItemReply {
	return keywordsapp.ItemReply{ItemID: row.ItemID, CookieID: row.CookieID, ReplyContent: row.ReplyContent}
}

var _ keywordsapp.Repository = (*KeywordRepository)(nil)

// ensureLibraryImages 确认草稿引用的图片库图片都属于当前用户，引用他人或已删除的图片按校验错误处理。
func (r *KeywordRepository) ensureLibraryImages(ctx context.Context, userID int64, drafts ...keywordsapp.Draft) error {
	// draft 是当前待检查的关键词草稿。
	for _, draft := range drafts {
		// owned、err 保存当前草稿的图片归属检查结果。
		owned, err := libraryImageOwnedByUser(ctx, r.store, userID, draft.LibraryImageID)
		if err != nil {
			return err
		}
		if !owned {
			return &keywordsapp.ValidationError{Message: "图片库图片不存在"}
		}
	}
	return nil
}
