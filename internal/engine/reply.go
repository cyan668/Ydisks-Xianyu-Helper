// reply.go 编排自动回复。商品首次回复独立尝试，常规回复依次检查关键词、Agent、AI、旧商品回复、商品兜底和账号默认回复。

package engine

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"xianyu-go/internal/db"
	"xianyu-go/internal/xianyu/ws"
)

// errOnceReplyNotClaimed 表示一次性回复的投递权不可领取（已发送、发送中或结果待核对），本次没有向买家发送任何内容。
var errOnceReplyNotClaimed = errors.New("一次性回复投递权不可领取")

// ReplyResult 回复结果。
type ReplyResult struct {
	Text     string // 文本回复（可空）
	ImageURL string // 图片回复（可空）
	// LibraryImageID 是图片库图片主键（0 表示未使用）；与 ImageURL 互斥，发送时由聊天应用读取字节并走统一上传链路。
	LibraryImageID int64
	Source         string // 回复来源：API/关键词/AI/默认
	Skip           bool   // true 表示匹配到空回复，不发送任何内容
	ReplyOnce      bool   // 默认回复与商品首次回复使用，发送状态由 Handle 持久化
	// onceRecords 是 ReplyOnce 回复使用的投递记录仓储；为空时使用账号默认回复记录。
	onceRecords onceRecordStore
	// AutoPriceQuote 是 AI 已明确承诺且通过价格边界校验的可执行报价。
	AutoPriceQuote *AIPriceQuoteProposal
	// ItemFallback 表示只在常规回复均未命中时运行商品兜底。
	ItemFallback bool
	// RuleSnapshot 保存触发时商品规则原文，防止新旧回复内容跨版本续发。
	RuleSnapshot string
	// FallbackSegments 是按已核实分隔符拆分、逐段发送的兜底文字。
	FallbackSegments []string
	// NotifyManual 表示关键词或 AI 要求通知人工客服，并按账号设置暂停会话。
	NotifyManual bool
	// NotifyTrigger 是 NotifyManual 的触发来源（ManualTriggerKeyword 或 ManualTriggerAI）；为空按关键词处理。
	NotifyTrigger string
	// Persist 是回复确认可以发送（本轮未被新消息顶替、已提交）之后、发送之前执行的本地持久化，例如保存 AI 对话历史。
	// 被顶替而放弃发送的回复不会执行它，所以被中断的生成不会在历史里留下“已回答”的记录。返回错误则不发送回复。
	Persist func(ctx context.Context) error
}

// hasImage 判断回复是否携带图片（URL 或图片库图片），用于一次性投递记录的分段领取。
func (r *ReplyResult) hasImage() bool {
	return r.ImageURL != "" || r.LibraryImageID > 0
}

// onceRecordStore 是“每个会话只投递一次”回复的持久化端口，由账号默认回复和商品首次回复各自实现。
type onceRecordStore interface {
	// ClaimRecord 原子领取投递权；返回的记录携带已成功的分段。
	ClaimRecord(ctx context.Context, cookieID, chatID string, needsText, needsImage bool) (db.DefaultReplyRecord, bool, error)
	// MarkPartSent 标记 text 或 image 分段已被平台确认。
	MarkPartSent(ctx context.Context, cookieID, chatID, part string) error
	// MarkRecordSent 标记完整回复投递完成。
	MarkRecordSent(ctx context.Context, cookieID, chatID string) error
	// MarkRecordFailed 标记确定未送达，允许后续重试。
	MarkRecordFailed(ctx context.Context, cookieID, chatID, message string) error
	// MarkRecordUncertain 隔离结果不确定的投递，禁止自动重发。
	MarkRecordUncertain(ctx context.Context, cookieID, chatID, message string) error
}

// AIPriceQuoteProposal 是等待回复发送成功后绑定到会话的 AI 报价。
type AIPriceQuoteProposal struct {
	// PriceCents 是以分为单位的单件成交报价；订单执行时按已知购买数量折算总价。
	PriceCents int64
}

// aiQuoteValidity 是 AI 报价从成功发送开始允许自动应用到新订单的时长。
const aiQuoteValidity = 30 * time.Minute

// replyRecordPersistTimeout 是发送结果不确定时写入隔离状态允许使用的最长时间。
const replyRecordPersistTimeout = 5 * time.Second

// APIReplier 外部 Agent 回复（优先级2，位于关键词之后、AI 之前）。返回 nil 表示不接手，由后续规则回复。
// 实现方一旦接手并自行发送，应返回 Skip=true 的结果，避免后续规则重复回复；生产实现见 AgentReplier。
type APIReplier interface {
	Reply(ctx context.Context, m ChatMessage) (*ReplyResult, error)
}

