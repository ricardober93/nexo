-- +goose Up
-- Double-entry ledger: immutable accounts, journal entries and postings.
-- Every entry belongs to a single tenant and a single currency. Balance and
-- currency compatibility are enforced again at commit time by deferred
-- triggers, so a bug in the application cannot persist an unbalanced entry.

CREATE TABLE ledger_accounts (
    id text NOT NULL,
    tenant_id text NOT NULL,
    type text NOT NULL CHECK (type IN (
        'PROVIDER_CLEARING', 'MERCHANT_PAYABLE', 'PLATFORM_FEE_REVENUE'
    )),
    scope_ref text NOT NULL CHECK (scope_ref <> ''),
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    created_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, type, scope_ref, currency)
);

CREATE TABLE ledger_journal_entries (
    id text NOT NULL,
    tenant_id text NOT NULL,
    currency char(3) NOT NULL CHECK (currency ~ '^[A-Z]{3}$'),
    source_type text NOT NULL CHECK (source_type IN ('capture', 'refund', 'reversal')),
    source_id text NOT NULL CHECK (source_id <> ''),
    payment_id text NOT NULL DEFAULT '',
    reversal_of text NOT NULL DEFAULT '',
    description text NOT NULL,
    created_at timestamptz NOT NULL,
    PRIMARY KEY (tenant_id, id),
    UNIQUE (tenant_id, source_type, source_id)
);

CREATE INDEX ledger_journal_entries_tenant_created_idx
    ON ledger_journal_entries (tenant_id, created_at ASC, id ASC);

CREATE INDEX ledger_journal_entries_payment_idx
    ON ledger_journal_entries (tenant_id, payment_id, created_at ASC, id ASC);

CREATE TABLE ledger_postings (
    id text NOT NULL,
    tenant_id text NOT NULL,
    entry_id text NOT NULL,
    account_id text NOT NULL,
    direction text NOT NULL CHECK (direction IN ('DEBIT', 'CREDIT')),
    amount_minor bigint NOT NULL CHECK (amount_minor > 0),
    PRIMARY KEY (tenant_id, id),
    FOREIGN KEY (tenant_id, entry_id) REFERENCES ledger_journal_entries (tenant_id, id),
    FOREIGN KEY (tenant_id, account_id) REFERENCES ledger_accounts (tenant_id, id)
);

CREATE INDEX ledger_postings_entry_idx
    ON ledger_postings (tenant_id, entry_id);

CREATE INDEX ledger_postings_account_idx
    ON ledger_postings (tenant_id, account_id);

-- +goose StatementBegin
CREATE FUNCTION ledger_assert_entry_balanced(p_tenant_id text, p_entry_id text)
RETURNS void AS $$
DECLARE
    v_currency char(3);
    v_count integer;
    v_debits numeric;
    v_credits numeric;
    v_mismatch integer;
BEGIN
    SELECT currency INTO v_currency
    FROM ledger_journal_entries
    WHERE tenant_id = p_tenant_id AND id = p_entry_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'ledger entry % does not exist for tenant', p_entry_id;
    END IF;

    SELECT count(*),
           coalesce(sum(CASE WHEN direction = 'DEBIT' THEN amount_minor::numeric ELSE 0 END), 0),
           coalesce(sum(CASE WHEN direction = 'CREDIT' THEN amount_minor::numeric ELSE 0 END), 0)
    INTO v_count, v_debits, v_credits
    FROM ledger_postings
    WHERE tenant_id = p_tenant_id AND entry_id = p_entry_id;

    IF v_count < 2 THEN
        RAISE EXCEPTION 'ledger entry % must have at least two postings', p_entry_id;
    END IF;
    IF v_debits <> v_credits THEN
        RAISE EXCEPTION 'ledger entry % is unbalanced: debits % <> credits %',
            p_entry_id, v_debits, v_credits;
    END IF;

    SELECT count(*) INTO v_mismatch
    FROM ledger_postings p
    JOIN ledger_accounts a
      ON a.tenant_id = p.tenant_id AND a.id = p.account_id
    WHERE p.tenant_id = p_tenant_id
      AND p.entry_id = p_entry_id
      AND a.currency <> v_currency;
    IF v_mismatch > 0 THEN
        RAISE EXCEPTION 'ledger entry % has postings in a different currency', p_entry_id;
    END IF;
END;
$$ LANGUAGE plpgsql SET search_path = public, pg_temp;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION ledger_postings_validate() RETURNS trigger AS $$
DECLARE
    v_entry_currency char(3);
    v_account_currency char(3);
BEGIN
    SELECT currency INTO v_entry_currency
    FROM ledger_journal_entries
    WHERE tenant_id = NEW.tenant_id AND id = NEW.entry_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'ledger entry % does not exist for tenant', NEW.entry_id;
    END IF;

    SELECT currency INTO v_account_currency
    FROM ledger_accounts
    WHERE tenant_id = NEW.tenant_id AND id = NEW.account_id;
    IF NOT FOUND THEN
        RAISE EXCEPTION 'ledger account % does not exist for tenant', NEW.account_id;
    END IF;

    IF v_account_currency <> v_entry_currency THEN
        RAISE EXCEPTION 'ledger account % currency % does not match entry currency %',
            NEW.account_id, v_account_currency, v_entry_currency;
    END IF;
    RETURN NEW;
