package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestValidateOpsConfigWithRawEnv(t *testing.T) {
	root := t.TempDir()
	configPath := filepath.Join(root, "config.yaml")
	envPath := filepath.Join(root, "payment.env")
	t.Setenv("CONFIG_PATH", configPath)
	if err := os.WriteFile(configPath, []byte(`postgres:
  dsn: postgres://payment:p%24%23@db:5432/payment?sslmode=disable
providers:
  mock:
    webhook_secret: 'secret$with#literal'
`), 0600); err != nil {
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
	expected.Methods = append(expected.Methods, "legal_entity_invoice")
	if err := validateOpsConfig(envPath, expected); err == nil {
		t.Fatal("invoice method accepted while invoice support is disabled")
	}
}