// AIReplier AI 回复（优先级3）。返回 nil 表示无回复。
type AIReplier interface {
	Reply(ctx context.Context, m ChatMessage) (*ReplyResult, error)
}

// ReplyMessage 是引擎生成并交给聊天应用的一条完整回复消息。
type ReplyMessage struct {
	// ObservedAt 保留买家消息原始接纳时间，手动恢复不允许旧生成结果补发。
	ObservedAt int64
	// Generative 区分 Agent/AI 与固定规则，供发送端按最新接管范围拦截。
	Generative bool
	// AccountID 是回复所属账号标识。
	AccountID string
	// ChatID 是目标聊天会话标识。
	ChatID string
	// ToUserID 是回复接收方的平台用户标识。
	ToUserID string
	// Text 是可选的文字回复。
	Text string
	// ImageURL 是可选的来源图片地址；上传和尺寸处理由聊天应用完成。
	ImageURL string
	// LibraryImageID 是可选的图片库图片主键；与 ImageURL 互斥，读取、上传和尺寸处理由聊天应用完成。
	LibraryImageID int64
}

// ReplySendResult 是聊天应用投递完整回复后的分段确认结果。
type ReplySendResult struct {
	// ImageSent 表示图片已由平台确认接收。
	ImageSent bool
	// TextSent 表示文字已由平台确认接收。
	TextSent bool
	// Uncertain 表示平台动作可能已经发生，调用方不得安全重试。
	Uncertain bool
}

// ReplyDelivery 是回复服务使用的完整消息投递端口。
type ReplyDelivery interface {
	// SendReply 发送完整回复；实现方负责复用消息页面的图片上传和文字发送规则。
	SendReply(ctx context.Context, message ReplyMessage) (ReplySendResult, error)
}

// ReplyService 单账号回复服务。
type ReplyService struct {
	cookieID string
	store    *db.Store
	api      APIReplier // 可为 nil
	ai       AIReplier  // 可为 nil
	// delivery 是生产自动回复使用的聊天应用完整消息发送端口。
	delivery ReplyDelivery
	logger   *slog.Logger
	// manualTakeover 在账号构造时注入，补充实时人工标记和转人工通知去重；会话暂停状态由数据库维护。
	manualTakeover *manualTakeoverTracker
	// manualRequests 返回当前业务处理器，用于发送“买家请求人工客服”通知；为空或处理器未实现端口时只记录日志。
	manualRequests func() Handler
	// turns 合并买家的分段消息并保证同一会话同一时刻只有一个回复轮次；零值可用，生命周期与回复服务一致。
	turns replyTurnCoordinator
}

// chatUnansweredHandler 是业务处理器可选实现的“买家消息未回复”上报端口。
type chatUnansweredHandler interface {
	// ReportUnanswered 接收没有任何自动回复的买家消息标识；实现不得阻塞回复链路做外部网络请求。
	ReportUnanswered(ctx context.Context, request ChatManualRequest) error
}

// reportUnanswered 把未命中任何回复的会话交给可选端口；上报失败只记录日志。
func (r *ReplyService) reportUnanswered(ctx context.Context, m ChatMessage) {
	if strings.TrimSpace(m.ChatID) == "" || r.manualRequests == nil {
		return
	}
	// gate、err 再核验生成期间的人工接管，避免向运营端上报一条已经接手的消息。
	gate, err := readReplyGateWithTracker(ctx, r.store, r.manualTakeover, r.cookieID, m.ChatID, m.ObservedAt)
	if err != nil || gate.skipGenerative() || m.Turn.Superseded() {
		return
	}
	// reporter、supported 是可选上报端口及其实现判断。
	reporter, supported := r.manualRequests().(chatUnansweredHandler)
	if !supported {
		return
	}
	// err 是上报失败原因。
	if err := reporter.ReportUnanswered(ctx, ChatManualRequest{AccountID: r.cookieID, ChatID: m.ChatID, BuyerID: m.SenderUserID, ItemID: m.ItemID}); err != nil {
		r.logger.WarnContext(ctx, "上报买家消息未回复失败", "err", err)
	}
}

// NewReplyService 构造。
func NewReplyService(cookieID string, store *db.Store, delivery ReplyDelivery,
	api APIReplier, ai AIReplier, logger *slog.Logger) *ReplyService {
	return newReplyService(cookieID, store, delivery, api, ai, logger)
}

// newReplyService 统一构造回复解析和完整消息投递依赖。
func newReplyService(cookieID string, store *db.Store, delivery ReplyDelivery, api APIReplier, ai AIReplier, logger *slog.Logger) *ReplyService {
	if logger == nil {
		logger = slog.Default()
	}
	// service 保存统一装配的回复解析、状态存储和消息投递端口。
	service := &ReplyService{
		cookieID: cookieID,
		store:    store,
		api:      api,
		ai:       ai,
		delivery: delivery,
		logger:   logger.With("account", cookieID, "subsys", "reply"),
	}
	return service
}

