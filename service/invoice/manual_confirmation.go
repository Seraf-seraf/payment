package invoice

import (
	"context"
	"errors"
	"time"

	d "github.com/Seraf-seraf/payment/domain/invoice"
	"github.com/Seraf-seraf/payment/domain/merchant"
	"github.com/Seraf-seraf/payment/domain/payment"
	"github.com/Seraf-seraf/payment/ports"
	"github.com/google/uuid"
)

var ErrInvoiceNotIssued = errors.New("invoice has not been issued")

type ManualConfirmationService struct {
	tx       ports.TransactionManager
	identity ports.InvoiceOperationIdentityRegistry
	now      func() time.Time
}

var _ ports.ManualInvoiceUseCase = (*ManualConfirmationService)(nil)

func NewManualConfirmationService(tx ports.TransactionManager, identity ports.InvoiceOperationIdentityRegistry, now func() time.Time) *ManualConfirmationService {
	return &ManualConfirmationService{tx: tx, identity: identity, now: now}
}

func (s *ManualConfirmationService) ConfirmManualInvoicePayment(ctx context.Context, paymentID uuid.UUID, request d.ManualConfirmationRequest, actor merchant.Merchant) (ports.ManualInvoiceConfirmationResult, error) {
	now := s.now().UTC()
	request, hash, err := request.Normalize(now)
	if err != nil {
		return ports.ManualInvoiceConfirmationResult{}, err
	}
	var result ports.ManualInvoiceConfirmationResult
	err = s.tx.WithinTx(ctx, func(ctx context.Context, r ports.Repositories) error {
		if err := r.ManualInvoiceConfirmations.LockCommand(ctx, actor.ID, request.CommandID); err != nil {
			return err
		}
		invoice, p, err := lockManualInvoice(ctx, r, actor.ID, paymentID)
		if err != nil {
			return err
		}
		command, err := r.ManualInvoiceConfirmations.Find(ctx, actor.ID, request.CommandID)
		switch {
		case err == nil:
			if command.PaymentID != paymentID || command.RequestHash != hash {
				return ErrIdempotencyConflict
			}
		case errors.Is(err, ErrNotFound):
			if invoice.IssuanceState != "issued" || invoice.ExternalInvoiceID == "" {
				return ErrInvoiceNotIssued
			}
			recordedAt := s.now().UTC()
			if request.PaidAt.After(recordedAt) {
				return ErrInvalidRequest
			}
			command = d.ManualConfirmation{
				MerchantID: actor.ID, PaymentID: paymentID, Request: request,
				RequestHash: hash, RecordedAt: recordedAt.Truncate(time.Microsecond),
			}
			if err := s.apply(ctx, r, &invoice, &p, &command, recordedAt); err != nil {
				return err
			}
			if err := r.ManualInvoiceConfirmations.Create(ctx, command); err != nil {
				return err
			}
		default:
			return err
		}
		result = manualResult(command, invoice, p.Status, s.now().UTC())
		return nil
	})
	if err != nil {
		return ports.ManualInvoiceConfirmationResult{}, err
	}
	return result, nil
}

func (s *ManualConfirmationService) GetManualInvoiceConfirmation(ctx context.Context, paymentID, commandID uuid.UUID, actor merchant.Merchant) (ports.ManualInvoiceConfirmationResult, error) {
	var result ports.ManualInvoiceConfirmationResult
	err := s.tx.WithinTx(ctx, func(ctx context.Context, r ports.Repositories) error {
		invoice, p, err := lockManualInvoice(ctx, r, actor.ID, paymentID)
		if err != nil {
			return err
		}
		command, err := r.ManualInvoiceConfirmations.Find(ctx, actor.ID, commandID)
		if err != nil {
			return err
		}
		if command.PaymentID != paymentID {
			return ErrNotFound
		}
		result = manualResult(command, invoice, p.Status, s.now().UTC())
		return nil
	})
	if err != nil {
		return ports.ManualInvoiceConfirmationResult{}, err
	}
	return result, nil
}

func lockManualInvoice(ctx context.Context, r ports.Repositories, merchantID, paymentID uuid.UUID) (d.Record, payment.Payment, error) {
	invoice, err := r.Invoices.LockByMerchantAndPaymentID(ctx, merchantID, paymentID)
	if err != nil {
		return d.Record{}, payment.Payment{}, err
	}
	p, err := r.Invoices.LockPayment(ctx, paymentID)
	if err != nil {
		return d.Record{}, payment.Payment{}, err
	}
	if p.MerchantID != merchantID {
		return d.Record{}, payment.Payment{}, ErrNotFound
	}
	return invoice, p, nil
}

func (s *ManualConfirmationService) apply(ctx context.Context, r ports.Repositories, invoice *d.Record, p *payment.Payment, command *d.ManualConfirmation, now time.Time) error {
	req := command.Request
	o := d.Observation{
		Kind: "settlement", OperationChannel: "manual", ExternalOperationID: req.BankReference,
		ExternalInvoiceID: invoice.ExternalInvoiceID, Reference: invoice.Reference,
		EvidenceMode: invoice.EvidenceMode, AmountMinor: req.AmountMinor, Currency: invoice.Request.Currency,
		RecipientAccount: invoice.Connection.Beneficiary.Account, PayerINN: invoice.Request.Payer.INN,
		FinalIncoming: true, ProviderOccurredAt: &req.PaidAt,
	}
	switch invoice.EvidenceMode {
	case "bank_credits":
		connection, identity, ok := s.identity.InvoiceOperationIdentity(invoice.Connection.ID)
		if ok && connection.ID == invoice.Connection.ID && connection.MerchantID == invoice.MerchantID && connection.EvidenceMode == invoice.EvidenceMode {
			o.FinancialKey = identity.BankKey(o.OperationChannel, o.ExternalOperationID)
			o.CanonicalFinancialKey = o.FinancialKey != ""
		}
	case "invoice_confirmation":
		o.FinalIncoming = req.AmountMinor == invoice.Request.AmountMinor
	}
	result, inserted, err := applyFinancialEvidence(ctx, r, invoice, p, o, d.ManualVerificationKind, &req.CommandID, now)
	if err != nil {
		return err
	}
	if result.Evidence != nil {
		command.FinancialKey = result.Evidence.FinancialKey
	}
	switch {
	case result.ReviewCode != "":
		command.Status = d.ManualRequiresReview
		command.ReviewCode = result.ReviewCode
	case !inserted:
		command.Status = d.ManualDuplicate
	case len(invoice.ReviewReasons) != 0:
		command.Status = d.ManualRequiresReview
		command.ReviewCode = invoice.ReviewReasons[0]
	default:
		command.Status = d.ManualApplied
	}
	return nil
}

func manualResult(command d.ManualConfirmation, invoice d.Record, status payment.Status, now time.Time) ports.ManualInvoiceConfirmationResult {
	return ports.ManualInvoiceConfirmationResult{
		Command:    command,
		Projection: ports.InvoiceGetResult{Invoice: visibleRecord(invoice, now), Status: status},
	}
}
