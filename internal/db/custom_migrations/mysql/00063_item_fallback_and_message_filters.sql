-- +goose Up
CREATE TABLE item_fallback_rules (
    cookie_id VARCHAR(191) NOT NULL,
    item_id VARCHAR(255) NOT NULL,
    enabled TINYINT(1) NOT NULL DEFAULT 0,
    reply_content TEXT NOT NULL,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    PRIMARY KEY(cookie_id,item_id),
    CONSTRAINT fk_item_fallback_rules_cookie FOREIGN KEY(cookie_id) REFERENCES cookies(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE item_fallback_records (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    cookie_id VARCHAR(191) NOT NULL,
    chat_id VARCHAR(191) NOT NULL,
    item_id VARCHAR(255) NOT NULL,
    status VARCHAR(16) NOT NULL,
    segments_sent INTEGER NOT NULL DEFAULT 0,
    segment_count INTEGER NOT NULL DEFAULT 0,
    template_snapshot TEXT NOT NULL,
    content_snapshot MEDIUMTEXT NOT NULL,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    UNIQUE KEY uq_item_fallback_records (cookie_id,chat_id,item_id),
    INDEX idx_item_fallback_records_owner(cookie_id,status,id),
    CONSTRAINT fk_item_fallback_records_session FOREIGN KEY(cookie_id,chat_id) REFERENCES chat_sessions(cookie_id,chat_id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

CREATE TABLE message_filter_rules (
    id BIGINT AUTO_INCREMENT PRIMARY KEY,
    cookie_id VARCHAR(255) NOT NULL,
    keyword VARCHAR(500) NOT NULL,
    action VARCHAR(24) NOT NULL,
    enabled TINYINT(1) NOT NULL DEFAULT 1,
    created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP ON UPDATE CURRENT_TIMESTAMP,
    INDEX idx_message_filter_rules_match(cookie_id,action,enabled,id),
    CONSTRAINT fk_message_filter_rules_cookie FOREIGN KEY(cookie_id) REFERENCES cookies(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
DROP TABLE message_filter_rules;
DROP TABLE item_fallback_records;
DROP TABLE item_fallback_rules;
