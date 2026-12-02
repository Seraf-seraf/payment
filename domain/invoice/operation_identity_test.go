package invoice

import "testing"

func TestOperationIdentityAcrossChannels(t *testing.T) {
	for _, tc := range []struct{ strategy, channel, id, key string }{
		{"shared_operation_id", "manual", " bank-1 ", "bank:bank-1"},
		{"shared_operation_id", "webhook", "bank-1", "bank:bank-1"},
		{"shared_operation_id", "webhook", " bank-1 ", "bank: bank-1 "},
		{"mapped_operation_id", "manual", "statement-1", "bank:bank-1"},
		{"mapped_operation_id", "", "notify-1", "bank:bank-1"},
		{"mapped_operation_id", "statement", "statement-1", ""},
	} {
		resolver := OperationIdentity{Strategy: tc.strategy, Aliases: map[string]string{"manual:statement-1": "bank-1", "webhook:notify-1": "bank-1"}}
		if key := resolver.BankKey(tc.channel, tc.id); key != tc.key {
			t.Errorf("%s/%s/%s: got %q, want %q", tc.strategy, tc.channel, tc.id, key, tc.key)
		}
	}
}
