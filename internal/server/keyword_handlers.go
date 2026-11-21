package server

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/go-chi/chi/v5"

	"xianyu-go/internal/application/keywords"
	"xianyu-go/internal/auth"
)

// keywordRequest 是普通关键词接口使用的文字回复请求 DTO。
type keywordRequest struct {
	// Keyword 是第一条匹配表达式的兼容单值字段。
	Keyword string `json:"keyword"`
	// Expressions 是同一条规则的多个匹配表达式。
	Expressions []string `json:"expressions"`
	// MatchType 是 contains 或 regexp 匹配模式。
	MatchType string `json:"match_type"`
	// Reply 是文字回复正文。
	Reply string `json:"reply"`
}

// keywordBatchItem 是带商品范围的关键词批量项 DTO。
type keywordBatchItem struct {
	// Keyword 是第一条匹配表达式的兼容单值字段。
	Keyword string `json:"keyword"`
	// Expressions 是同一条规则的多个匹配表达式。
	Expressions []string `json:"expressions"`
	// MatchType 是 contains 或 regexp 匹配模式。
	MatchType string `json:"match_type"`
	// Reply 是文字回复正文。
	Reply string `json:"reply"`
	// ItemID 是可选商品标识；多选场景以 ItemIDs 为准。
	ItemID string `json:"item_id"`
	// ItemIDs 是关联商品标识集合；空集合表示账号级回复。
	ItemIDs []string `json:"item_ids"`
	// Type 是 text 或 image 回复类型。
	Type string `json:"type"`
	// ImageURL 是图片回复地址。
	ImageURL string `json:"image_url"`
	// LibraryImageID 是图片库图片主键；与 image_url 互斥，0 或省略表示未使用图片库。
	LibraryImageID int64 `json:"library_image_id,omitempty"`
	// NotifyManual 表示命中本规则时通知人工客服并让会话进入人工介入暂停窗口；省略视为 false。
	NotifyManual bool `json:"notify_manual"`
}

// keywordBatchRequest 是关键词批量替换或单项创建请求 DTO。
type keywordBatchRequest struct {
	// Keyword 是单项创建的第一条匹配表达式兼容字段。
	Keyword string `json:"keyword"`
	// Expressions 是单项创建的多个匹配表达式。
	Expressions []string `json:"expressions"`
	// MatchType 是单项创建的 contains 或 regexp 匹配模式。
	MatchType string `json:"match_type"`
	// Reply 是单项创建的文字回复正文。
	Reply string `json:"reply"`
	// ItemID 是单项创建的可选商品标识；多选场景以 ItemIDs 为准。
	ItemID string `json:"item_id"`
	// ItemIDs 是单项创建的关联商品标识集合；空集合表示账号级回复。
	ItemIDs []string `json:"item_ids"`
	// Type 是单项创建的回复类型。
	Type string `json:"type"`
	// ImageURL 是单项创建的图片回复地址。
	ImageURL string `json:"image_url"`
	// LibraryImageID 是单项创建引用的图片库图片主键；与 image_url 互斥，0 或省略表示未使用图片库。
	LibraryImageID int64 `json:"library_image_id,omitempty"`
	// NotifyManual 表示单项创建的规则命中时是否通知人工客服；省略视为 false。
	NotifyManual bool `json:"notify_manual"`
	// Keywords 是批量替换项；为空指针表示请求使用单项模式。
	Keywords *[]keywordBatchItem `json:"keywords"`
}

