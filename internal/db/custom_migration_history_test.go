package db

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/pressly/goose/v3"
)

// TestMultiDB_UpgradeCustomHistory 覆盖旧定制已合并版、接管/冷却草稿、兜底草稿及纯官方库的独立账本升级。
func TestMultiDB_UpgradeCustomHistory(t *testing.T) {
	// testKey 让各方言目标在创建 Store 前就共享隔离加密密钥。
	t.Setenv("XIANYU_DATA_KEY", "multi-db-custom-migration-test-key")
	// previous 是旧定制账本末尾版本，纯官方库与分账库另行验证。
	for _, previous := range []int64{59, 60, 61, 62, 63} {
		t.Run(fmt.Sprintf("from_%d", previous), func(t *testing.T) {
			// target 是一次性新建的 SQLite、MySQL 或 PostgreSQL 数据库。
			for _, target := range allTestTargets(t) {
				t.Run(target.name, func(t *testing.T) {
					defer target.cleanup()
					verifyHistoryUpgrade(t, target, previous, 58)
				})
			}
		})
	}
}

// TestMultiDB_UpgradeOfficialHistory 验证从纯官方库首次安装定制保护，以及已分账候选升级或重复启动后保留原配置。
func TestMultiDB_UpgradeOfficialHistory(t *testing.T) {
	t.Setenv("XIANYU_DATA_KEY", "multi-db-custom-migration-test-key")
	// origin 是待验证的官方与定制账本起点，custom=64 表示原库已使用独立定制账本。
	for _, origin := range []struct{ official, custom int64 }{{65, 0}, {72, 0}, {77, 0}, {80, 0}, {65, 64}, {72, 64}, {80, 64}} {
		t.Run(fmt.Sprintf("official_%d_custom_%d", origin.official, origin.custom), func(t *testing.T) {
			for _, target := range allTestTargets(t) { // target 是仅供本次用例使用的数据库。
				t.Run(target.name, func(t *testing.T) {
					defer target.cleanup()
					verifyHistoryUpgrade(t, target, origin.custom, origin.official)
				})
			}
		})
	}
}

