package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestValidateOpsConfigWithRawEnv(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.yaml")
	envPath := filepath.Join(root, "payment.env")
	t.Setenv("CONFIG_PATH", configPath)
	const native = `postgres:
  dsn: postgres://payment:p%24%23@db:5432/payment?sslmode=disable
providers:
  mock:
    webhook_secret: 'secret$with#literal'
`
	if err := os.WriteFile(configPath, []byte(native), 0600); err != nil {
		t.Fatal(err)
	}
	const value = "value$literal#with=equals"
	if err := os.WriteFile(envPath, []byte("SECURITY_ENCRYPTION_KEY="+value+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	env, err := readOpsEnv(envPath)
	if err != nil || env["SECURITY_ENCRYPTION_KEY"] != value {
		t.Fatal("raw dotenv changed the secret")
	}
	expected := configExpectation{Environment: "local", APIURL: "http://payment:8080",
		MerchantID: "04444444-4444-4444-8444-444444444444", Database: "payment",
		CallbackURL: "http://web/callback", Methods: []string{"card", "sbp"}}
	if err := validateOpsConfig(envPath, expected); err != nil {
		t.Fatal(err)
	}
	badURL := expected
	badURL.APIURL += "#"
	if err := validateOpsConfig(envPath, badURL); err == nil || err.Error() != "CONFIG_API_URL" {
		t.Fatalf("expected literal API URL mismatch, got %v", err)
	}
	badMerchant := expected
	badMerchant.MerchantID = strings.ReplaceAll(expected.MerchantID, "-", "")
	if err := validateOpsConfig(envPath, badMerchant); err == nil || err.Error() != "CONFIG_MERCHANT" {
		t.Fatalf("expected malformed merchant scope, got %v", err)
	}

	for _, endpoint := range []string{"wrong:5432", "db:5433"} {
		if err := os.WriteFile(configPath, []byte(strings.ReplaceAll(native, "db:5432", endpoint)), 0600); err != nil {
			t.Fatal(err)
		}
		if err := validateOpsConfig(envPath, expected); err == nil || err.Error() != "DATABASE_ENDPOINT" {
			t.Fatalf("expected database endpoint mismatch, got %v", err)
		}
	}
	if err := os.WriteFile(configPath, []byte(native), 0600); err != nil {
		t.Fatal(err)
	}

	if err := os.WriteFile(envPath, []byte("SECURITY_ENCRYPTION_KEY="+value+"\nHTTP_ADDR=127.0.0.1:8080\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := validateOpsConfig(envPath, expected); err == nil || err.Error() != "CONFIG_API_URL" {
		t.Fatalf("expected bind address mismatch, got %v", err)
	}
	if err := os.WriteFile(envPath, []byte("SECURITY_ENCRYPTION_KEY="+value+"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	expected.Methods = append(expected.Methods, "legal_entity_invoice")
	if err := validateOpsConfig(envPath, expected); err == nil {
		t.Fatal("invoice method accepted while invoice support is disabled")
	}
}