// keywordUpdateRequest 是按 ID 更新关键词的请求 DTO。
type keywordUpdateRequest struct {
	// Keyword 是更新规则的第一条匹配表达式兼容字段。
	Keyword string `json:"keyword"`
	// Expressions 是更新规则的多个匹配表达式。
	Expressions []string `json:"expressions"`
	// MatchType 是更新规则的 contains 或 regexp 匹配模式。
	MatchType string `json:"match_type"`
	// Reply 是文字回复正文。
	Reply string `json:"reply"`
	// ItemID 是可选商品标识；多选场景以 ItemIDs 为准。
	ItemID string `json:"item_id"`
	// ItemIDs 是关联商品标识集合；空集合表示账号级回复。
	ItemIDs []string `json:"item_ids"`
	// Type 是 text 或 image 回复类型。
	Type string `json:"type"`
	// ImageURL 是图片回复地址。
	ImageURL string `json:"image_url"`
	// LibraryImageID 是图片库图片主键；与 image_url 互斥，0 或省略表示未使用图片库。
	LibraryImageID int64 `json:"library_image_id,omitempty"`
	// NotifyManual 表示命中本规则时通知人工客服并让会话进入人工介入暂停窗口；省略视为 false。
	NotifyManual bool `json:"notify_manual"`
}

// itemReplyRequest 是指定商品回复写入请求 DTO。
type itemReplyRequest struct {
	// ReplyContent 是商品命中后的回复正文。
	ReplyContent string `json:"reply_content"`
}

// itemFallbackRequest 是启用、文本和一次性范围明确分离的商品兜底写入请求。
type itemFallbackRequest struct {
	// Enabled 控制商品兜底自动回复开关。
	Enabled bool `json:"enabled"`
	// ReplyContent 是文字模板；六个井号作为独立消息分隔符。
	ReplyContent string `json:"reply_content"`
}

// messageFilterRequest 是单一过滤动作的写入请求。
type messageFilterRequest struct {
	// CookieID 是规则所属账号。
	CookieID string `json:"cookie_id"`
	// Keyword 是不区分大小写的包含匹配词。
	Keyword string `json:"keyword"`
	// Action 仅允许 skip_reply 或 skip_notify。
	Action keywords.MessageFilterAction `json:"action"`
	// Enabled 控制规则是否生效。
	Enabled bool `json:"enabled"`
}

// messageFilterWriteRequest 为更新接口提供完整字段，并在每次保存时核对账号归属。
type messageFilterWriteRequest struct {
	// CookieID 是过滤规则当前所属账号。
	CookieID string `json:"cookie_id"`
	// Keyword 是忽略大小写的子串过滤词。
	Keyword string `json:"keyword"`
	// Action 只能指定跳过回复或通知之一。
	Action keywords.MessageFilterAction `json:"action"`
	// Enabled 表示当前动作是否生效。
	Enabled bool `json:"enabled"`
}

// mountKeywordsReal 注册关键词回复兼容路由。
func (s *Server) mountKeywordsReal(r chi.Router) {
	r.Get("/keywords/{cid}", s.listKeywords)
	r.Post("/keywords/{cid}", s.addKeyword)
	r.Get("/keywords-with-item-id/{cid}", s.listKeywordsWithItemID)
	r.Post("/keywords-with-item-id/{cid}", s.addKeywordWithItemID)
	r.Get("/keywords-with-type/{cid}", s.listKeywordsWithType)
	r.Put("/keywords-with-type/{cid}/{id}", s.updateKeywordByID)
	r.Delete("/keywords-with-type/{cid}/{id}", s.deleteKeywordByID)
	r.Delete("/keywords/{cid}/{index}", s.deleteKeyword)
}

// keywordApplication 返回关键词回复应用服务；具体依赖由 Server 统一装配。
func (s *Server) keywordApplication() KeywordsPort {
	return s.applicationServiceSet().keywords
}

// keywordUserID 从认证上下文读取当前用户，不读取任何账号凭证。
func keywordUserID(w http.ResponseWriter, r *http.Request) (int64, bool) {
	// session 是认证中间件注入的当前用户会话。
	session := auth.SessionFromContext(r.Context())
	if session == nil {
		writeErr(w, http.StatusUnauthorized, "未授权访问")
		return 0, false
	}
	return session.UserID, true
}

