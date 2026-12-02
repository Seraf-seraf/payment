package httpapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	d "github.com/Seraf-seraf/payment/domain/invoice"
	"github.com/Seraf-seraf/payment/domain/merchant"
	"github.com/Seraf-seraf/payment/ports"
	"github.com/google/uuid"
	openapi_types "github.com/oapi-codegen/runtime/types"
)

func limitManualInvoiceBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/api/v1/invoice-payments/") && strings.HasSuffix(r.URL.Path, "/manual-confirmations") {
			data, err := readLimitedInvoiceBody(w, r)
			if err != nil {
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(data))
			r.ContentLength = int64(len(data))
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) ConfirmManualInvoicePayment(w http.ResponseWriter, r *http.Request, paymentID openapi_types.UUID, params ConfirmManualInvoicePaymentParams) {
	if !s.invoiceTransportAllowed(r) {
		writeError(w, http.StatusBadRequest, "TLS_REQUIRED", "Для удалённых запросов требуется TLS.")
		return
	}
	rawBody, err := readBody(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Некорректное тело запроса.")
		return
	}
	actor, ok := s.authenticate(w, r.Context(), CreatePaymentParams{
		XAPIKey: params.XAPIKey, XTimestamp: params.XTimestamp, XSignature: params.XSignature,
	}, rawBody)
	if !ok {
		return
	}
	var command d.ManualConfirmationRequest
	decoder := json.NewDecoder(bytes.NewReader(rawBody))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&command); err != nil {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Некорректное тело запроса.")
		return
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Некорректное тело запроса.")
		return
	}
	if command.CommandID == uuid.Nil || uuid.UUID(params.IdempotencyKey) != command.CommandID {
		writeError(w, http.StatusBadRequest, "VALIDATION_ERROR", "Idempotency-Key должен совпадать с request_id.")
		return
	}
	if s.manualInvoices == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Подтверждение оплаты счёта недоступно.")
		return
	}
	result, err := s.manualInvoices.ConfirmManualInvoicePayment(r.Context(), uuid.UUID(paymentID), command, actor)
	s.writeManualInvoiceResult(w, actor, result, err)
}

func (s *Server) GetManualInvoiceConfirmation(w http.ResponseWriter, r *http.Request, paymentID, commandID openapi_types.UUID, params GetManualInvoiceConfirmationParams) {
	if !s.invoiceTransportAllowed(r) {
		writeError(w, http.StatusBadRequest, "TLS_REQUIRED", "Для удалённых запросов требуется TLS.")
		return
	}
	actor, ok := s.authenticate(w, r.Context(), CreatePaymentParams{
		XAPIKey: params.XAPIKey, XTimestamp: params.XTimestamp, XSignature: params.XSignature,
	}, nil)
	if !ok {
		return
	}
	if s.manualInvoices == nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Подтверждение оплаты счёта недоступно.")
		return
	}
	result, err := s.manualInvoices.GetManualInvoiceConfirmation(r.Context(), uuid.UUID(paymentID), uuid.UUID(commandID), actor)
	s.writeManualInvoiceResult(w, actor, result, err)
}

func (s *Server) writeManualInvoiceResult(w http.ResponseWriter, actor merchant.Merchant, result ports.ManualInvoiceConfirmationResult, err error) {
	if err != nil {
		s.writeInvoiceError(w, err, actor.ID)
		return
	}
	invoice := result.Projection.Invoice
	projection, err := invoicePaymentResponse(invoice, result.Projection.Status)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "SERVICE_UNAVAILABLE", "Сервис временно недоступен.")
		return
	}
	cmd := result.Command
	response := ManualInvoiceConfirmationResponse{
		CommandId: cmd.Request.CommandID, MerchantId: cmd.MerchantID, PaymentId: cmd.PaymentID,
		OrderId: invoice.Request.OrderID, InvoiceReference: invoice.Reference,
		AcceptUntil: invoice.Request.AcceptUntil.UTC(), Currency: invoice.Request.Currency,
		AmountMinor: cmd.Request.AmountMinor, PaidAt: cmd.Request.PaidAt.UTC(), RecordedAt: cmd.RecordedAt.UTC(),
		BankReference: cmd.Request.BankReference, Reason: cmd.Request.Reason, OperatorId: cmd.Request.OperatorID,
		Status: ManualInvoiceConfirmationResponseStatus(cmd.Status), Projection: projection,
	}
	if cmd.ReviewCode != "" {
		response.ReviewCode = &cmd.ReviewCode
	}
	writeJSON(w, http.StatusOK, response)
}
