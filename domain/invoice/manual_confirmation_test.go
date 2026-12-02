package invoice

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestManualConfirmationCanonicalPayload(t *testing.T) {
	now := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	r := ManualConfirmationRequest{CommandID: uuid.New(), AmountMinor: 123, PaidAt: now, BankReference: " bank-1 ", OperatorID: "42"}
	first, hash, err := r.Normalize(now)
	if err != nil || first.Reason != nil || first.BankReference != "bank-1" {
		t.Fatalf("normalization: %+v, %v", first, err)
	}
	for _, reason := range []string{"", " \t\n "} {
		r.Reason = &reason
		_, replayHash, err := r.Normalize(now)
		if err != nil || replayHash != hash {
			t.Fatalf("blank comment must replay: %v", err)
		}
	}
	reason := " comment "
	r.Reason = &reason
	changed, changedHash, err := r.Normalize(now)
	if err != nil || changedHash == hash || changed.Reason == nil || *changed.Reason != "comment" {
		t.Fatalf("nonempty comment: %+v, %v", changed, err)
	}
	for _, mutate := range []func(*ManualConfirmationRequest){
		func(v *ManualConfirmationRequest) { v.PaidAt = now.Add(time.Second) },
		func(v *ManualConfirmationRequest) { v.AmountMinor = MaxAmountMinor + 1 },
		func(v *ManualConfirmationRequest) { v.BankReference = " " },
		func(v *ManualConfirmationRequest) { v.OperatorID = " " },
		func(v *ManualConfirmationRequest) { long := strings.Repeat("я", 1001); v.Reason = &long },
	} {
		candidate := r
		mutate(&candidate)
		if _, _, err := candidate.Normalize(now); err == nil {
			t.Errorf("accepted invalid request: %+v", candidate)
		}
	}
}
