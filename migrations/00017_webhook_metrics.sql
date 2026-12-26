-- +goose Up
ALTER TABLE webhooks_deliveries
    ADD COLUMN last_duration_ms bigint NOT NULL DEFAULT 0 CHECK (last_duration_ms >= 0);

-- +goose Down
ALTER TABLE webhooks_deliveries DROP COLUMN IF EXISTS last_duration_ms;