// enqueueIncoming 登记一条刚到达的买家消息，供随后的回复轮次合并；同时顶替该会话尚未提交的回复生成。
func (r *ReplyService) enqueueIncoming(m ChatMessage) {
	r.turns.enqueue(m)
}

// discardPending 丢弃会话全部等待合并的买家消息并顶替未提交的回复生成；人工已经回复或消息不应自动回复时调用。
func (r *ReplyService) discardPending(chatID string) {
	r.turns.discard(chatID)
}

// mergeWindow 返回账号配置的合并等待时长：买家最后一条消息之后安静这么久才开始回复。
// 没有存储或账号行缺失时回退到 MessageDebounceDelay；读取失败时按默认秒数并记录告警，不阻断消息处理。
func (r *ReplyService) mergeWindow(ctx context.Context) time.Duration {
	if r == nil || r.store == nil || r.store.Cookies == nil {
		return MessageDebounceDelay
	}
	// seconds、err 是账号配置的合并等待秒数（已归一化到 1–10）及读取错误。
	seconds, err := r.store.Cookies.GetReplyMergeSeconds(ctx, r.cookieID)
	if errors.Is(err, db.ErrNotFound) {
		return MessageDebounceDelay
	}
	if err != nil {
		r.logger.WarnContext(ctx, "读取合并等待秒数失败，使用默认值", "err", err)
		return time.Duration(db.DefaultReplyMergeSeconds) * time.Second
	}
	return time.Duration(seconds) * time.Second
}

// HandleBatch 为会话开始一个回复轮次：把等待合并的全部买家消息合成一条交给回复链。
// 轮次进行中又有新消息到达时，尚未提交的生成会被取消，消息留给下一轮合并重发；没有等待消息时直接返回。
// 账号停止导致等待旧轮次被取消时返回 nil，不视为失败。
func (r *ReplyService) HandleBatch(ctx context.Context, chatID string) error {
	// turn、parts、err 是新开始的回复轮次、本轮拍下的买家消息及等待旧轮次退出时的错误。
	turn, parts, err := r.turns.begin(ctx, chatID)
	if err != nil || turn == nil {
		return nil
	}
	defer turn.finish()
	// batch 只携带快照，实际正文在剔除被过滤或冷却的消息后合并一次。
	batch := parts[len(parts)-1]
	batch.Parts, batch.Turn = parts, turn
	return r.Handle(ctx, batch)
}