// writeKeywordError 将应用层错误映射为现有关键词接口的 HTTP 语义。
func writeKeywordError(w http.ResponseWriter, err error, fallback string) {
	if err == nil {
		return
	}
	// validationErr 是可安全展示给调用方的参数校验提示。
	var validationErr *keywords.ValidationError
	if errors.As(err, &validationErr) {
		writeErr(w, http.StatusBadRequest, validationErr.Error())
		return
	}
	switch {
	case errors.Is(err, keywords.ErrForbidden):
		writeErr(w, http.StatusForbidden, "无权限操作该账号")
	case errors.Is(err, keywords.ErrNotFound):
		writeErr(w, http.StatusNotFound, "关键字不存在")
	case errors.Is(err, keywords.ErrInvalidInput):
		writeErr(w, http.StatusBadRequest, "请求参数无效")
	default:
		writeErr(w, http.StatusInternalServerError, fallback)
	}
}

// listKeywords 返回兼容的基础关键词响应。
func (s *Server) listKeywords(w http.ResponseWriter, r *http.Request) {
	// cookieID 是路由中的账号标识。
	cookieID := chi.URLParam(r, "cid")
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// rows 保存应用层查询结果。
	rows, err := s.keywordApplication().List(r.Context(), userID, cookieID)
	if err != nil {
		writeKeywordError(w, err, "查询失败")
		return
	}
	// result 保存 HTTP 基础响应，隐藏数据库模型和内部字段。
	result := make([]keywordBasicResponse, 0, len(rows))
	// row 是当前待映射的关键词规则。
	for _, row := range rows {
		result = append(result, keywordBasicResponse{Keyword: row.Keyword, Expressions: row.Expressions, MatchType: row.MatchType, Reply: row.Reply})
	}
	writeJSON(w, http.StatusOK, result)
}

// listKeywordsWithItemID 返回带商品范围的兼容关键词响应。
func (s *Server) listKeywordsWithItemID(w http.ResponseWriter, r *http.Request) {
	// cookieID 是路由中的账号标识。
	cookieID := chi.URLParam(r, "cid")
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// rows 保存应用层查询结果。
	rows, err := s.keywordApplication().List(r.Context(), userID, cookieID)
	if err != nil {
		writeKeywordError(w, err, "查询失败")
		return
	}
	// result 保存带商品字段的 HTTP 响应。
	result := make([]keywordItemResponse, 0, len(rows))
	// row 是当前待映射的关键词规则。
	for _, row := range rows {
		result = append(result, keywordItemResponse{Keyword: row.Keyword, Expressions: row.Expressions, MatchType: row.MatchType, Reply: row.Reply, ItemID: row.ItemID})
	}
	writeJSON(w, http.StatusOK, result)
}

// listKeywordsWithType 返回支持 text/image 类型的兼容响应。
func (s *Server) listKeywordsWithType(w http.ResponseWriter, r *http.Request) {
	// cookieID 是路由中的账号标识。
	cookieID := chi.URLParam(r, "cid")
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// rows 保存应用层查询结果。
	rows, err := s.keywordApplication().List(r.Context(), userID, cookieID)
	if err != nil {
		writeKeywordError(w, err, "查询失败")
		return
	}
	// result 保存带类型字段的 HTTP 响应。
	result := make([]keywordTypedResponse, 0, len(rows))
	// row 是当前待映射的关键词规则。
	for _, row := range rows {
		result = append(result, keywordTypedResponse{ID: row.ID, Keyword: row.Keyword, Expressions: row.Expressions, MatchType: row.MatchType, Reply: row.Reply, ItemID: row.ItemID, ItemIDs: keywords.SplitItemIDs(row.ItemID), Type: row.Type, ImageURL: row.ImageURL, LibraryImageID: row.LibraryImageID, NotifyManual: row.NotifyManual})
	}
	writeJSON(w, http.StatusOK, result)
}

