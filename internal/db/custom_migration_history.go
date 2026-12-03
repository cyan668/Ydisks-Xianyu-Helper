package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"

	"github.com/pressly/goose/v3"
)

// customMigrationTable 保留定制迁移原编号，与官方账本分开；不改写已执行 SQL 的身份。
const customMigrationTable = "custom_goose_db_version"

// migrationProvider 为固定来源和方言构造 Goose；每次操作使用同一连接，不依赖进程全局文件目录。
func migrationProvider(database *sql.DB, dialect Dialect, directory string) (*goose.Provider, error) {
	// embedded、err 仅暴露当前来源与方言的 SQL，避免两个来源的同号文件被同时收集。
	embedded, err := fs.Sub(migrationsFS, directory+"/"+string(dialect))
	if err != nil {
		return nil, err
	}
	// name 是 Goose 的方言标识；业务 SQLite 名称与 Goose 不同。
	name := string(dialect)
	if dialect == DialectSQLite {
		name = "sqlite3"
	}
	// options 仅在定制来源选择独立账本，不允许任意漏号被静默补记。
	options := []goose.ProviderOption{}
	if directory == "custom_migrations" {
		options = append(options, goose.WithTableName(customMigrationTable))
	}
	return goose.NewProvider(goose.Dialect(name), database, embedded, options...)
}

// migrationColumn 查询确定的表列是否存在；表名列名来自源码常量，不拼接外部输入。
func migrationColumn(ctx context.Context, database *sql.DB, dialect Dialect, table, column string) (bool, error) {
	// count 是当前数据库命名空间内匹配列数。
	var count int
	// query 是各方言元数据查询；SQLite 表值 PRAGMA 同样支持绑定表名。
	query := `SELECT COUNT(*) FROM pragma_table_info(?) WHERE name=?`
	switch dialect {
	case DialectMySQL:
		query = `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=DATABASE() AND table_name=? AND column_name=?`
	case DialectPostgres:
		query = `SELECT COUNT(*) FROM information_schema.columns WHERE table_schema=current_schema() AND table_name=? AND column_name=?`
	}
	// err 为元数据读取故障，不能当作缺列继续执行迁移。
	err := database.QueryRowContext(ctx, query, table, column).Scan(&count)
	return count > 0, err
}