// Handle 将本轮逐条过滤、领取后交给官方合并回复链；直接调用沿用单条消息的原始内容。
func (r *ReplyService) Handle(ctx context.Context, m ChatMessage) (replyErr error) {
	// allowed 表示本轮仍有可回复的买家原话，prepareErr 是规则或领取的持久化错误。
	m, ctx, allowed, prepareErr := r.prepareReplyInputs(ctx, m)
	defer func() { // 无论轮次被顶替还是准备中途失败，已领取的正文都按真实发送结果收口。
		if finishErr := r.finishReplyContent(ctx); finishErr != nil { // finishErr 必须反馈未写入的投递事实。
			replyErr = errors.Join(replyErr, finishErr)
		}
	}()
	if prepareErr != nil || !allowed {
		return prepareErr
	}
	// gate、pauseErr 在常规回复前核验最新的持久化接管状态。
	gate, pauseErr := readReplyGateWithTracker(ctx, r.store, r.manualTakeover, r.cookieID, m.ChatID, m.ObservedAt)
	if pauseErr != nil {
		return pauseErr
	}
	if gate.skipAll() {
		// 即使暂停全部，买家仍可请求人工；该分支不会发送规则回复。
		if res := r.keywordReply(ctx, m); res != nil && res.NotifyManual {
			r.requestManualReply(ctx, m, ManualTriggerKeyword)
		}
		r.logger.DebugContext(ctx, "人工接管期间跳过全部自动回复", "chat_id", m.ChatID)
		return nil
	}
	// greeted 表示本轮已发送商品问候，用于识别真正未答复的消息。
	greeted := r.handleItemGreeting(ctx, m)
	if err := r.checkReplyContentGeneration(ctx); err != nil { // err 仅阻止已失效、未知或无法核实的内容领取继续生成。
		if errors.Is(err, db.ErrReplyContentClaimLost) {
			return nil
		}
		return err
	}
	// 首次回复可能耗时，重新读取接管范围再决定是否调用生成服务。
	gate, pauseErr = readReplyGateWithTracker(ctx, r.store, r.manualTakeover, r.cookieID, m.ChatID, m.ObservedAt)
	if pauseErr != nil || gate.skipAll() {
		return pauseErr
	}
	// res 用于本次流程后续判断的响应
	res := r.resolveWithGate(ctx, m, gate)
	if res == nil {
		if m.Turn.Superseded() {
			r.logger.DebugContext(ctx, "回复轮次已被买家新消息顶替，旧轮次结束", "turn_id", m.Turn.ID())
			return nil
		}
		r.logger.DebugContext(ctx, "自动回复未命中任何规则，不回复")
		// 人工介入窗口内的静默是预期行为，不能当作未回复上报给 Agent。
		if !gate.skipGenerative() && !greeted {
			r.reportUnanswered(ctx, m)
		}
		return nil
	}
	if res.Skip && !res.NotifyManual {
		if m.Turn.Superseded() {
			r.logger.DebugContext(ctx, "回复轮次已被买家新消息顶替，旧轮次结束", "reply_source", res.Source)
			return nil
		}
		r.logger.DebugContext(ctx, "自动回复命中空回复规则，不发送", "reply_source", res.Source)
		return nil
	}
	// sendCtx 是提交后发送回复使用的上下文：已脱离“新消息取消”，发送中途不会因买家又发话而变成结果不确定。
	sendCtx, committed := m.Turn.Commit(ctx, false)
	if !committed {
		r.logger.InfoContext(ctx, "回复生成期间收到买家新消息，放弃本次回复，将合并后重新生成", "reply_source", res.Source, "turn_id", m.Turn.ID())
		return nil
	}
	// latestGate、gateErr 用原消息接纳时间复核人工介入，再保存生成结果或执行发送。
	latestGate, gateErr := readReplyGateWithTracker(sendCtx, r.store, r.manualTakeover, r.cookieID, m.ChatID, m.ObservedAt)
	if gateErr != nil || latestGate.skipAll() || latestGate.skipGenerative() && isGenerativeReply(res.Source) {
		return gateErr
	}
	if res.NotifyManual {
		// 先提交有效轮次并复核人工介入，再安排转人工；本条确认语不被自己的暂停拦住。
		// 仅含标记或发送失败时仍需通知，普通空回复则不触发接管。
		defer r.requestManualReply(sendCtx, m, res.NotifyTrigger)
		if res.Skip {
			return nil
		}
	}
	if res.Persist != nil {
		// persistErr 是提交后的本地持久化错误（例如保存 AI 对话历史）；失败时不发送，避免历史与买家所见不一致。
		if persistErr := res.Persist(sendCtx); persistErr != nil {
			return persistErr
		}
	}
	if res.ItemFallback {
		// fallbackErr 保留兜底检查点或单段发送失败，失败状态绝不继续进入账号默认回复覆盖链。
		if fallbackErr := r.deliverItemFallback(sendCtx, m, res); fallbackErr != nil {
			return fallbackErr
		}
		r.logger.InfoContext(ctx, "商品兜底回复已处理", "reply_source", res.Source)
		return nil
	}
	// started 是投递开始时刻，用于输出一条消息一行的回复决策摘要耗时。
	started := time.Now()
	// err 是本次回复投递失败的原因，非空时不输出成功摘要。
	if err := r.deliver(sendCtx, m, res); errors.Is(err, errOnceReplyNotClaimed) {
		// 一次性默认回复用过后本条消息实际没有任何回复，与全链路未命中按同一条件上报。
		r.logger.DebugContext(ctx, "一次性回复已使用过，本条消息不再发送", "reply_source", res.Source)
		if !gate.skipGenerative() && !greeted {
			r.reportUnanswered(ctx, m)
		}
		return nil
	} else if err != nil {
		if errors.Is(err, ErrReplyTakeover) || errors.Is(err, db.ErrReplyContentClaimLost) {
			return nil
		}
		return err
	}
	r.logger.InfoContext(ctx, "自动回复已发送", "reply_source", res.Source, "duration", time.Since(started).Round(time.Millisecond))
	return nil
}