END;
$$ LANGUAGE plpgsql SET search_path = public, pg_temp;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION ledger_journal_entries_check_balance() RETURNS trigger AS $$
BEGIN
    PERFORM ledger_assert_entry_balanced(NEW.tenant_id, NEW.id);
    RETURN NEW;
END;
$$ LANGUAGE plpgsql SET search_path = public, pg_temp;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION ledger_postings_check_balance() RETURNS trigger AS $$
BEGIN
    PERFORM ledger_assert_entry_balanced(NEW.tenant_id, NEW.entry_id);
    RETURN NEW;
END;
$$ LANGUAGE plpgsql SET search_path = public, pg_temp;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE FUNCTION ledger_reject_mutation() RETURNS trigger AS $$
BEGIN
    RAISE EXCEPTION '% is immutable', TG_TABLE_NAME;
END;
$$ LANGUAGE plpgsql SET search_path = public, pg_temp;
-- +goose StatementEnd

CREATE TRIGGER ledger_postings_validate
BEFORE INSERT ON ledger_postings
FOR EACH ROW EXECUTE FUNCTION ledger_postings_validate();

CREATE CONSTRAINT TRIGGER ledger_journal_entries_balanced
AFTER INSERT ON ledger_journal_entries
DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW EXECUTE FUNCTION ledger_journal_entries_check_balance();

CREATE CONSTRAINT TRIGGER ledger_postings_balanced
AFTER INSERT ON ledger_postings
DEFERRABLE INITIALLY DEFERRED
FOR EACH ROW EXECUTE FUNCTION ledger_postings_check_balance();

CREATE TRIGGER ledger_accounts_immutable
BEFORE UPDATE OR DELETE ON ledger_accounts
FOR EACH ROW EXECUTE FUNCTION ledger_reject_mutation();

CREATE TRIGGER ledger_journal_entries_immutable
BEFORE UPDATE OR DELETE ON ledger_journal_entries
FOR EACH ROW EXECUTE FUNCTION ledger_reject_mutation();

CREATE TRIGGER ledger_postings_immutable
BEFORE UPDATE OR DELETE ON ledger_postings
FOR EACH ROW EXECUTE FUNCTION ledger_reject_mutation();

-- Tenant isolation (second line of defense; repositories also filter by
-- tenant_id and run inside WithinTenantTx).
ALTER TABLE ledger_accounts ENABLE ROW LEVEL SECURITY;
ALTER TABLE ledger_accounts FORCE ROW LEVEL SECURITY;
CREATE POLICY ledger_accounts_tenant_isolation ON ledger_accounts
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE ledger_journal_entries ENABLE ROW LEVEL SECURITY;
ALTER TABLE ledger_journal_entries FORCE ROW LEVEL SECURITY;
CREATE POLICY ledger_journal_entries_tenant_isolation ON ledger_journal_entries
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

ALTER TABLE ledger_postings ENABLE ROW LEVEL SECURITY;
ALTER TABLE ledger_postings FORCE ROW LEVEL SECURITY;
CREATE POLICY ledger_postings_tenant_isolation ON ledger_postings
    USING (tenant_id = current_setting('app.tenant_id', true))
    WITH CHECK (tenant_id = current_setting('app.tenant_id', true));

-- +goose Down
DROP POLICY IF EXISTS ledger_postings_tenant_isolation ON ledger_postings;
ALTER TABLE ledger_postings NO FORCE ROW LEVEL SECURITY;
ALTER TABLE ledger_postings DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS ledger_journal_entries_tenant_isolation ON ledger_journal_entries;
ALTER TABLE ledger_journal_entries NO FORCE ROW LEVEL SECURITY;
ALTER TABLE ledger_journal_entries DISABLE ROW LEVEL SECURITY;

DROP POLICY IF EXISTS ledger_accounts_tenant_isolation ON ledger_accounts;
ALTER TABLE ledger_accounts NO FORCE ROW LEVEL SECURITY;
ALTER TABLE ledger_accounts DISABLE ROW LEVEL SECURITY;

DROP TRIGGER IF EXISTS ledger_postings_immutable ON ledger_postings;
DROP TRIGGER IF EXISTS ledger_journal_entries_immutable ON ledger_journal_entries;
DROP TRIGGER IF EXISTS ledger_accounts_immutable ON ledger_accounts;
DROP TRIGGER IF EXISTS ledger_postings_balanced ON ledger_postings;
DROP TRIGGER IF EXISTS ledger_journal_entries_balanced ON ledger_journal_entries;
DROP TRIGGER IF EXISTS ledger_postings_validate ON ledger_postings;

DROP FUNCTION IF EXISTS ledger_reject_mutation();
DROP FUNCTION IF EXISTS ledger_postings_check_balance();
DROP FUNCTION IF EXISTS ledger_journal_entries_check_balance();
DROP FUNCTION IF EXISTS ledger_postings_validate();
DROP FUNCTION IF EXISTS ledger_assert_entry_balanced(text, text);

DROP TABLE IF EXISTS ledger_postings;
DROP INDEX IF EXISTS ledger_journal_entries_payment_idx;
DROP INDEX IF EXISTS ledger_journal_entries_tenant_created_idx;
DROP TABLE IF EXISTS ledger_journal_entries;
DROP TABLE IF EXISTS ledger_accounts;