// addKeyword 创建一条普通文字关键词规则。
func (s *Server) addKeyword(w http.ResponseWriter, r *http.Request) {
	// cookieID 是路由中的账号标识。
	cookieID := chi.URLParam(r, "cid")
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// request 是普通关键词请求 DTO。
	var request keywordRequest
	// err 表示请求 JSON 解码失败。
	if err := decodeJSON(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "keyword 必填")
		return
	}
	// _, err 表示创建操作的结果；ID 对兼容响应不向客户端暴露。
	if _, err := s.keywordApplication().Add(r.Context(), userID, cookieID, keywords.Draft{Keyword: request.Keyword, Expressions: request.Expressions, MatchType: request.MatchType, Reply: request.Reply, Type: "text"}); err != nil {
		writeKeywordError(w, err, "添加失败")
		return
	}
	writeJSON(w, http.StatusOK, operationResponse{Success: true})
}

// addKeywordWithItemID 创建或批量替换带商品范围的关键词规则。
func (s *Server) addKeywordWithItemID(w http.ResponseWriter, r *http.Request) {
	// cookieID 是路由中的账号标识。
	cookieID := chi.URLParam(r, "cid")
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// request 是单项或批量关键词请求 DTO。
	var request keywordBatchRequest
	// err 表示请求 JSON 解码失败。
	if err := decodeJSON(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if request.Keywords != nil {
		// drafts 保存经过应用服务校验的批量关键词输入。
		drafts := make([]keywords.Draft, 0, len(*request.Keywords))
		// item 是当前待转换的批量请求项。
		for _, item := range *request.Keywords {
			drafts = append(drafts, keywords.Draft{Keyword: item.Keyword, Expressions: item.Expressions, MatchType: item.MatchType, Reply: item.Reply, ItemID: item.ItemID, ItemIDs: item.ItemIDs, Type: item.Type, ImageURL: item.ImageURL, LibraryImageID: item.LibraryImageID, NotifyManual: item.NotifyManual})
		}
		// err 表示批量替换规则的应用服务错误。
		if err := s.keywordApplication().Replace(r.Context(), userID, cookieID, drafts); err != nil {
			writeKeywordError(w, err, "保存失败")
			return
		}
		writeJSON(w, http.StatusOK, operationResponse{Success: true})
		return
	}
	// id 是新建规则的持久化标识；兼容响应保留该字段。
	id, err := s.keywordApplication().Add(r.Context(), userID, cookieID, keywords.Draft{Keyword: request.Keyword, Expressions: request.Expressions, MatchType: request.MatchType, Reply: request.Reply, ItemID: request.ItemID, ItemIDs: request.ItemIDs, Type: request.Type, ImageURL: request.ImageURL, LibraryImageID: request.LibraryImageID, NotifyManual: request.NotifyManual})
	if err != nil {
		writeKeywordError(w, err, "添加失败")
		return
	}
	writeJSON(w, http.StatusOK, mutationIDResponse{Success: true, ID: id})
}

// updateKeywordByID 按关键词 ID 更新 text/image 规则。
func (s *Server) updateKeywordByID(w http.ResponseWriter, r *http.Request) {
	// cookieID 是路由中的账号标识。
	cookieID := chi.URLParam(r, "cid")
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// id 是路由中的关键词持久化标识。
	id, parseErr := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if parseErr != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "无效关键词ID")
		return
	}
	// request 是关键词更新请求 DTO。
	var request keywordUpdateRequest
	// err 表示请求 JSON 解码失败。
	if err := decodeJSON(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "keyword 必填")
		return
	}
	// updateErr 表示应用层按商品范围字段更新规则的结果。
	updateErr := s.keywordApplication().Update(r.Context(), userID, cookieID, id, keywords.Draft{Keyword: request.Keyword, Expressions: request.Expressions, MatchType: request.MatchType, Reply: request.Reply, ItemID: request.ItemID, ItemIDs: request.ItemIDs, Type: request.Type, ImageURL: request.ImageURL, LibraryImageID: request.LibraryImageID, NotifyManual: request.NotifyManual})
	if updateErr != nil {
		writeKeywordError(w, updateErr, "保存失败")
		return
	}
	writeJSON(w, http.StatusOK, operationResponse{Success: true})
}

