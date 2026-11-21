-- +goose Up
CREATE TABLE item_fallback_rules (
    cookie_id TEXT NOT NULL REFERENCES cookies(id) ON DELETE CASCADE,
    item_id TEXT NOT NULL,
    enabled INTEGER NOT NULL DEFAULT 0,
    reply_content TEXT NOT NULL DEFAULT '',
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY(cookie_id,item_id)
);

CREATE TABLE item_fallback_records (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    cookie_id TEXT NOT NULL,
    chat_id TEXT NOT NULL,
    item_id TEXT NOT NULL,
    status TEXT NOT NULL,
    segments_sent INTEGER NOT NULL DEFAULT 0,
    segment_count INTEGER NOT NULL DEFAULT 0,
    template_snapshot TEXT NOT NULL DEFAULT '',
    content_snapshot TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(cookie_id,chat_id,item_id),
    FOREIGN KEY(cookie_id,chat_id) REFERENCES chat_sessions(cookie_id,chat_id) ON DELETE CASCADE
);
CREATE INDEX idx_item_fallback_records_owner ON item_fallback_records(cookie_id,status,id DESC);

CREATE TABLE message_filter_rules (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    cookie_id TEXT NOT NULL REFERENCES cookies(id) ON DELETE CASCADE,
    keyword TEXT NOT NULL,
    action TEXT NOT NULL CHECK(action IN ('skip_reply','skip_notify')),
    enabled INTEGER NOT NULL DEFAULT 1,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX idx_message_filter_rules_match ON message_filter_rules(cookie_id,action,enabled,id);

-- +goose Down
DROP TABLE message_filter_rules;
DROP TABLE item_fallback_records;
DROP TABLE item_fallback_rules;