// handleItemGreeting 在会话首条命中商品规则的消息上发送一次商品首次回复。
// 规则、记录读取或发送失败都只记录日志；一次性记录保证每个会话最多触发一次。
// 返回值仅在本次调用完成了首次回复投递时为 true。
func (r *ReplyService) handleItemGreeting(ctx context.Context, m ChatMessage) bool {
	if m.ItemID == "" || m.ChatID == "" || r.delivery == nil || r.store == nil || r.store.ItemGreetings == nil {
		return false
	}
	// rule、err 保存覆盖当前商品的已启用规则；未配置时直接返回。
	rule, err := r.store.ItemGreetings.FindEnabledForItem(ctx, r.cookieID, m.ItemID)
	if errors.Is(err, db.ErrNotFound) {
		return false
	}
	if err != nil {
		r.logger.ErrorContext(ctx, "读取商品首次回复规则失败", "err", err)
		return false
	}
	// res 保存首次回复内容，使用商品首次回复专属的一次性记录。
	res := &ReplyResult{Source: "商品首次回复", ReplyOnce: true, onceRecords: r.store.ItemGreetings}
	if strings.TrimSpace(rule.ReplyContent) != "" {
		res.Text = formatReplyWithItem(rule.ReplyContent, m)
	}
	if strings.TrimSpace(rule.ReplyImageURL) != "" {
		res.ImageURL = rule.ReplyImageURL
	}
	res.LibraryImageID = rule.ReplyLibraryImageID
	if res.Text == "" && res.ImageURL == "" && res.LibraryImageID == 0 {
		return false
	}
	// deliverErr 保存首次回复投递错误，仅记录日志不阻断后续回复。
	if deliverErr := r.deliver(ctx, m, res); errors.Is(deliverErr, errOnceReplyNotClaimed) {
		return false
	} else if deliverErr != nil {
		r.logger.ErrorContext(ctx, "商品首次回复发送失败", "err", deliverErr)
		return false
	}
	return r.delivery != nil
}

// deliver 发送一条已解析的回复：图片优先，文本随后。ReplyOnce 回复使用持久化分段状态，
// 失败时只重试尚未成功的部分；投递权不可领取时返回 errOnceReplyNotClaimed。
func (r *ReplyService) deliver(ctx context.Context, m ChatMessage, res *ReplyResult) error {
	if r.delivery == nil {
		return nil
	}
	// paused、pauseErr 防止生成回复期间到达的人工消息穿透一次性领取与投递。
	gate, pauseErr := readReplyGateWithTracker(ctx, r.store, r.manualTakeover, r.cookieID, m.ChatID, m.ObservedAt)
	if pauseErr != nil {
		return pauseErr
	}
	if gate.skipAll() || gate.skipGenerative() && isGenerativeReply(res.Source) {
		return ErrReplyTakeover
	}
	// record 用于本次流程后续判断的record
	record := db.DefaultReplyRecord{}
	if res.ReplyOnce && m.ChatID != "" {
		// claimed 用于本次流程后续判断的claimed
		var claimed bool
		// err 用于本次流程后续判断的err
		var err error
		record, claimed, err = r.records(res).ClaimRecord(ctx, r.cookieID, m.ChatID, res.Text != "", res.hasImage())
		if err != nil {
			return fmt.Errorf("领取%s回复发送任务: %w", res.Source, err)
		}
		if !claimed {
			return errOnceReplyNotClaimed
		}
	}
	return r.handleWithDelivery(ctx, m, res, record)
}

// records 返回回复使用的一次性投递记录仓储；未指定时为账号默认回复记录。
func (r *ReplyService) records(res *ReplyResult) onceRecordStore {
	if res.onceRecords != nil {
		return res.onceRecords
	}
	return r.store.DefaultReps
}

