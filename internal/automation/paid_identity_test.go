package automation

import (
	"context"
	"testing"
	"xianyu-go/internal/db"
)

// TestPaidIdentityDrift 验证 t 中恢复、显式卖家和手工执行均不能拿旧身份发货。
func TestPaidIdentityDrift(t *testing.T) {
	// c 和 ctx 提供确定的本地待发货运行及无网络测试上下文。
	c, ctx := newPaidRecoveryCase(t, "pending_ship", "ws"), context.Background()
	c.task.BuyerID = "another"
	// allowed、err 检查已声明卖家身份仍不能覆盖既有订单。
	if _, allowed, _, err := c.scheduler.center.authorizeWebSocketSellerTask(ctx, c.task); err != nil || allowed {
		t.Fatal("卖家角色不应覆盖冲突的本地买家")
	}
	// ready、err 核对恢复任务既不重放也不丢失人工核对状态。
	if ready, err := c.scheduler.paidRecoveryReady(ctx, c.task, c.run); err != nil || ready {
		t.Fatal("买家不一致不能重放")
	}
	c.assertRunStatus(t, "needs_review")
	c.task.Source = "manual"
	c.task.BuyerID = "buyer@goofish"
	c.task.OrderStatus = "pending_ship"
	// err 核对兼容后缀时的正常发货门禁。
	if err := c.scheduler.center.actions.checkManualOrder(ctx, c.task); err != nil {
		t.Fatal(err)
	}
	execGapSQL(t, c.store, "UPDATE orders SET order_status='cancelled'")
	// err 确认预检后关单不再投递。
	if err := c.scheduler.center.actions.checkDeliveryExecution(ctx, c.task); err == nil {
		t.Fatal("订单关闭后不应继续发货")
	}
	if !conflictsWithOrder(Task{ChatID: "new"}, &db.Order{ChatID: "other"}) {
		t.Fatal("会话不一致必须中止")
	}
}
