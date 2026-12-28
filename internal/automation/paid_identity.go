package automation

import (
	"context"
	"errors"
	"xianyu-go/internal/db"
)

// conflictsWithOrder 在写入事件前比较本地已有的身份；缺省字段可由同一订单补齐，不能覆盖已有的其他买家或商品。
func conflictsWithOrder(task Task, order *db.Order) bool {
	// pairs 中左侧为事件或快照的非敏感标识，右侧为当前订单事实。
	pairs := [][2]string{{task.AccountID, order.CookieID}, {task.OrderID, order.OrderID}, {task.ItemID, order.ItemID}, {task.BuyerID, order.BuyerID}, {task.ChatID, order.ChatID}}
	// pair 按平台同一身份规则兼容会话后缀，不将空值认作冲突。
	for _, pair := range pairs {
		if pair[0] != "" && pair[1] != "" && !sameOrderIdentity(pair[0], pair[1]) {
			return true
		}
	}
	return false
}

// checkManualOrder 在扣库存或投递前重读 task 对应的订单；ctx 随补发取消，已关闭或身份变化时明确阻止外部动作。
func (e *automationActionExecutor) checkManualOrder(ctx context.Context, task Task) error {
	if task.Source != "manual" || task.TriggerType != TriggerOrderPaid || e.store == nil || e.store.Orders == nil {
		return nil
	}
	// order、err 用最新事实防止页面预检后发生退款或改挂。
	order, err := e.store.Orders.Get(ctx, task.OrderID)
	if err != nil || conflictsWithOrder(task, order) || paidDeliveryBlockedReason(order) != "" || (db.IsPendingShipStatus(task.OrderStatus) && !isPendingShipOrder(order)) {
		return noRetryAction(errors.Join(ErrMessageNotSent, errors.New("订单状态或身份已变化，不能继续完整发货")))
	}
	return nil
}