// deleteKeywordByID 按持久化 ID 删除关键词规则。
func (s *Server) deleteKeywordByID(w http.ResponseWriter, r *http.Request) {
	// cookieID 是路由中的账号标识。
	cookieID := chi.URLParam(r, "cid")
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// id 是路由中的关键词持久化标识。
	id, parseErr := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if parseErr != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "无效关键词ID")
		return
	}
	// deleteErr 表示应用层删除结果。
	deleteErr := s.keywordApplication().DeleteByID(r.Context(), userID, cookieID, id)
	if deleteErr != nil {
		writeKeywordError(w, deleteErr, "关键字不存在")
		return
	}
	writeJSON(w, http.StatusOK, operationResponse{Success: true})
}

// deleteKeyword 按兼容的零基索引删除关键词规则。
func (s *Server) deleteKeyword(w http.ResponseWriter, r *http.Request) {
	// cookieID 是路由中的账号标识。
	cookieID := chi.URLParam(r, "cid")
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// index 是按关键词 ID 顺序解释的零基索引。
	index, parseErr := strconv.Atoi(chi.URLParam(r, "index"))
	if parseErr != nil {
		index = -1
	}
	// deleteErr 表示应用层删除结果。
	deleteErr := s.keywordApplication().DeleteByIndex(r.Context(), userID, cookieID, index)
	if deleteErr != nil {
		writeKeywordError(w, deleteErr, "关键字不存在")
		return
	}
	writeJSON(w, http.StatusOK, operationResponse{Success: true})
}

// mountItemRepliesReal 注册指定商品回复兼容路由。
func (s *Server) mountItemRepliesReal(r chi.Router) {
	r.Get("/itemReplays", s.listItemReplies)
	r.Get("/item-reply/{cookie_id}/{item_id}", s.getItemReply)
	r.Put("/item-reply/{cookie_id}/{item_id}", s.setItemReply)
	r.Delete("/item-reply/{cookie_id}/{item_id}", s.deleteItemReply)
}

// listItemReplies 返回当前用户全部账号的指定商品回复。
func (s *Server) listItemReplies(w http.ResponseWriter, r *http.Request) {
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// rows 保存应用层商品回复结果。
	rows, err := s.keywordApplication().ListItemReplies(r.Context(), userID)
	if err != nil {
		// 兼容历史接口：列表查询失败仍返回空列表和 200。
		writeJSON(w, http.StatusOK, []itemReplyResponse{})
		return
	}
	// result 保存 HTTP 商品回复响应。
	result := make([]itemReplyResponse, 0, len(rows))
	// row 是当前待映射的商品回复。
	for _, row := range rows {
		result = append(result, itemReplyResponse{ItemID: row.ItemID, CookieID: row.CookieID, ReplyContent: row.ReplyContent})
	}
	writeJSON(w, http.StatusOK, result)
}

// getItemReply 返回指定商品回复；缺失时保持历史空正文响应。
func (s *Server) getItemReply(w http.ResponseWriter, r *http.Request) {
	// cookieID 是路由中的账号标识。
	cookieID := chi.URLParam(r, "cookie_id")
	// itemID 是路由中的商品标识。
	itemID := chi.URLParam(r, "item_id")
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// row 保存应用层商品回复结果。
	row, err := s.keywordApplication().GetItemReply(r.Context(), userID, cookieID, itemID)
	if errors.Is(err, keywords.ErrNotFound) {
		writeJSON(w, http.StatusOK, itemReplyResponse{ReplyContent: ""})
		return
	}
	if err != nil {
		writeKeywordError(w, err, "查询失败")
		return
	}
	writeJSON(w, http.StatusOK, itemReplyResponse{ItemID: row.ItemID, CookieID: row.CookieID, ReplyContent: row.ReplyContent})
}

