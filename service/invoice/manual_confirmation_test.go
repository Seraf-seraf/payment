package invoice

import (
	"errors"
	"testing"
	"time"

	d "github.com/Seraf-seraf/payment/domain/invoice"
	"github.com/Seraf-seraf/payment/domain/merchant"
	"github.com/google/uuid"
)

func TestManualConfirmationRejectsFutureTimeBeforePersistence(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	svc := NewManualConfirmationService(nil, nil, func() time.Time { return now })
	req := d.ManualConfirmationRequest{
		CommandID: uuid.New(), AmountMinor: 123, PaidAt: now.Add(time.Second),
		BankReference: "credit-1", OperatorID: "17",
	}
	_, err := svc.ConfirmManualInvoicePayment(t.Context(), uuid.New(), req, merchant.Merchant{ID: uuid.New()})
	if !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("future settlement: %v", err)
	}
}
