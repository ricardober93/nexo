-- +goose Up
ALTER TABLE payment_projection
    ADD COLUMN last_event_at timestamptz NOT NULL DEFAULT 'epoch';

ALTER TABLE platform_dlq
    ADD COLUMN aggregate_type text NOT NULL DEFAULT '',
    ADD COLUMN aggregate_id text NOT NULL DEFAULT '',
    ADD COLUMN event_version text NOT NULL DEFAULT 'v1',
    ADD COLUMN occurred_at timestamptz,
    ADD COLUMN trace_parent text NOT NULL DEFAULT '';

UPDATE platform_dlq SET occurred_at = created_at WHERE occurred_at IS NULL;
ALTER TABLE platform_dlq ALTER COLUMN occurred_at SET NOT NULL;

-- +goose Down
ALTER TABLE platform_dlq
    DROP COLUMN IF EXISTS trace_parent,
    DROP COLUMN IF EXISTS occurred_at,
    DROP COLUMN IF EXISTS event_version,
    DROP COLUMN IF EXISTS aggregate_id,
    DROP COLUMN IF EXISTS aggregate_type;

ALTER TABLE payment_projection
    DROP COLUMN IF EXISTS last_event_at;