// verifyHistoryUpgrade 在真实数据库重建旧版本账本，确认升级不会覆盖账号配置、通知数据或定制账本。
func verifyHistoryUpgrade(t *testing.T, target testTarget, previous, officialStart int64) {
	t.Helper()
	// ctx 和 database 绑定本次隔离迁移夹具。
	ctx, database := context.Background(), target.store.DB
	// custom、err 用独立账本回滚定制结构，重建部署在桥接之前的数据库。
	custom, err := migrationProvider(database, target.dialect, "custom_migrations")
	if err != nil {
		t.Fatal(err)
	}
	if previous == 64 {
		// err 只回滚新定制迁移，保证已有的 64 账本确实参与升级。
		if _, err := custom.DownTo(ctx, 64); err != nil {
			t.Fatal(err)
		}
	}
	if previous < 64 {
		// err 将测试库还原到没有独立定制来源的版本。
		if _, err := custom.DownTo(ctx, 0); err != nil {
			t.Fatal(err)
		}
		if previous != 62 {
			migrationFixtureExec(t, database, `DROP TABLE custom_goose_db_version`)
		}
	}
	// official、err 提供官方迁移，用指定版本重建测试起点。
	official, err := migrationProvider(database, target.dialect, "migrations")
	if err != nil {
		t.Fatal(err)
	}
	if officialStart < 80 {
		// err 确认旧官方版本可独立重建。
		if _, err := official.DownTo(ctx, officialStart); err != nil {
			t.Fatal(err)
		}
	}
	if previous > 0 && previous < 64 {
		// subdir 和 name 是原定制二进制的迁移目录映射；旧版把定制 SQL 写到官方同一张账本。
		subdir, name := migrationTestSubdir(t, target.dialect)
		// err 确认旧式 Goose 运行器选择当前测试方言。
		if err := goose.SetDialect(name); err != nil {
			t.Fatal(err)
		}
		goose.SetBaseFS(migrationsFS)
		// err 从真实旧迁移 SQL 重建未分离的账本。
		if err := goose.UpTo(database, "custom_migrations/"+subdir, previous); err != nil {
			t.Fatal(err)
		}
		if previous >= 60 {
			// 再次应用后的数据库会保留早期 Down/Up 行，桥接必须按最新 id 识别完整前缀。
			var lastAppliedID int64
			// err 读取当前编号最大的历史行；别在 MySQL 中同表嵌套写子查询。
			if err := database.QueryRowContext(ctx, `SELECT MAX(id) FROM goose_db_version WHERE version_id=59`).Scan(&lastAppliedID); err != nil {
				t.Fatal(err)
			}
			migrationFixtureExec(t, database, `UPDATE goose_db_version SET is_applied=? WHERE id=?`, false, lastAppliedID)
			migrationFixtureExec(t, database, `INSERT INTO goose_db_version(version_id,is_applied,tstamp) VALUES(59,?,CURRENT_TIMESTAMP)`, true)
		}
	}
	// uid、cid 为隔离数据库中的虚构用户与账号。
	uid, cid := seedAccount(t, target.store)
	// 多规格商品和商品专属关键词一起跨过官方、定制的重号区间，核对归属和组合不混淆。
	migrationFixtureExec(t, database, `INSERT INTO item_info(cookie_id,item_id,item_title,is_multi_spec,item_detail) VALUES(?,'item','fixture',1,'{"sku":["red","large"]}')`, cid)
	migrationFixtureExec(t, database, `INSERT INTO keywords(cookie_id,keyword,reply,item_id,keyword_expressions,match_type) VALUES(?,'fixture','test-reply','item','["a","b"]','contains')`, cid)
	// err 使用生产仓储写入三方言必需的会话列。
	if err := target.store.Chats.UpsertSession(ctx, ChatSession{CookieID: cid, ChatID: "history-chat", BuyerID: "fixture-buyer"}); err != nil {
		t.Fatal(err)
	}
	migrationFixtureExec(t, database, `INSERT INTO notification_channels(id,name,type,config,user_id) VALUES(917,'fixture','email','{}',?)`, uid)
	migrationFixtureExec(t, database, `INSERT INTO message_notifications(cookie_id,channel_id) VALUES(?,917)`, cid)
	// err 用生产 outbox 入队补齐各方言的非空元数据，之后核对绑定和待发通知都留存。
	if err := target.store.Notifications.EnqueueOutbox(ctx, []NotificationOutboxInput{{ChannelID: 917, EventType: "fixture", Body: "fixture"}}); err != nil {
		t.Fatal(err)
	}
	if previous >= 60 {
		migrationFixtureExec(t, database, `INSERT INTO buyer_blocks(user_id,cookie_id,item_id,buyer_id,reason,enabled,buyer_nick) VALUES(?,?,'','fixture-buyer','fixture',1,'nick')`, uid, cid)
	} else if previous == 59 {
		migrationFixtureExec(t, database, `INSERT INTO buyer_blocks(user_id,cookie_id,item_id,buyer_id,reason,enabled) VALUES(?,?,'','fixture-buyer','fixture',1)`, uid, cid)
	}
	if previous == 0 || previous == 64 {
		migrationFixtureExec(t, database, `UPDATE cookies SET manual_takeover_minutes=12,manual_takeover_scope='ai' WHERE id=?`, cid)
	}
	if previous >= 62 {
		migrationFixtureExec(t, database, `INSERT INTO chat_reply_protection(cookie_id,manual_pause_minutes,same_content_cooldown_seconds) VALUES(?,10,3600)`, cid)
		migrationFixtureExec(t, database, `UPDATE chat_sessions SET reply_paused_until=?,reply_pause_version=4 WHERE cookie_id=?`, time.Now().Add(time.Hour).UnixMilli(), cid)
	}
	if previous >= 63 {
		migrationFixtureExec(t, database, `INSERT INTO item_fallback_rules(cookie_id,item_id,reply_content,enabled) VALUES(?,'item','fixture',1)`, cid)
		migrationFixtureExec(t, database, `INSERT INTO message_filter_rules(cookie_id,keyword,action,enabled) VALUES(?,'fixture','skip_reply',1)`, cid)
	}
	// pass 是当前启动序数；第二次迁移必须无副作用且不能重复执行已应用 SQL。
	for pass := 0; pass < 2; pass++ {
		// err 验证这次实际启动的迁移与回填。
		if err := Migrate(ctx, database, target.dialect); err != nil {
			t.Fatalf("启动 %d: %v", pass, err)
		}
	}
	// officialVersion、err 验证官方补齐至 v1.1.2 的 80，且通知父表重建未级联删除绑定或待发通知。
	officialVersion, err := official.GetDBVersion(ctx)
	if err != nil || officialVersion != 80 {
		t.Fatalf("官方账本 %d: %v", officialVersion, err)
	}
	migrationFixtureCount(t, database, `SELECT COUNT(*) FROM item_info i JOIN keywords k ON i.cookie_id=k.cookie_id AND i.item_id=k.item_id WHERE i.item_id='item' AND i.is_multi_spec=1 AND i.item_detail='{"sku":["red","large"]}' AND k.keyword='fixture' AND k.reply='test-reply' AND k.keyword_expressions='["a","b"]' AND k.match_type='contains'`, 1)
	// customVersion、err 验证原定制编号不变且独立付款防重事实已就绪。
	customVersion, err := custom.GetDBVersion(ctx)
	if err != nil || customVersion != 65 {
		t.Fatalf("定制账本 %d: %v", customVersion, err)
	}
	for _, query := range []string{ // query 检查原通知渠道、绑定和待发送队列独立保留。
		`SELECT COUNT(*) FROM notification_channels WHERE id=917`,
		`SELECT COUNT(*) FROM message_notifications WHERE channel_id=917`,
		`SELECT COUNT(*) FROM notification_outbox WHERE channel_id=917`,
	} {
		migrationFixtureCount(t, database, query, 1)
	}
	if previous >= 60 {
		migrationFixtureCount(t, database, `SELECT COUNT(*) FROM buyer_blocks WHERE buyer_nick='nick'`, 1)
	} else if previous == 59 {
		migrationFixtureCount(t, database, `SELECT COUNT(*) FROM buyer_blocks`, 1)
	}
	if previous >= 62 {
		migrationFixtureCount(t, database, `SELECT COUNT(*) FROM chat_sessions WHERE chat_id='history-chat' AND reply_paused_until>0 AND reply_pause_version=4`, 1)
		migrationFixtureCount(t, database, `SELECT COUNT(*) FROM chat_reply_protection WHERE same_content_cooldown_seconds=3600`, 1)
		if previous < 64 { // 仅首次执行定制 64 的源库回填旧暂停分钟数。
			migrationFixtureCount(t, database, `SELECT COUNT(*) FROM cookies WHERE manual_takeover_minutes=10 AND manual_takeover_scope='all'`, 1)
		}
	}
	if previous >= 63 {
		migrationFixtureCount(t, database, `SELECT COUNT(*) FROM item_fallback_rules WHERE reply_content='fixture'`, 1)
		migrationFixtureCount(t, database, `SELECT COUNT(*) FROM message_filter_rules WHERE action='skip_reply'`, 1)
	}
	if previous == 0 || previous == 64 {
		migrationFixtureCount(t, database, `SELECT COUNT(*) FROM cookies WHERE manual_takeover_minutes=12 AND manual_takeover_scope='ai'`, 1)
	}
}

