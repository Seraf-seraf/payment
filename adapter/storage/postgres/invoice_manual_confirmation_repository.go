package postgres

import (
	"context"
	"encoding/json"
	"errors"

	d "github.com/Seraf-seraf/payment/domain/invoice"
	"github.com/Seraf-seraf/payment/ports"
	paymentservice "github.com/Seraf-seraf/payment/service/payment"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

type manualInvoiceConfirmationRepository struct {
	db queryer
}

var _ ports.ManualInvoiceConfirmationRepository = (*manualInvoiceConfirmationRepository)(nil)

// A merchant command ID can target different invoices. Lock it before the invoice row.
func (r *manualInvoiceConfirmationRepository) LockCommand(ctx context.Context, merchantID, commandID uuid.UUID) error {
	_, err := r.db.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))",
		"invoice-manual-confirmation:"+merchantID.String()+":"+commandID.String())
	return err
}

func (r *manualInvoiceConfirmationRepository) Find(ctx context.Context, merchantID, commandID uuid.UUID) (d.ManualConfirmation, error) {
	command := d.ManualConfirmation{MerchantID: merchantID}
	var body, hash []byte
	err := r.db.QueryRow(ctx, `
		SELECT payment_id, normalized_request, request_hash, recorded_at,
		       COALESCE(financial_key, ''), status, COALESCE(review_code, '')
		FROM invoice_manual_confirmations WHERE merchant_id = $1 AND command_id = $2
	`, merchantID, commandID).Scan(&command.PaymentID, &body, &hash, &command.RecordedAt, &command.FinancialKey, &command.Status, &command.ReviewCode)
	if errors.Is(err, pgx.ErrNoRows) {
		return d.ManualConfirmation{}, paymentservice.ErrNotFound
	}
	if err != nil {
		return d.ManualConfirmation{}, err
	}
	if err := json.Unmarshal(body, &command.Request); err != nil {
		return d.ManualConfirmation{}, err
	}
	copy(command.RequestHash[:], hash)
	return command, nil
}

func (r *manualInvoiceConfirmationRepository) Create(ctx context.Context, command d.ManualConfirmation) error {
	request := command.Request
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	_, err = r.db.Exec(ctx, `
		INSERT INTO invoice_manual_confirmations (
			merchant_id, command_id, payment_id, request_hash, normalized_request,
			operator_id, amount_minor, paid_at, recorded_at, bank_reference, reason,
			financial_key, status, review_code
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,NULLIF($12,''),$13,NULLIF($14,''))
	`, command.MerchantID, request.CommandID, command.PaymentID, command.RequestHash[:], body,
		request.OperatorID, request.AmountMinor, request.PaidAt, command.RecordedAt, request.BankReference, request.Reason,
		command.FinancialKey, command.Status, command.ReviewCode)
	return err
}