// handleWithDelivery 将 ctx 中领取的 m 对应 res 交给聊天应用，record 剔除已确认的分段。
// replyErr 保留投递和本地结果保存失败，冷却与 reply_once 分别按真实分段事实收口。
func (r *ReplyService) handleWithDelivery(ctx context.Context, m ChatMessage, res *ReplyResult, record db.DefaultReplyRecord) (replyErr error) {
	// message 保存本次仍需发送的完整回复；已成功的 reply_once 分段会被剔除。
	message := ReplyMessage{ObservedAt: m.ObservedAt, Generative: isGenerativeReply(res.Source), AccountID: r.cookieID, ChatID: m.ChatID, ToUserID: m.SenderUserID, Text: res.Text, ImageURL: res.ImageURL, LibraryImageID: res.LibraryImageID}
	if record.ImageSent {
		message.ImageURL = ""
		message.LibraryImageID = 0
	}
	if record.TextSent {
		message.Text = ""
	}
	if strings.TrimSpace(message.Text) == "" && strings.TrimSpace(message.ImageURL) == "" && message.LibraryImageID == 0 {
		return nil
	}
	// claimErr 在任何外部副作用前持久化占用；失去代次时一次性任务尚未发送，可安全释放。
	if claimErr := r.beginReplyContentDelivery(ctx); claimErr != nil {
		return errors.Join(claimErr, r.markReplyFailure(ctx, res, m, claimErr))
	}
	// sent、sendErr 保存消息页面完整发送入口返回的分段确认和错误。
	sent, sendErr := r.delivery.SendReply(ctx, message)
	defer func() { // 只观察真实分段结果；写入失败会留下发送前占用，后续不得自动重放。
		// persistErr 是内容冷却的本地结果持久化故障。
		if persistErr := r.observeReplyContentDelivery(ctx, sent, sendErr); persistErr != nil {
			replyErr = errors.Join(replyErr, persistErr)
		}
	}()
	if sent.ImageSent && !record.ImageSent && res.ReplyOnce && m.ChatID != "" {
		// markErr 保存图片分段状态持久化结果。
		if markErr := r.records(res).MarkPartSent(ctx, r.cookieID, m.ChatID, "image"); markErr != nil {
			r.markReplyUncertain(ctx, res, m, markErr)
			return markErr
		}
	}
	if sent.TextSent && !record.TextSent && res.ReplyOnce && m.ChatID != "" {
		// markErr 保存文字分段状态持久化结果。
		if markErr := r.records(res).MarkPartSent(ctx, r.cookieID, m.ChatID, "text"); markErr != nil {
			r.markReplyUncertain(ctx, res, m, markErr)
			return markErr
		}
	}
	if sendErr != nil {
		r.logger.ErrorContext(ctx, "通过聊天应用发送回复失败", "err", sendErr)
		if sent.Uncertain {
			r.markReplyUncertain(ctx, res, m, sendErr)
			return sendErr
		}
		// persistErr 保存确定未发送状态写入错误。
		if persistErr := r.markReplyFailure(ctx, res, m, sendErr); persistErr != nil {
			return errors.Join(sendErr, persistErr)
		}
		return sendErr
	}
	if sent.TextSent && res.Source == "AI" && res.AutoPriceQuote != nil && m.ChatID != "" && m.SenderUserID != "" && m.ItemID != "" {
		// quote 保存完整回复文字已确认后才允许执行的 AI 报价。
		quote := db.AIBargainQuote{CookieID: r.cookieID, ChatID: m.ChatID, BuyerID: m.SenderUserID, ItemID: m.ItemID, PriceCents: res.AutoPriceQuote.PriceCents}
		// expiresAt 保存固定 30 分钟报价有效期的 Unix 秒时间。
		expiresAt := time.Now().UTC().Add(aiQuoteValidity).Unix()
		// quoteErr 保存已发送报价写入失败原因。
		if quoteErr := r.store.AIReply.ReplacePendingQuote(ctx, quote, expiresAt); quoteErr != nil {
			return fmt.Errorf("保存已发送的 AI 自动改价报价: %w", quoteErr)
		}
	}
	if res.ReplyOnce && m.ChatID != "" {
		// recordErr 保存完整回复记录收口结果。
		if recordErr := r.records(res).MarkRecordSent(ctx, r.cookieID, m.ChatID); recordErr != nil {
			r.markReplyUncertain(ctx, res, m, recordErr)
			return recordErr
		}
	}
	return nil
}

// isGenerativeReply 判断自动回复来源是否属于账号接管范围中的 Agent 或 AI。
func isGenerativeReply(source string) bool {
	return source == "AI" || source == "API" || source == agentReplySource
}

// markReplyFailure 持久化确定未发送的默认回复失败状态，并反馈状态写入错误。
func (r *ReplyService) markReplyFailure(ctx context.Context, res *ReplyResult, m ChatMessage, sendErr error) error {
	if res.ReplyOnce && m.ChatID != "" {
		// transportErr 只接受聊天传输层明确声明的未知发送结果；普通本地错误仍允许重试。
		var transportErr *ws.SendError
		if errors.As(sendErr, &transportErr) && ws.SendResultKind(sendErr) == ws.SendUncertain {
			r.markReplyUncertain(ctx, res, m, sendErr)
			return nil
		}
		// persistCtx 使用独立的短超时，保证发送方取消上下文不会遗留不可领取的 sending 状态。
		persistCtx, cancel := context.WithTimeout(context.Background(), replyRecordPersistTimeout)
		defer cancel()
		// persistErr 保存确定未发送状态写入结果。
		if persistErr := r.records(res).MarkRecordFailed(persistCtx, r.cookieID, m.ChatID, sendErr.Error()); persistErr != nil {
			return fmt.Errorf("保存默认回复失败状态: %w", persistErr)
		}
	}
	return nil
}

// markReplyUncertain 在消息已经可能送达后本地状态写入失败时隔离一次性默认回复。
func (r *ReplyService) markReplyUncertain(ctx context.Context, res *ReplyResult, m ChatMessage, cause error) {
	if res.ReplyOnce && m.ChatID != "" {
		// persistCtx 让取消的发送上下文不会阻止未知结果进入隔离状态。
		persistCtx, cancel := context.WithTimeout(context.Background(), replyRecordPersistTimeout)
		defer cancel()
		// persistErr 保存未知投递结果隔离失败，便于运维发现无法持久化的人工核对状态。
		if persistErr := r.records(res).MarkRecordUncertain(persistCtx, r.cookieID, m.ChatID, cause.Error()); persistErr != nil {
			r.logger.ErrorContext(ctx, "隔离未知默认回复结果失败", "err", persistErr)
		}
	}
}

