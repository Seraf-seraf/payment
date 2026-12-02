-- +goose Up
ALTER TABLE invoice_payments
    ADD CONSTRAINT invoice_payments_merchant_payment_unique UNIQUE (merchant_id, payment_id);

CREATE TABLE invoice_manual_confirmations (
    merchant_id UUID NOT NULL,
    command_id UUID NOT NULL,
    payment_id UUID NOT NULL,
    request_hash BYTEA NOT NULL CHECK (octet_length(request_hash) = 32),
    normalized_request JSONB NOT NULL CHECK (jsonb_typeof(normalized_request) = 'object'),
    operator_id TEXT NOT NULL CHECK (btrim(operator_id) <> ''),
    amount_minor BIGINT NOT NULL CHECK (amount_minor BETWEEN 1 AND 9007199254740991),
    paid_at TIMESTAMPTZ NOT NULL CHECK (isfinite(paid_at)),
    recorded_at TIMESTAMPTZ NOT NULL CHECK (isfinite(recorded_at) AND recorded_at >= paid_at),
    bank_reference TEXT NOT NULL CHECK (char_length(bank_reference) BETWEEN 1 AND 200 AND bank_reference = btrim(bank_reference)),
    reason TEXT CHECK (char_length(reason) BETWEEN 1 AND 1000 AND reason = btrim(reason)),
    financial_key TEXT CHECK (btrim(financial_key) <> ''),
    status TEXT NOT NULL CHECK (status IN ('applied', 'duplicate', 'requires_review')),
    review_code TEXT CHECK (btrim(review_code) <> ''),
    PRIMARY KEY (merchant_id, command_id),
    FOREIGN KEY (merchant_id, payment_id)
        REFERENCES invoice_payments (merchant_id, payment_id) ON DELETE RESTRICT,
    CHECK ((status = 'requires_review') = (review_code IS NOT NULL)),
    CHECK (status = 'requires_review' OR financial_key IS NOT NULL)
);

CREATE INDEX idx_invoice_manual_confirmations_payment
    ON invoice_manual_confirmations (merchant_id, payment_id, recorded_at, command_id);

-- Match the whitespace accepted by strings.TrimSpace in operator input.
-- +goose StatementBegin
CREATE FUNCTION comparable_invoice_bank_key(raw_key TEXT)
RETURNS TEXT
LANGUAGE SQL IMMUTABLE STRICT PARALLEL SAFE
AS $$
    SELECT btrim(substring(raw_key FROM 6), U&'\0009\000A\000B\000C\000D\0020\0085\00A0\1680\2000\2001\2002\2003\2004\2005\2006\2007\2008\2009\200A\2028\2029\202F\205F\3000');
$$;
-- +goose StatementEnd

CREATE INDEX idx_invoice_evidence_comparable_bank_key
    ON invoice_evidence (connection_id, comparable_invoice_bank_key(financial_key))
    WHERE evidence_mode = 'bank_credits' AND financial_key LIKE 'bank:%';

-- +goose StatementBegin
CREATE FUNCTION reject_invoice_manual_confirmation_mutation()
RETURNS TRIGGER
LANGUAGE plpgsql
AS $$
BEGIN
    RAISE EXCEPTION 'invoice manual confirmations are immutable'
        USING ERRCODE = '55000';
END;
$$;
-- +goose StatementEnd

CREATE TRIGGER invoice_manual_confirmations_immutable
    BEFORE UPDATE OR DELETE OR TRUNCATE ON invoice_manual_confirmations
    FOR EACH STATEMENT
    EXECUTE FUNCTION reject_invoice_manual_confirmation_mutation();

-- +goose Down
LOCK TABLE invoice_manual_confirmations IN ACCESS EXCLUSIVE MODE;
-- +goose StatementBegin
DO $$
BEGIN
    IF EXISTS (SELECT 1 FROM invoice_manual_confirmations) THEN
        RAISE EXCEPTION 'refusing to drop invoice manual confirmations'
            USING ERRCODE = '55000';
    END IF;
END;
$$;
-- +goose StatementEnd

DROP TABLE invoice_manual_confirmations;
DROP FUNCTION reject_invoice_manual_confirmation_mutation();
DROP INDEX idx_invoice_evidence_comparable_bank_key;
DROP FUNCTION comparable_invoice_bank_key(TEXT);
ALTER TABLE invoice_payments DROP CONSTRAINT invoice_payments_merchant_payment_unique;