// setItemReply 覆盖指定商品回复。
func (s *Server) setItemReply(w http.ResponseWriter, r *http.Request) {
	// cookieID 是路由中的账号标识。
	cookieID := chi.URLParam(r, "cookie_id")
	// itemID 是路由中的商品标识。
	itemID := chi.URLParam(r, "item_id")
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// request 是指定商品回复请求 DTO。
	var request itemReplyRequest
	// err 表示请求 JSON 解码失败。
	if err := decodeJSON(r, &request); err != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	// err 表示应用层写入结果。
	if err := s.keywordApplication().SetItemReply(r.Context(), userID, cookieID, itemID, request.ReplyContent); err != nil {
		writeKeywordError(w, err, "保存失败")
		return
	}
	writeJSON(w, http.StatusOK, operationResponse{Success: true})
}

// deleteItemReply 删除指定商品回复。
func (s *Server) deleteItemReply(w http.ResponseWriter, r *http.Request) {
	// cookieID 是路由中的账号标识。
	cookieID := chi.URLParam(r, "cookie_id")
	// itemID 是路由中的商品标识。
	itemID := chi.URLParam(r, "item_id")
	// userID 是当前认证用户标识。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// err 表示应用层删除结果。
	if err := s.keywordApplication().DeleteItemReply(r.Context(), userID, cookieID, itemID); err != nil {
		writeKeywordError(w, err, "删除失败")
		return
	}
	writeJSON(w, http.StatusOK, operationResponse{Success: true})
}

// itemFallbackResponse 是一个商品的一次性回复配置响应。
type itemFallbackResponse struct {
	// CookieID、ItemID 是唯一商品配置键。
	CookieID string `json:"cookie_id"`
	ItemID   string `json:"item_id"`
	// Enabled 表示商品兜底配置是否启用。
	Enabled bool `json:"enabled"`
	// ReplyContent 是原始多段文字模板。
	ReplyContent string `json:"reply_content"`
}

// itemFallbackPendingResponse 只返回人工核对需要的定位与进度，不包含消息正文。
type itemFallbackPendingResponse struct {
	// ID 是未知发送账本主键。
	ID int64 `json:"id"`
	// CookieID、ChatID、ItemID 用于在闲鱼中定位本次发送。
	CookieID string `json:"cookie_id"`
	ChatID   string `json:"chat_id"`
	ItemID   string `json:"item_id"`
	// SegmentsSent、SegmentCount 表示已确认与总文字段数。
	SegmentsSent int `json:"segments_sent"`
	SegmentCount int `json:"segment_count"`
	// TemplateChanged 提醒用户规则正文已变化，核对前不可续发。
	TemplateChanged bool `json:"template_changed"`
}

// itemFallbackPendingRequest 只允许提交人工核对后的已送达结论。
type itemFallbackPendingRequest struct {
	// ConfirmedSent 为真表示已在闲鱼聊天中核实送达；否则只允许后续新消息续发。
	ConfirmedSent bool `json:"confirmed_sent"`
}

// listItemFallbacks 列出当前用户账号的商品兜底配置。
func (s *Server) listItemFallbacks(w http.ResponseWriter, r *http.Request) {
	// userID、ok 保存当前认证用户及鉴权是否通过。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// rows、err 保存当前用户账号范围的商品兜底规则及查询错误。
	rows, err := s.keywordApplication().ListItemFallbacks(r.Context(), userID, r.URL.Query().Get("cookie_id"))
	if err != nil {
		writeKeywordError(w, err, "查询失败")
		return
	}
	// result 保存不包含数据库状态和发送台账的配置 DTO。
	result := make([]itemFallbackResponse, 0, len(rows))
	// row 是当前已经通过用户所有权筛选的商品回复规则。
	for _, row := range rows {
		result = append(result, itemFallbackResponse{CookieID: row.CookieID, ItemID: row.ItemID, Enabled: row.Enabled, ReplyContent: row.ReplyContent})
	}
	writeJSON(w, http.StatusOK, result)
}

