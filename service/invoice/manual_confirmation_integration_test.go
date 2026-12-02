//go:build functional

package invoice_test

import (
	"context"
	"errors"
	"testing"
	"time"

	d "github.com/Seraf-seraf/payment/domain/invoice"
	"github.com/Seraf-seraf/payment/domain/merchant"
	"github.com/Seraf-seraf/payment/ports"
	service "github.com/Seraf-seraf/payment/service/invoice"
	"github.com/google/uuid"
)

func TestFunctionalManualReplayAndAutomaticDedup(t *testing.T) {
	for _, automaticFirst := range []bool{false, true} {
		name := "manual then webhook"
		if automaticFirst {
			name = "webhook then manual"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, "bank_credits", "recover_only")
			h.run(t)
			registry := manualRegistry{h.registry.connection, d.OperationIdentity{Strategy: "shared_operation_id"}}
			svc := service.NewManualConfirmationService(h.tx, registry, func() time.Time { return h.now })
			actor := merchant.Merchant{ID: h.registry.connection.MerchantID}
			req := d.ManualConfirmationRequest{CommandID: uuid.New(), AmountMinor: 10000, PaidAt: h.now, BankReference: "credit-1", OperatorID: "17"}
			observation := h.credit("unused", req.AmountMinor)
			observation.ProviderOccurredAt = &req.PaidAt
			router, _ := h.notificationRouter(t, "shared_operation_id", nil, nil)
			send := func() {
				postInvoiceNotification(t, router, notificationPayload(t, observation, uuid.NewString(), req.BankReference, "webhook"), 200)
				h.run(t)
			}
			callbacks := h.count(t, "SELECT count(*) FROM outbox_events")
			want := d.ManualApplied
			if automaticFirst {
				send()
				want = d.ManualDuplicate
			}
			result, err := svc.ConfirmManualInvoicePayment(t.Context(), h.record.PaymentID, req, actor)
			must(t, err)
			if result.Command.Status != want || result.Projection.Invoice.CreditedMinor != req.AmountMinor {
				t.Fatalf("command=%+v projection=%+v", result.Command, result.Projection)
			}
			send()
			replay, err := svc.ConfirmManualInvoicePayment(t.Context(), h.record.PaymentID, req, actor)
			must(t, err)
			read, err := svc.GetManualInvoiceConfirmation(t.Context(), h.record.PaymentID, req.CommandID, actor)
			must(t, err)
			if replay.Command.Status != want || read.Command.Status != want || read.Projection.Invoice.Revision != result.Projection.Invoice.Revision {
				t.Fatal("command or projection changed after replay")
			}
			changed := req
			changed.AmountMinor--
			_, err = svc.ConfirmManualInvoicePayment(t.Context(), h.record.PaymentID, changed, actor)
			if !errors.Is(err, service.ErrIdempotencyConflict) {
				t.Fatalf("changed body: %v", err)
			}
			_, err = svc.GetManualInvoiceConfirmation(t.Context(), h.record.PaymentID, req.CommandID, merchant.Merchant{ID: uuid.New()})
			if !errors.Is(err, service.ErrNotFound) {
				t.Fatalf("merchant isolation: %v", err)
			}
			if h.count(t, "SELECT count(*) FROM invoice_manual_confirmations") != 1 || h.count(t, "SELECT count(*) FROM invoice_evidence") != 1 || h.count(t, "SELECT count(*) FROM outbox_events") != callbacks+1 {
				t.Fatal("replay or automatic event duplicated a financial effect")
			}
		})
	}
}

