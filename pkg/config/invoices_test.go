package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestInvoicesDefaultsAndExample(t *testing.T) {
	for _, path := range []string{"", "../../configs/config.example.yaml"} {
		cfg, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		c := cfg.Invoices
		if c.Enabled || !c.WorkerEnabled || c.PollInterval != 60*time.Second || c.CommandBatchSize != 20 || c.CommandLease != 60*time.Second || c.ProviderTimeout != 10*time.Second || c.MaxAttempts != 10 || c.ReconcileInterval != 10*time.Minute || c.ExpiredReconcileInterval != 24*time.Hour {
			t.Fatalf("defaults %s: %+v", path, c)
		}
	}
}
func TestInvoicesLeaseTimeoutValidation(t *testing.T) {
	for _, lease := range []string{"9s", "10s", "11s"} {
		t.Run(lease, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte("invoices:\n  enabled: true\n  command_lease: "+lease+"\n  provider_timeout: 10s\n"), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if (err == nil) != (lease == "11s") {
				t.Fatalf("lease %s: %v", lease, err)
			}
		})
	}
}

func TestInvoicesMockHTTPValidation(t *testing.T) {
	valid := `app:
  env: local
invoices:
  enabled: true
  mock_http:
    api_hosts: ["payment:8080"]
    callback_urls: ["http://web/api/v1/internal/payment/callback"]
  connections:
    - provider_kind: mock_invoice
`
	tests := []struct {
		name    string
		yaml    string
		wantErr bool
	}{
		{name: "local mock invoice", yaml: valid},
		{name: "test mock invoice", yaml: strings.Replace(valid, "env: local", "env: test", 1)},
		{name: "production", yaml: strings.Replace(valid, "env: local", "env: production", 1), wantErr: true},
		{name: "without mock invoice", yaml: strings.Replace(valid, "    - provider_kind: mock_invoice\n", "", 1), wantErr: true},
		{name: "mixed connection providers", yaml: strings.Replace(valid, "    - provider_kind: mock_invoice\n", "    - provider_kind: mock_invoice\n    - provider_kind: bank_invoice\n", 1), wantErr: true},
		{name: "API host without port", yaml: strings.Replace(valid, "payment:8080", "payment", 1), wantErr: true},
		{name: "API host wildcard", yaml: strings.Replace(valid, "payment:8080", "*:8080", 1), wantErr: true},
		{name: "invalid API host", yaml: strings.Replace(valid, "payment:8080", "bad_host:8080", 1), wantErr: true},
		{name: "invalid port", yaml: strings.Replace(valid, "payment:8080", "payment:99999", 1), wantErr: true},
		{name: "disabled", yaml: strings.Replace(valid, "  enabled: true\n", "  enabled: false\n", 1), wantErr: true},
		{name: "callback URL with query", yaml: strings.Replace(valid, "callback\"]", "callback?x=1\"]", 1), wantErr: true},
		{name: "callback URL wildcard", yaml: strings.Replace(valid, "http://web/", "http://*/", 1), wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			if err := os.WriteFile(path, []byte(test.yaml), 0600); err != nil {
				t.Fatal(err)
			}
			_, err := Load(path)
			if (err != nil) != test.wantErr {
				t.Fatalf("Load() error = %v, wantErr %v", err, test.wantErr)
			}
		})
	}
}