// saveItemFallback 创建或更新账号下指定商品的独立兜底规则。
func (s *Server) saveItemFallback(w http.ResponseWriter, r *http.Request) {
	// userID、ok 保存当前认证用户及鉴权是否通过。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// cookieID、itemID 是本次请求路由指定的规则所有者与商品。
	cookieID, itemID := chi.URLParam(r, "cookie_id"), chi.URLParam(r, "item_id")
	// request 是严格解码后的商品兜底配置。
	var request itemFallbackRequest
	// decodeErr 表示配置 JSON 不符合具名 DTO 格式。
	if decodeErr := decodeJSON(r, &request); decodeErr != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	// rule 保存本次写入的单商品配置草稿。
	rule := keywords.ItemFallback{CookieID: cookieID, ItemID: itemID, Enabled: request.Enabled, ReplyContent: request.ReplyContent}
	// saveErr 保存经应用层再次校验账号归属后的持久化错误。
	if saveErr := s.keywordApplication().SaveItemFallback(r.Context(), userID, rule); saveErr != nil {
		writeKeywordError(w, saveErr, "保存失败")
		return
	}
	writeJSON(w, http.StatusOK, operationResponse{Success: true})
}

// deleteItemFallback 删除当前用户指定商品的兜底配置，不清除已有一次性保护记录。
func (s *Server) deleteItemFallback(w http.ResponseWriter, r *http.Request) {
	// userID、ok 保存当前认证用户及鉴权是否通过。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// deleteErr 保存用户归属检查与商品兜底配置删除结果。
	if deleteErr := s.keywordApplication().DeleteItemFallback(r.Context(), userID, chi.URLParam(r, "cookie_id"), chi.URLParam(r, "item_id")); deleteErr != nil {
		writeKeywordError(w, deleteErr, "删除失败")
		return
	}
	writeJSON(w, http.StatusOK, operationResponse{Success: true})
}

// listItemFallbackPending 返回本人未知商品兜底投递的分页前摘要；不会读取或重发消息正文。
func (s *Server) listItemFallbackPending(w http.ResponseWriter, r *http.Request) {
	// userID、ok 保存当前认证用户及鉴权是否通过。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// rows、queryErr 保存限定账号范围的非正文核对摘要及读取错误。
	rows, queryErr := s.keywordApplication().ListItemFallbackPending(r.Context(), userID, r.URL.Query().Get("cookie_id"))
	if queryErr != nil {
		writeKeywordError(w, queryErr, "查询待核对记录失败")
		return
	}
	// result 是只用于定位账号、会话、商品和已确认段数的具名 DTO。
	result := make([]itemFallbackPendingResponse, 0, len(rows))
	// row 是当前通过用户所有权筛选的未知投递摘要。
	for _, row := range rows {
		result = append(result, itemFallbackPendingResponse{
			ID: row.ID, CookieID: row.CookieID, ChatID: row.ChatID, ItemID: row.ItemID,
			SegmentsSent: row.SegmentsSent, SegmentCount: row.SegmentCount, TemplateChanged: row.TemplateChanged,
		})
	}
	writeJSON(w, http.StatusOK, result)
}

// resolveItemFallbackPending 保存用户已核对的平台结果；未送达时也不在此请求里发送。
func (s *Server) resolveItemFallbackPending(w http.ResponseWriter, r *http.Request) {
	// userID、ok 保存当前认证用户及鉴权是否通过。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// id、parseErr 保存待核对账本主键及其路由解析错误。
	id, parseErr := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if parseErr != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "待核对记录标识无效")
		return
	}
	// request 是用户明确确认的平台送达事实。
	var request itemFallbackPendingRequest
	// decodeErr 拒绝不符合具名请求 DTO 的 JSON。
	if decodeErr := decodeJSON(r, &request); decodeErr != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	// resolveErr 保存仅改变本地发送保护状态的核对结果。
	if resolveErr := s.keywordApplication().ResolveItemFallbackPending(r.Context(), userID, id, request.ConfirmedSent); resolveErr != nil {
		writeKeywordError(w, resolveErr, "解除待核对保护失败")
		return
	}
	writeJSON(w, http.StatusOK, operationResponse{Success: true})
}