func TestFunctionalManualDoesNotCreditLegacyPaddedBankKeyTwice(t *testing.T) {
	for _, automaticFirst := range []bool{true, false} {
		name := "manual before padded webhook"
		if automaticFirst {
			name = "legacy webhook before manual"
		}
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, "bank_credits", "recover_only")
			h.run(t)
			registry := manualRegistry{h.registry.connection, d.OperationIdentity{Strategy: "shared_operation_id"}}
			svc := service.NewManualConfirmationService(h.tx, registry, func() time.Time { return h.now })
			actor := merchant.Merchant{ID: h.registry.connection.MerchantID}
			req := d.ManualConfirmationRequest{
				CommandID: uuid.New(), AmountMinor: 4000, PaidAt: h.now, BankReference: "credit-legacy", OperatorID: "17",
			}
			observation := h.credit("unused", req.AmountMinor)
			observation.ProviderOccurredAt = &req.PaidAt
			router, _ := h.notificationRouter(t, "shared_operation_id", nil, nil)
			deliverLegacy := func() {
				postInvoiceNotification(t, router, notificationPayload(t, observation, uuid.NewString(), " "+req.BankReference+"\u00a0", "webhook"), 200)
				h.run(t)
			}
			want := d.ManualApplied
			if automaticFirst {
				legacy := observation
				legacy.FinancialKey = "bank: " + req.BankReference + "\u00a0"
				h.inbox(t, legacy)
				h.run(t)
				deliverLegacy()
				if got := h.load(t); len(got.ReviewReasons) != 0 || got.CreditedMinor != req.AmountMinor {
					t.Fatalf("same legacy key with new event ID: %+v", got)
				}
				want = d.ManualRequiresReview
			}
			result, err := svc.ConfirmManualInvoicePayment(t.Context(), h.record.PaymentID, req, actor)
			must(t, err)
			if result.Command.Status != want || (automaticFirst && result.Command.ReviewCode != "operation_changed") {
				t.Fatalf("unexpected result: %+v", result.Command)
			}
			deliverLegacy()
			got := h.load(t)
			if got.CreditedMinor != req.AmountMinor || len(got.ReviewReasons) != 1 || got.ReviewReasons[0] != "operation_changed" {
				t.Fatalf("ambiguous variant changed coverage or was not flagged: %+v", got)
			}
			if h.count(t, "SELECT count(*) FROM invoice_evidence") != 1 {
				t.Fatal("duplicate bank evidence persisted")
			}
		})
	}
}

type manualRegistry struct {
	connection d.Connection
	identity   d.OperationIdentity
}

func (r manualRegistry) InvoiceOperationIdentity(id string) (d.Connection, d.OperationIdentity, bool) {
	return r.connection, r.identity, id == r.connection.ID
}

