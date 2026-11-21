-- +goose Up
-- Reuse upstream account settings. Existing configured custom pauses retain all scope.
UPDATE cookies SET manual_takeover_scope='all',
    manual_takeover_minutes=(SELECT p.manual_pause_minutes FROM chat_reply_protection p WHERE p.cookie_id=cookies.id)
WHERE EXISTS (SELECT 1 FROM chat_reply_protection p WHERE p.cookie_id=cookies.id AND p.manual_pause_minutes>0);

-- +goose Down
-- Account settings are business data; rollback to the old fork requires a pre-upgrade backup.
SELECT 1;
