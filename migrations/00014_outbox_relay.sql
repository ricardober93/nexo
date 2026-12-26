-- +goose Up
-- Relay index: pending events whose next attempt is due, ordered by age.
CREATE INDEX platform_outbox_relay_idx
    ON platform_outbox (next_attempt_at ASC, created_at ASC, id ASC)
    WHERE published_at IS NULL;

-- +goose Down
DROP INDEX IF EXISTS platform_outbox_relay_idx;