// TestMultiDB_CustomHistoryRejectsMixedLedgers 验证已经分账却缺失官方 59 结构时停止，并保留历史供核对。
func TestMultiDB_CustomHistoryRejectsMixedLedgers(t *testing.T) {
	for _, target := range allTestTargets(t) { // target 是本用例独占的三方言数据库之一。
		t.Run(target.name, func(t *testing.T) {
			defer target.cleanup()
			// ctx、database 仅连接当前隔离库。
			ctx, database := context.Background(), target.store.DB
			// official、err 用于重建桥接完成、官方尚待从 58 继续升级的有效状态。
			official, err := migrationProvider(database, target.dialect, "migrations")
			if err != nil {
				t.Fatal(err)
			}
			// err 是回退官方迁移到 58 的错误。
			if _, err := official.DownTo(ctx, 58); err != nil {
				t.Fatal(err)
			}
			// err 是构造官方 59 结构缺失现场的桥接错误。
			if err := migrateCustomHistory(ctx, database, target.dialect); err != nil {
				t.Fatalf("有效的桥接中断点应可重入: %v", err)
			}
			migrationFixtureExec(t, database, `INSERT INTO goose_db_version(version_id,is_applied,tstamp) VALUES(59,?,CURRENT_TIMESTAMP)`, true)
			// err 表示不一致迁移现场是否被拒绝。
			if err := Migrate(ctx, database, target.dialect); err == nil {
				t.Fatal("缺少官方 59 结构却已记入官方账本，应拒绝启动")
			}
			migrationFixtureCount(t, database, `SELECT COUNT(*) FROM goose_db_version WHERE version_id=59`, 1)
			migrationFixtureCount(t, database, `SELECT COUNT(*) FROM custom_goose_db_version WHERE version_id=64`, 1)
		})
	}
}