// migrateCustomHistory 把 v1.0.15 定制库 59–63 的原账本搬到独立来源；仅接受 schema 与完整前缀一致的历史。
// 搬移在短事务中提交，故障后可重入；不改业务数据、不执行平台请求。启动迁移期间不得另起旧版写库。
func migrateCustomHistory(ctx context.Context, database *sql.DB, dialect Dialect) error {
	// customPresent、err 以黑名单主键识别定制来源，空库和纯官方库直接进入正常迁移。
	customPresent, err := migrationColumn(ctx, database, dialect, "buyer_blocks", "id")
	if err != nil || !customPresent {
		return err
	}
	// separated、err 识别已完成桥接的账本；重启不重复搬移。
	separated, err := migrationColumn(ctx, database, dialect, customMigrationTable, "version_id")
	if err != nil {
		return err
	}
	if separated {
		// recorded 是已原子搬移的最新定制版本；只有空账本需要继续桥接。
		var recorded int64
		// err 只核验已分离账本的记录，不把 数据库连接错误看作待迁移。
		if err := database.QueryRowContext(ctx, `SELECT COALESCE(MAX(version_id),0) FROM custom_goose_db_version WHERE is_applied=?`, true).Scan(&recorded); err != nil {
			return err
		}
		if recorded >= 59 {
			// applied 为官方 59 的最后账本事件，桥接事务刚完成时官方还停在 58。
			var applied bool
			// rowErr 保存读取官方迁移 59 最新账本事件的数据库错误。
			if rowErr := database.QueryRowContext(ctx, `SELECT is_applied FROM goose_db_version WHERE version_id=59 ORDER BY id DESC LIMIT 1`).Scan(&applied); rowErr != nil && !errors.Is(rowErr, sql.ErrNoRows) {
				return rowErr
			}
			// hasLibrary、schemaErr 验证重号的官方 59 确实对应官方结构，防止混账跳过迁移。
			hasLibrary, schemaErr := migrationColumn(ctx, database, dialect, "keywords", "library_image_id")
			if schemaErr != nil {
				return schemaErr
			}
			if applied != hasLibrary {
				return errors.New("官方迁移 59 的账本与商品图片库结构不一致，请按升级前备份核对")
			}
			return nil
		}
	}
	// upstreamPresent、err 拒绝来源混杂的旧库，不能只凭版本号猜测执行过哪些 SQL。
	upstreamPresent, err := migrationColumn(ctx, database, dialect, "keywords", "library_image_id")
	if err != nil {
		return err
	}
	if upstreamPresent {
		return errors.New("官方和旧定制 schema 混合且没有独立账本，请从升级前备份核对迁移历史")
	}
	// version 是原来源账本的最新应用版本；旧定制只发布过这些完整前缀。
	var version int64
	// err 读取原账本确认当前 schema 对应的版本。
	if err := database.QueryRowContext(ctx, `SELECT COALESCE(MAX(version_id),0) FROM goose_db_version WHERE is_applied=?`, true).Scan(&version); err != nil {
		return err
	}
	if version < 59 || version > 63 {
		return fmt.Errorf("旧定制 schema 与迁移版本 %d 不一致", version)
	}
	// checks 验证每个已执行步骤的关键表列以及下一步未执行，避免 MySQL 部分 DDL 被错误补记。
	checks := []struct {
		// version 是该列第一次出现的定制迁移号。
		version int64
		// table、column 是该步骤的结构证据。
		table, column string
	}{
		{59, "buyer_blocks", "id"}, {59, "buyer_block_closes", "cookie_id"},
		{60, "buyer_blocks", "buyer_nick"},
		{61, "chat_reply_protection", "manual_pause_minutes"}, {61, "chat_sessions", "reply_paused_until"},
		{61, "chat_sessions", "reply_pause_version"}, {61, "chat_manual_reply_events", "manual_at"},
		{62, "chat_reply_protection", "same_content_cooldown_seconds"}, {62, "reply_content_cooldowns", "version"},
		{63, "item_fallback_rules", "reply_content"}, {63, "item_fallback_records", "content_snapshot"},
		{63, "item_fallback_records", "template_snapshot"}, {63, "message_filter_rules", "action"},
	}
	// check 是本次核对的固定结构证据；所有证据必须与账本前缀一致。
	for _, check := range checks {
		// present、err 为当前表列存在性和读取故障。
		present, err := migrationColumn(ctx, database, dialect, check.table, check.column)
		if err != nil {
			return err
		}
		if present != (version >= check.version) {
			return fmt.Errorf("旧定制迁移 %d 结构不完整: %s.%s", version, check.table, check.column)
		}
	}
	// provider、err 用 Goose 建立带正确自增主键的空账本；MySQL DDL 必须先于搬移事务。
	provider, err := migrationProvider(database, dialect, "custom_migrations")
	if err != nil {
		return err
	}
	// err 为独立定制账本初始化失败，旧账本仍保持原状。
	if _, err := provider.GetDBVersion(ctx); err != nil {
		return err
	}
	// tx、err 原子搬移历史；不触及业务行和 SQL 文件编号，建表后中断也可再次进入。
	tx, err := database.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// count 验证每个迁移号的最新 Goose 事件都是已应用，兼容合法 Down→Up 重新应用历史。
	var count int64
	// err 为逐版本取最后状态的账本读取故障，缺号或最后一次 Down 不能桥接。
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM goose_db_version v WHERE v.version_id BETWEEN 59 AND ?
		AND v.id=(SELECT MAX(last.id) FROM goose_db_version last WHERE last.version_id=v.version_id)
		AND v.is_applied=?`, version, true).Scan(&count); err != nil {
		return err
	}
	if count != version-58 {
		return errors.New("旧定制迁移账本存在缺号或未回滚的迁移版本")
	}
	// err 只搬迁各迁移号最新且已应用的事件；历史 Down/Up 墓碑留在官方账本不影响未来版本判断。
	if _, err := tx.ExecContext(ctx, `INSERT INTO custom_goose_db_version(version_id,is_applied,tstamp)
		SELECT version_id,is_applied,tstamp FROM goose_db_version v WHERE version_id BETWEEN 59 AND ?
		AND id=(SELECT MAX(last.id) FROM goose_db_version last WHERE last.version_id=v.version_id) ORDER BY id`, version); err != nil {
		return err
	}
	// err 只搬出确认属于旧定制的账本记录，不触及业务表。
	if _, err := tx.ExecContext(ctx, `DELETE FROM goose_db_version WHERE version_id BETWEEN 59 AND ?`, version); err != nil {
		return err
	}
	return tx.Commit()
}