// messageFilterResponse 返回过滤规则的具名、安全 UI 字段。
type messageFilterResponse struct {
	// ID 是规则稳定主键。
	ID int64 `json:"id"`
	// CookieID 是过滤规则所属账号。
	CookieID string `json:"cookie_id"`
	// Keyword、Action、Enabled 是过滤条件与明确动作。
	Keyword string                       `json:"keyword"`
	Action  keywords.MessageFilterAction `json:"action"`
	Enabled bool                         `json:"enabled"`
}

// listMessageFilters 返回当前用户的过滤规则；账号筛选为空时列出其所有账号。
func (s *Server) listMessageFilters(w http.ResponseWriter, r *http.Request) {
	// userID、ok 保存当前认证用户及鉴权是否通过。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// rows、queryErr 保存当前用户的过滤规则及数据库错误。
	rows, queryErr := s.keywordApplication().ListMessageFilters(r.Context(), userID, r.URL.Query().Get("cookie_id"))
	if queryErr != nil {
		writeKeywordError(w, queryErr, "查询失败")
		return
	}
	// result 保存不含正文投递历史的规则 DTO。
	result := make([]messageFilterResponse, 0, len(rows))
	// row 是当前所属用户已经校验过的过滤规则。
	for _, row := range rows {
		result = append(result, messageFilterResponse{ID: row.ID, CookieID: row.CookieID, Keyword: row.Keyword, Action: row.Action, Enabled: row.Enabled})
	}
	writeJSON(w, http.StatusOK, result)
}

// saveMessageFilter 创建或更新指定账号的单用途过滤条件。
func (s *Server) saveMessageFilter(w http.ResponseWriter, r *http.Request) {
	// userID、ok 保存当前认证用户及鉴权是否通过。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// request 是严格解码后的账号过滤配置。
	var request messageFilterRequest
	// decodeErr 表示过滤规则 JSON 不是合法 DTO。
	if decodeErr := decodeJSON(r, &request); decodeErr != nil {
		writeErr(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	// id、parseErr 保存可选主键；缺失为新建，格式错误在校验前拒绝。
	var id int64
	// rawID 是更新路由中的可选十进制主键。
	if rawID := chi.URLParam(r, "id"); rawID != "" {
		// parseID、parseErr 保存主键转换结果与无效路径原因。
		parseID, parseErr := strconv.ParseInt(rawID, 10, 64)
		if parseErr != nil || parseID <= 0 {
			writeErr(w, http.StatusBadRequest, "过滤规则标识无效")
			return
		}
		id = parseID
	}
	// row、saveErr 保存过滤规则服务端回读与写入错误。
	row, saveErr := s.keywordApplication().SaveMessageFilter(r.Context(), userID, keywords.MessageFilter{ID: id, CookieID: request.CookieID, Keyword: request.Keyword, Action: request.Action, Enabled: request.Enabled})
	if saveErr != nil {
		writeKeywordError(w, saveErr, "保存失败")
		return
	}
	writeJSON(w, http.StatusOK, messageFilterResponse{ID: row.ID, CookieID: row.CookieID, Keyword: row.Keyword, Action: row.Action, Enabled: row.Enabled})
}

// deleteMessageFilter 删除当前用户的一条过滤规则。
func (s *Server) deleteMessageFilter(w http.ResponseWriter, r *http.Request) {
	// userID、ok 保存当前认证用户及鉴权是否通过。
	userID, ok := keywordUserID(w, r)
	if !ok {
		return
	}
	// id、parseErr 保存待删除规则主键。
	id, parseErr := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
	if parseErr != nil || id <= 0 {
		writeErr(w, http.StatusBadRequest, "过滤规则标识无效")
		return
	}
	// deleteErr 保存用户归属校验后的过滤规则删除错误。
	if deleteErr := s.keywordApplication().DeleteMessageFilter(r.Context(), userID, id); deleteErr != nil {
		writeKeywordError(w, deleteErr, "删除失败")
		return
	}
	writeJSON(w, http.StatusOK, operationResponse{Success: true})
}