// resolve 按优先级确定回复内容（不发送），不做人工介入门禁。
func (r *ReplyService) resolve(ctx context.Context, m ChatMessage) *ReplyResult {
	return r.resolveWithGate(ctx, m, manualTakeoverGate{})
}

// resolveWithGate 按优先级确定回复内容（不发送）；gate 处于暂停窗口时跳过 Agent 与 AI 两级。
func (r *ReplyService) resolveWithGate(ctx context.Context, m ChatMessage, gate manualTakeoverGate) *ReplyResult {
	// 优先级1：关键词匹配。人工配置的规则始终优先，命中（含空回复规则）后不再询问 Agent。
	if res := r.keywordReply(ctx, m); res != nil {
		return res
	}
	if gate.skipGenerative() {
		r.logger.DebugContext(ctx, "会话处于人工介入暂停窗口，跳过 Agent 与 AI 回复", "reply_skipped", "manual_takeover")
		return r.fixedFallback(ctx, m)
	}

	// 优先级2：外部 Agent 回复。实现方可自行设置来源标签，未设置时沿用历史标签 "API"。
	if r.api != nil {
		// res、err 保存 Agent 回复结果及调用错误。
		res, err := r.api.Reply(ctx, m)
		if m.Turn.Superseded() {
			// 被新消息顶替：旧轮次到此为止，取消错误不是故障，也不降级到 AI 与默认回复，由下一轮合并重发。
			return nil
		}
		if err != nil {
			r.logger.ErrorContext(ctx, "API 回复失败", "err", err)
		} else if res != nil {
			if res.Source == "" {
				res.Source = "API"
			}
			return res
		}
	}

	// 优先级3：AI 回复。
	if r.ai != nil {
		// res、err 保存 AI 回复结果及调用错误。
		res, err := r.ai.Reply(ctx, m)
		if m.Turn.Superseded() {
			// 被新消息顶替：丢弃已生成或被取消的结果，不写对话历史，也不降级到默认回复。
			return nil
		}
		if err != nil {
			r.logger.ErrorContext(ctx, "AI 回复失败", "err", err)
		} else if res != nil {
			res.Source = "AI"
			return res
		}
	}

	return r.fixedFallback(ctx, m)
}

// fixedFallback 在生成式回复未接手或暂停时按旧商品、商品兜底、账号默认顺序匹配。
func (r *ReplyService) fixedFallback(ctx context.Context, m ChatMessage) *ReplyResult {
	// 优先使用已有的商品专属回复，避免新配置覆盖旧规则。
	if m.ItemID != "" && r.store != nil && r.store.ItemReps != nil {
		// itemReply、itemErr 保留旧商品回复兼容结果；读取错误按未命中处理。
		if itemReply, itemErr := r.store.ItemReps.Get(ctx, r.cookieID, m.ItemID); itemErr == nil && itemReply != nil && strings.TrimSpace(itemReply.ReplyContent) != "" {
			return &ReplyResult{Text: formatReplyWithItem(itemReply.ReplyContent, m), Source: "默认"}
		}
	}
	// 优先级5：常规回复与旧商品回复都未命中时才尝试独立商品兜底。
	if fallback := r.itemFallback(ctx, m); fallback != nil {
		return fallback
	}
	// 优先级6：账号默认回复继续保持末级回退。
	return r.defaultReply(ctx, m)
}

// keywordReply 关键词匹配。返回 nil 表示无匹配；
// 返回 Skip=true 表示匹配到空回复（不发送）。
// 移植自 get_keyword_reply：商品ID关键词优先 → 通用关键词。
// keywordReply 封装关键词回复业务协调。
//
// 合并批次（m.Parts 多于一条）时，最新一条消息按原规则匹配；它没有命中时，较早的消息只会命中“通知人工”规则，
// 这样买家先说“转人工”再补充一句话时不会漏掉通知，而普通关键词不会让较早的一句话盖过买家最新的提问。
func (r *ReplyService) keywordReply(ctx context.Context, m ChatMessage) *ReplyResult {
	// kws、err 保存当前账号的关键词规则及数据库读取错误。
	kws, err := r.store.Keywords.AllWithType(ctx, r.cookieID)
	if err != nil || len(kws) == 0 {
		return nil
	}
	if len(m.Parts) <= 1 {
		return r.matchKeywordRules(kws, m, false)
	}
	// latest 是批次中最新的一条原始消息，与历史单条消息的匹配语义完全一致。
	latest := m.Parts[len(m.Parts)-1]
	// res 是最新一条消息的关键词匹配结果。
	if res := r.matchKeywordRules(kws, latest, false); res != nil {
		return res
	}
	// index 由新到旧遍历较早的消息，只接受“通知人工”规则。
	for index := len(m.Parts) - 2; index >= 0; index-- {
		// res 是较早一条消息的关键词匹配结果，只用于“通知人工”规则。
		if res := r.matchKeywordRules(kws, m.Parts[index], true); res != nil {
			return res
		}
	}
	return nil
}