// migrationFixtureExec 执行只涉及本地虚构数据的语句，不输出 SQL 参数。
func migrationFixtureExec(t *testing.T, database *sql.DB, query string, args ...any) {
	t.Helper()
	// err 验证当前虚构夹具语句在目标方言可用。
	if _, err := database.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

// migrationFixtureCount 核对指定结构或业务行的数量，避免只凭账本最新号判断数据完整性。
func migrationFixtureCount(t *testing.T, database *sql.DB, query string, want int) {
	t.Helper()
	// count 是查询命中的虚构数据行数。
	var count int
	// err 保留实际行数查询失败与数量不符的区别。
	if err := database.QueryRow(query).Scan(&count); err != nil || count != want {
		t.Fatalf("升级后 %s: count=%d want=%d err=%v", query, count, want, err)
	}
}

// downCustomForMigrationTest 只在测试库回滚定制账本，再由调用方回滚被依赖的官方迁移。
func downCustomForMigrationTest(t *testing.T, database *sql.DB, dialect Dialect) {
	t.Helper()
	// custom、err 为固定方言的独立定制迁移器和构造故障。
	custom, err := migrationProvider(database, dialect, "custom_migrations")
	if err != nil {
		t.Fatal(err)
	}
	// err 在回滚官方表前先移除定制外键依赖。
	if _, err := custom.DownTo(context.Background(), 0); err != nil {
		t.Fatal(err)
	}
}

// TestMultiDB_ItemFallbackStaleLease 在真实三方言上验证活跃发送不抢占、超时检查点进入核对且未送达结果安全续发。
func TestMultiDB_ItemFallbackStaleLease(t *testing.T) {
	// testKey 在目标 Store 构造之前提供受限的测试加密密钥。
	t.Setenv("XIANYU_DATA_KEY", "multi-db-item-fallback-test-key")
	// target 为需要实际验证的 SQLite/MySQL/PostgreSQL 独立数据库。
	for _, target := range allTestTargets(t) {
		t.Run(target.name, func(t *testing.T) {
			defer target.cleanup()
			// ctx 与当前测试账号共用本地数据库操作边界。
			ctx := context.Background()
			// userID、cookieID 用于待核对摘要的所有权隔离。
			userID, cookieID := seedAccount(t, target.store)
			// err 通过生产会话仓储写入跨方言要求的默认列。
			if err := target.store.Chats.UpsertSession(ctx, ChatSession{CookieID: cookieID, ChatID: "stale-chat", BuyerID: "fixture-buyer"}); err != nil {
				t.Fatal(err)
			}
			// err 确认商品模板快照与待核对内容比较能读取当前卖家配置。
			if err := target.store.ItemFallbacks.Upsert(ctx, ItemFallbackRule{CookieID: cookieID, ItemID: "stale-item", Enabled: true, ReplyContent: "A######B"}); err != nil {
				t.Fatal(err)
			}
			// record、claimed、err 建立实际进行中的分段投递检查点。
			if record, claimed, err := target.store.ItemFallbacks.Claim(ctx, cookieID, "stale-chat", "stale-item", 2, "A######B", "segments:v1:[\"A\",\"B\"]"); err != nil || !claimed {
				t.Fatalf("领取=%+v claimed=%v err=%v", record, claimed, err)
			}
			// err 保存确定已经成功发送的第一段。
			if err := target.store.ItemFallbacks.MarkSegmentSent(ctx, cookieID, "stale-chat", "stale-item", 0); err != nil {
				t.Fatal(err)
			}
			// fresh、err 验证另一实例不会提前核对正常进行中的发送。
			fresh, err := target.store.ItemFallbacks.ListPendingForUser(ctx, userID, cookieID)
			if err != nil || len(fresh) != 0 {
				t.Fatalf("活跃责任不应进入核对=%+v err=%v", fresh, err)
			}
			// staleAt 跨方言统一存入有效时间字面值，不依赖数据库各自的 timestamp 精度。
			staleAt := time.Now().UTC().Add(-itemFallbackReviewDelay - time.Second).Format("2006-01-02 15:04:05")
			// err 仅回拨虚构运行以模拟进程退出，不更改事务或业务表状态。
			if _, err := target.store.DB.ExecContext(ctx, `UPDATE item_fallback_records SET updated_at=? WHERE cookie_id=? AND chat_id=? AND item_id=?`, staleAt, cookieID, "stale-chat", "stale-item"); err != nil {
				t.Fatal(err)
			}
			// pending、err 核验过期责任已显示为用户可见人工核对。
			pending, err := target.store.ItemFallbacks.ListPendingForUser(ctx, userID, cookieID)
			if err != nil || len(pending) != 1 || pending[0].SegmentsSent != 1 || pending[0].Status != "uncertain" || pending[0].TemplateChanged {
				t.Fatalf("过期责任摘要=%+v err=%v", pending, err)
			}
			// err 确认用户未送达结论允许原会话的下一条买家消息继续剩余一段。
			if err := target.store.ItemFallbacks.ResolveUncertain(ctx, userID, pending[0].ID, false); err != nil {
				t.Fatal(err)
			}
			// record、claimed、err 保证续发从已确认段之后开始，不会重发第一段。
			if record, claimed, err := target.store.ItemFallbacks.Claim(ctx, cookieID, "stale-chat", "stale-item", 2, "A######B", "segments:v1:[\"A\",\"B\"]"); err != nil || !claimed || record.SegmentsSent != 1 {
				t.Fatalf("原会话续发=%+v claimed=%v err=%v", record, claimed, err)
			}
		})
	}
}
