-- +goose Up
ALTER TABLE payments_payment_intents
    ADD COLUMN pending_operation text NOT NULL DEFAULT '',
    ADD COLUMN pending_attempt_id text NOT NULL DEFAULT '',
    ADD CONSTRAINT payments_payment_intents_pending_operation_check
        CHECK (pending_operation IN ('', 'AUTHORIZE', 'CAPTURE', 'CANCEL'));

-- Last line of defense: at most one active or succeeded capture attempt per payment.
CREATE UNIQUE INDEX payments_attempts_active_capture_idx
    ON payments_attempts (tenant_id, payment_id)
    WHERE operation = 'CAPTURE' AND status IN ('PENDING', 'SUCCEEDED');

-- +goose Down
DROP INDEX IF EXISTS payments_attempts_active_capture_idx;
ALTER TABLE payments_payment_intents
    DROP CONSTRAINT IF EXISTS payments_payment_intents_pending_operation_check,
    DROP COLUMN IF EXISTS pending_attempt_id,
    DROP COLUMN IF EXISTS pending_operation;
