package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	d "github.com/Seraf-seraf/payment/domain/invoice"
	"github.com/Seraf-seraf/payment/domain/merchant"
	"github.com/Seraf-seraf/payment/ports"
	service "github.com/Seraf-seraf/payment/service/invoice"
	"github.com/google/uuid"
)

type manualHTTPStub struct {
	ports.InvoiceUseCase
	result ports.ManualInvoiceConfirmationResult
	posted int
	read   int
}

func (s *manualHTTPStub) ConfirmManualInvoicePayment(_ context.Context, paymentID uuid.UUID, request d.ManualConfirmationRequest, actor merchant.Merchant) (ports.ManualInvoiceConfirmationResult, error) {
	s.posted++
	if actor.ID != s.result.Command.MerchantID || paymentID != s.result.Command.PaymentID {
		return ports.ManualInvoiceConfirmationResult{}, service.ErrNotFound
	}
	s.result.Command.Request = request
	return s.result, nil
}

func (s *manualHTTPStub) GetManualInvoiceConfirmation(_ context.Context, paymentID, commandID uuid.UUID, actor merchant.Merchant) (ports.ManualInvoiceConfirmationResult, error) {
	s.read++
	cmd := s.result.Command
	if cmd.MerchantID != actor.ID || cmd.PaymentID != paymentID || cmd.Request.CommandID != commandID {
		return ports.ManualInvoiceConfirmationResult{}, service.ErrNotFound
	}
	return s.result, nil
}

func TestManualInvoiceHTTPContract(t *testing.T) {
	merchantID, paymentID, commandID := uuid.New(), uuid.New(), uuid.New()
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	svc := &manualHTTPStub{result: ports.ManualInvoiceConfirmationResult{
		Command: d.ManualConfirmation{MerchantID: merchantID, PaymentID: paymentID, RecordedAt: now, Status: d.ManualApplied},
		Projection: ports.InvoiceGetResult{Status: "pending", Invoice: d.Record{
			PaymentID: paymentID, MerchantID: merchantID, Reference: "INV-REF", IssuanceState: "issued", FundingState: "partial", Revision: 5, CreditedMinor: 123,
			Request: d.Request{OrderID: "order-17", Currency: "RUB", AmountMinor: 400, AcceptUntil: now.Add(time.Hour)},
		}},
	}}
	router := func(id uuid.UUID) http.Handler {
		return NewRouter(slog.New(slog.NewTextHandler(io.Discard, nil)), fixedMerchantAuth{merchantID: id}, &noopPayments{}, svc, nil, time.Minute)
	}
	post := "/api/v1/invoice-payments/" + paymentID.String() + "/manual-confirmations"
	get := post + "/" + commandID.String()
	body := fmt.Sprintf(`{"request_id":%q,"paid_at":"2026-12-01T13:00:00+03:00","bank_reference":"op-1","operator_id":"17","reason":null,"amount_minor":123}`, commandID)
	for _, tc := range []struct {
		name, method, path, body string
		id, key                  uuid.UUID
		badSignature             bool
		want                     int
	}{
		{"wrong signature", "POST", post, body, merchantID, commandID, true, 401},
		{"idempotency mismatch", "POST", post, body, merchantID, uuid.New(), false, 400},
		{"offset missing", "POST", post, strings.Replace(body, "+03:00", "", 1), merchantID, commandID, false, 400},
		{"unexpected merchant", "POST", post, body, uuid.New(), commandID, false, 404},
		{"submit", "POST", post, body, merchantID, commandID, false, 200},
		{"read signed empty body", "GET", get, "", merchantID, uuid.Nil, false, 200},
		{"read merchant isolation", "GET", get, "", uuid.New(), uuid.Nil, false, 404},
		{"wrong get signature", "GET", get, "", merchantID, uuid.Nil, true, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := signedInvoiceRequest(tc.method, tc.path, tc.body, tc.key)
			if tc.badSignature {
				req.Header.Set("X-Signature", strings.Repeat("0", 64))
			}
			rec := httptest.NewRecorder()
			router(tc.id).ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want == http.StatusOK {
				var result ManualInvoiceConfirmationResponse
				if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
					t.Fatal(err)
				}
				if result.CommandId != commandID || result.MerchantId != merchantID || result.PaymentId != paymentID || result.OrderId != "order-17" || result.InvoiceReference != "INV-REF" || result.AmountMinor != 123 || result.Reason != nil || !result.PaidAt.Equal(now) || result.Projection.Revision != 5 {
					t.Fatalf("response contract: %+v", result)
				}
			}
		})
	}
	if svc.posted != 2 || svc.read != 2 {
		t.Fatalf("unexpected call counts: POST=%d GET=%d", svc.posted, svc.read)
	}
}
