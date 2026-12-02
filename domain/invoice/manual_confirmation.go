package invoice

import (
	"crypto/sha256"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

const (
	ManualApplied            = "applied"
	ManualDuplicate          = "duplicate"
	ManualRequiresReview     = "requires_review"
	ManualVerificationKind   = "merchant_manual_confirmation"
	manualBankReferenceLimit = 200
	manualReasonLimit        = 1000
)

type ManualConfirmationRequest struct {
	CommandID     uuid.UUID `json:"request_id"`
	AmountMinor   int64     `json:"amount_minor"`
	PaidAt        time.Time `json:"paid_at"`
	BankReference string    `json:"bank_reference"`
	Reason        *string   `json:"reason"`
	OperatorID    string    `json:"operator_id"`
}

type ManualConfirmation struct {
	MerchantID   uuid.UUID
	PaymentID    uuid.UUID
	Request      ManualConfirmationRequest
	RequestHash  [32]byte
	RecordedAt   time.Time
	FinancialKey string
	Status       string
	ReviewCode   string
}

func (r ManualConfirmationRequest) Normalize(now time.Time) (ManualConfirmationRequest, [32]byte, error) {
	r.PaidAt = r.PaidAt.UTC()
	r.BankReference = strings.TrimSpace(r.BankReference)
	r.OperatorID = strings.TrimSpace(r.OperatorID)
	if r.CommandID == uuid.Nil || r.AmountMinor < 1 || r.AmountMinor > MaxAmountMinor ||
		r.PaidAt.IsZero() || r.PaidAt.Year() < 1 || r.PaidAt.After(now) ||
		r.BankReference == "" || !validManualText(r.BankReference) || utf8.RuneCountInString(r.BankReference) > manualBankReferenceLimit ||
		r.OperatorID == "" || !validManualText(r.OperatorID) {
		return ManualConfirmationRequest{}, [32]byte{}, ErrInvalidRequest
	}
	if r.Reason != nil {
		reason := strings.TrimSpace(*r.Reason)
		if !validManualText(reason) || utf8.RuneCountInString(reason) > manualReasonLimit {
			return ManualConfirmationRequest{}, [32]byte{}, ErrInvalidRequest
		}
		r.Reason = nil
		if reason != "" {
			r.Reason = &reason
		}
	}
	body, err := json.Marshal(r)
	return r, sha256.Sum256(body), err
}

func validManualText(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}