func TestFunctionalManualConcurrentWithAutomaticSettlement(t *testing.T) {
	h := newHarness(t, "bank_credits", "recover_only")
	h.run(t)
	clock := func() time.Time { return h.now }
	identity := manualRegistry{h.registry.connection, d.OperationIdentity{Strategy: "shared_operation_id"}}
	actor := merchant.Merchant{ID: h.registry.connection.MerchantID}
	req := d.ManualConfirmationRequest{CommandID: uuid.New(), AmountMinor: 10000, PaidAt: h.now, BankReference: "credit-concurrent", OperatorID: "17"}
	o := h.credit("bank:"+req.BankReference, req.AmountMinor)
	o.ProviderOccurredAt = &req.PaidAt
	h.inbox(t, o)
	callbacks := h.count(t, "SELECT count(*) FROM outbox_events")
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	inserted, autoAttempt, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	manualTx := manualGatedTx{h.tx, func(r ports.InvoiceRepository) ports.InvoiceRepository {
		return &manualGatedRepo{InvoiceRepository: r, inserted: inserted, release: release}
	}}
	autoTx := manualGatedTx{h.tx, func(r ports.InvoiceRepository) ports.InvoiceRepository {
		return &manualGatedRepo{InvoiceRepository: r, autoAttempt: autoAttempt}
	}}
	worker, err := service.NewWorker(autoTx, h.registry, clock, service.WorkerConfig{PollInterval: time.Second, BatchSize: 20, MaxAttempts: 3}, nil)
	must(t, err)
	svc := service.NewManualConfirmationService(manualTx, identity, clock)
	manualDone, autoDone := make(chan error, 1), make(chan error, 1)
	go func() {
		result, err := svc.ConfirmManualInvoicePayment(ctx, h.record.PaymentID, req, actor)
		if err == nil && result.Command.Status != d.ManualApplied {
			err = errors.New("manual winner did not report applied")
		}
		manualDone <- err
	}()
	select {
	case <-inserted:
	case err := <-manualDone:
		t.Fatalf("manual command did not reach evidence insertion: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	go func() { autoDone <- worker.RunOnce(ctx) }()
	select {
	case <-autoAttempt:
	case err := <-autoDone:
		t.Fatalf("automatic command did not reach invoice lock: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	close(release)
	must(t, <-manualDone)
	must(t, <-autoDone)
	if h.load(t).CreditedMinor != req.AmountMinor || h.count(t, "SELECT count(*) FROM invoice_evidence") != 1 || h.count(t, "SELECT count(*) FROM outbox_events") != callbacks+1 || h.count(t, "SELECT count(*) FROM invoice_inbox WHERE state='processed'") != 1 {
		t.Fatal("parallel commands did not converge on one financial fact and callback")
	}
}

type manualGatedTx struct {
	ports.TransactionManager
	wrap func(ports.InvoiceRepository) ports.InvoiceRepository
}

func (tx manualGatedTx) WithinTx(ctx context.Context, f func(context.Context, ports.Repositories) error) error {
	return tx.TransactionManager.WithinTx(ctx, func(ctx context.Context, r ports.Repositories) error {
		r.Invoices = tx.wrap(r.Invoices)
		return f(ctx, r)
	})
}

type manualGatedRepo struct {
	ports.InvoiceRepository
	inserted    chan<- struct{}
	release     <-chan struct{}
	autoAttempt chan<- struct{}
}

func (r *manualGatedRepo) RecordEvidence(ctx context.Context, evidence d.Evidence) (bool, bool, error) {
	inserted, conflict, err := r.InvoiceRepository.RecordEvidence(ctx, evidence)
	if r.inserted != nil && err == nil && inserted {
		close(r.inserted)
		select {
		case <-r.release:
		case <-ctx.Done():
			return false, false, ctx.Err()
		}
	}
	return inserted, conflict, err
}

func (r *manualGatedRepo) Lock(ctx context.Context, id uuid.UUID) (d.Record, error) {
	if r.autoAttempt != nil {
		close(r.autoAttempt)
		r.autoAttempt = nil
	}
	return r.InvoiceRepository.Lock(ctx, id)
}

func TestFunctionalManualAtomicRollbackAndReadback(t *testing.T) {
	h := newHarness(t, "bank_credits", "recover_only")
	h.run(t)
	identity := manualRegistry{h.registry.connection, d.OperationIdentity{Strategy: "shared_operation_id"}}
	tx := &failOutboxTx{base: h.tx, fail: true}
	svc := service.NewManualConfirmationService(tx, identity, func() time.Time { return h.now })
	actor := merchant.Merchant{ID: h.registry.connection.MerchantID}
	req := d.ManualConfirmationRequest{CommandID: uuid.New(), AmountMinor: 4000, PaidAt: h.now, BankReference: "credit-rollback", OperatorID: "17"}
	_, err := svc.ConfirmManualInvoicePayment(t.Context(), h.record.PaymentID, req, actor)
	if err == nil {
		t.Fatal("outbox failure was swallowed")
	}
	if h.load(t).CreditedMinor != 0 || h.count(t, "SELECT count(*) FROM invoice_evidence") != 0 || h.count(t, "SELECT count(*) FROM invoice_manual_confirmations") != 0 {
		t.Fatal("failed transaction left a partial payment or audit")
	}
	_, err = svc.ConfirmManualInvoicePayment(t.Context(), h.record.PaymentID, req, actor)
	must(t, err)
	read, err := svc.GetManualInvoiceConfirmation(t.Context(), h.record.PaymentID, req.CommandID, actor)
	must(t, err)
	if read.Command.Status != d.ManualApplied || read.Projection.Invoice.FundingState != "partial" || read.Projection.Invoice.CreditedMinor != req.AmountMinor {
		t.Fatalf("GET after lost response: %+v", read)
	}
	for i, amount := range []int64{6000, 1000} {
		req.CommandID = uuid.New()
		req.BankReference += "-next"
		req.AmountMinor = amount
		result, err := svc.ConfirmManualInvoicePayment(t.Context(), h.record.PaymentID, req, actor)
		must(t, err)
		want := []string{d.ManualApplied, d.ManualRequiresReview}[i]
		wantFunding := []string{"paid", "overpaid"}[i]
		if result.Command.Status != want || result.Projection.Invoice.FundingState != wantFunding {
			t.Fatalf("result=%+v", result)
		}
	}
}

func TestFunctionalManualAggregateAndDeadline(t *testing.T) {
	for _, tc := range []struct {
		name, mode, strategy string
		amount, credited     int64
		deadlineOffset       time.Duration
		status               string
	}{
		{"full aggregate", "invoice_confirmation", "", 10000, 10000, -time.Nanosecond, d.ManualApplied},
		{"partial aggregate", "invoice_confirmation", "", 4000, 0, -time.Hour, d.ManualRequiresReview},
		{"unknown bank mapping", "bank_credits", "mapped_operation_id", 10000, 0, -time.Hour, d.ManualRequiresReview},
		{"exact deadline", "bank_credits", "shared_operation_id", 10000, 10000, 0, d.ManualRequiresReview},
		{"elapsed deadline", "bank_credits", "shared_operation_id", 10000, 10000, time.Second, d.ManualRequiresReview},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newHarness(t, tc.mode, "recover_only")
			identity := manualRegistry{h.registry.connection, d.OperationIdentity{Strategy: tc.strategy}}
			svc := service.NewManualConfirmationService(h.tx, identity, func() time.Time { return h.now })
			actor := merchant.Merchant{ID: h.registry.connection.MerchantID}
			req := d.ManualConfirmationRequest{CommandID: uuid.New(), AmountMinor: tc.amount, PaidAt: h.now, BankReference: "credit-boundary", OperatorID: "17"}
			_, err := svc.ConfirmManualInvoicePayment(t.Context(), h.record.PaymentID, req, actor)
			if !errors.Is(err, service.ErrInvoiceNotIssued) {
				t.Fatalf("before issue: %v", err)
			}
			h.run(t)
			h.now = h.record.Request.AcceptUntil.Add(tc.deadlineOffset)
			result, err := svc.ConfirmManualInvoicePayment(t.Context(), h.record.PaymentID, req, actor)
			must(t, err)
			projection := result.Projection.Invoice
			if result.Command.Status != tc.status || projection.CreditedMinor != tc.credited {
				t.Fatalf("result=%+v", result)
			}
			if tc.credited == 0 && h.count(t, "SELECT count(*) FROM invoice_evidence") != 0 {
				t.Fatal("unresolved evidence was persisted as a financial fact")
			}
			if tc.mode == "invoice_confirmation" && tc.credited > 0 {
				o := h.credit("unused", req.AmountMinor)
				o.ExternalInvoiceID = projection.ExternalInvoiceID
				o.ProviderOccurredAt = &req.PaidAt
				router, _ := h.notificationRouter(t, "", nil, nil)
				postInvoiceNotification(t, router, notificationPayload(t, o, uuid.NewString(), "", "webhook"), 200)
				h.run(t)
				if h.load(t).Revision != projection.Revision || h.count(t, "SELECT count(*) FROM invoice_evidence") != 1 {
					t.Fatal("automatic aggregate duplicated manual final settlement")
				}
			}
		})
	}
}