// matchKeywordRules 用已读取的规则匹配一条原始消息：商品ID关键词优先，其次通用关键词。
// onlyNotifyManual 为 true 时只接受带“通知人工”标记的规则。没有命中返回 nil。
func (r *ReplyService) matchKeywordRules(kws []db.Keyword, m ChatMessage, onlyNotifyManual bool) *ReplyResult {
	// 1. 商品ID关键词优先；一条规则可关联多个商品，且关键词中的任一候选词命中即可。
	if m.ItemID != "" {
		// kw 表示当前遍历过程中的关键词规则。
		for _, kw := range kws {
			if onlyNotifyManual && !kw.NotifyManual {
				continue
			}
			if containsItemID(kw.ItemID, m.ItemID) && r.keywordMatches(kw, m.Text) {
				return r.keywordResult(kw, m)
			}
		}
	}
	// 2. 通用关键词（无 item_id）。
	// kw 表示当前遍历过程中的账号级关键词规则。
	for _, kw := range kws {
		if onlyNotifyManual && !kw.NotifyManual {
			continue
		}
		if kw.ItemID == "" && r.keywordMatches(kw, m.Text) {
			return r.keywordResult(kw, m)
		}
	}
	return nil
}

// defaultReply 默认回复。移植自 get_default_reply：
// 指定商品回复优先 → 账号默认回复（reply_once 防重复 + 变量替换）。
// defaultReply 封装default回复业务协调。
func (r *ReplyService) defaultReply(ctx context.Context, m ChatMessage) *ReplyResult {
	// 商品专属回退已经由 resolve 在兜底前独立判定；本函数只保留账号默认回复。
	dr, err := r.store.DefaultReps.Get(ctx, r.cookieID)
	if err != nil || dr == nil || !dr.Enabled {
		return nil
	}
	// 文字和图片都为空 → 空回复标记。
	if strings.TrimSpace(dr.ReplyContent) == "" && strings.TrimSpace(dr.ReplyImageURL) == "" && dr.ReplyLibraryImageID == 0 {
		return &ReplyResult{Skip: true, Source: "默认"}
	}
	// res 用于本次流程后续判断的响应
	// 商品首次回复已触发的会话不再发送账号级“仅回复一次”的默认回复，商品级覆盖账号级。
	if dr.ReplyOnce && r.itemGreetingTriggered(ctx, m) {
		return nil
	}
	// res 保存账号默认回复的待发送内容及一次性投递标记。
	res := &ReplyResult{Source: "默认", ReplyOnce: dr.ReplyOnce}
	if strings.TrimSpace(dr.ReplyContent) != "" {
		res.Text = formatReply(dr.ReplyContent, m)
	}
	if strings.TrimSpace(dr.ReplyImageURL) != "" {
		res.ImageURL = dr.ReplyImageURL
	}
	res.LibraryImageID = dr.ReplyLibraryImageID
	return res
}

// itemGreetingTriggered 判断当前会话是否已有商品首次回复记录；读取失败时按未触发处理，保持默认回复可用。
func (r *ReplyService) itemGreetingTriggered(ctx context.Context, m ChatMessage) bool {
	if m.ChatID == "" || r.store.ItemGreetings == nil {
		return false
	}
	// triggered、err 保存会话是否已触发商品首次回复及读取错误。
	triggered, err := r.store.ItemGreetings.HasRecord(ctx, r.cookieID, m.ChatID)
	if err != nil {
		r.logger.ErrorContext(ctx, "读取商品首次回复记录失败", "err", err)
		return false
	}
	return triggered
}

// formatReply 变量替换：{send_user_name} {send_user_id} {send_message}。
// 替换回复模板变量；若替换出错则返回原文。
// formatReply 封装format回复业务协调。
func formatReply(template string, m ChatMessage) string {
	return safeFormat(template, map[string]string{
		"send_user_name": m.SenderName,
		"send_user_id":   m.SenderUserID,
		"send_message":   m.Text,
	})
}

// formatReplyWithItem 含 {item_id} 变量。
func formatReplyWithItem(template string, m ChatMessage) string {
	return safeFormat(template, map[string]string{
		"send_user_name": m.SenderName,
		"send_user_id":   m.SenderUserID,
		"send_message":   m.Text,
		"item_id":        m.ItemID,
	})
}

// safeFormat 实现命名占位符替换。
func safeFormat(template string, vars map[string]string) string {
	// out 用于本次流程后续判断的out
	out := template
	// k、v 表示当前遍历过程中的k、v
	for k, v := range vars {
		out = strings.ReplaceAll(out, "{"+k+"}", v)
	}
	return out
}
