package main

import (
	"bufio"
	"errors"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Seraf-seraf/payment/pkg/crypto"

	"github.com/Seraf-seraf/payment/pkg/config"
	"github.com/google/uuid"
)

type configExpectation struct {
	Environment              string   `json:"environment"`
	APIURL                   string   `json:"api_url"`
	MerchantID               string   `json:"merchant_id"`
	CallbackURL              string   `json:"callback_url"`
	Methods                  []string `json:"methods"`
	Database                 string   `json:"database"`
	MockEnabled              bool     `json:"mock_enabled"`
	MockWebhookSecretHash    string   `json:"mock_webhook_secret_hash"`
	InvoiceWebhookSecretHash string   `json:"invoice_webhook_secret_hash"`
	InvoiceConnectionID      string   `json:"invoice_connection_id"`
}

var supportedOpsEnvKeys = map[string]struct{}{
	"APP_MODE":                       {},
	"HTTP_ADDR":                      {},
	"SECURITY_ENCRYPTION_KEY":        {},
	"CLOUDPAYMENTS_PUBLIC_ID":        {},
	"CLOUDPAYMENTS_API_SECRET":       {},
	"TBANK_TERMINAL_KEY":             {},
	"TBANK_PASSWORD":                 {},
	"TBANK_NOTIFICATION_URL":         {},
	"PAYMENT_INVOICE_WEBHOOK_SECRET": {},
}

var quotedEnvValue = regexp.MustCompile(`^(".*"|'.*')$`)

// The mounted file uses the same literal-value format as Compose env_file raw.
func readOpsEnv(path string) (map[string]string, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("ENV_FILE")
	}
	defer file.Close()

	values := make(map[string]string)
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "#") {
			continue
		}
		key, value, found := strings.Cut(line, "=")
		_, allowed := supportedOpsEnvKeys[key]
		_, duplicate := values[key]
		if !found || !allowed || duplicate || strings.ContainsAny(value, "\r\x00") || quotedEnvValue.MatchString(value) {
			return nil, errors.New("ENV_SYNTAX")
		}
		values[key] = value
	}
	if scanner.Err() != nil {
		return nil, errors.New("ENV_FILE")
	}
	return values, nil
}

func validateOpsConfig(path string, expected configExpectation) error {
	env, err := readOpsEnv(path)
	if err != nil {
		return err
	}
	cfg, err := config.LoadWithEnv(opsConfigPath(), func(key string) string { return env[key] })
	if err != nil {
		return errors.New("CONFIG_INVALID")
	}
	if (expected.Environment != "local" && expected.Environment != "test") || cfg.App.Env != expected.Environment {
		return errors.New("CONFIG_ENVIRONMENT")
	}
	if cfg.App.Mode != "all" || cfg.Security.EncryptionKey == "" || !cfg.Outbox.Enabled || cfg.Outbox.WorkerCount != 1 {
		return errors.New("CONFIG_RUNTIME")
	}
	dsn, err := url.Parse(cfg.Postgres.DSN)
	if err != nil || dsn.Host != "db:5432" || dsn.RawQuery != "sslmode=disable" {
		return errors.New("DATABASE_ENDPOINT")
	}
	if _, err := paymentConnectionConfig(cfg.Postgres.DSN, expected.Database); err != nil {
		return errors.New("DATABASE_IDENTITY")
	}

	const apiHost = "payment:8080"
	if cfg.HTTP.Addr != ":8080" || expected.APIURL != "http://"+apiHost {
		return errors.New("CONFIG_API_URL")
	}
	merchantID, err := parseOpsUUID(expected.MerchantID)
	if err != nil || !validCallbackURL(expected.CallbackURL) {
		return errors.New("CONFIG_MERCHANT")
	}

	providers := cfg.Providers
	if !providers.Mock.Enabled || providers.Default != "mock" || strings.TrimSpace(providers.Mock.WebhookSecret) == "" ||
		providers.CloudPayments.Enabled || providers.CloudPayments.PublicID != "" || providers.CloudPayments.APISecret != "" ||
		providers.TBank.Enabled || providers.TBank.TerminalKey != "" || providers.TBank.Password != "" ||
		env["TBANK_NOTIFICATION_URL"] != "" {
		return errors.New("CONFIG_MOCK")
	}
	if expected.MockEnabled && (cfg.Outbox.PollInterval != time.Second ||
		((slices.Contains(expected.Methods, "card") || slices.Contains(expected.Methods, "sbp")) &&
			crypto.SHA256Hex(providers.Mock.WebhookSecret) != expected.MockWebhookSecretHash)) {
		return errors.New("CONFIG_MOCK_WEBHOOK")
	}
	if cfg.Invoices.Enabled != slices.Contains(expected.Methods, "legal_entity_invoice") {
		return errors.New("CONFIG_INVOICE")
	}
	for _, method := range expected.Methods {
		switch method {
		case "card", "sbp":
		case "legal_entity_invoice":
			if !cfg.Invoices.Enabled || !cfg.Invoices.WorkerEnabled {
				return errors.New("CONFIG_INVOICE")
			}
		default:
			return errors.New("CONFIG_METHOD")
		}
	}
	if !cfg.Invoices.Enabled {
		if len(cfg.Invoices.Connections) != 0 || env["PAYMENT_INVOICE_WEBHOOK_SECRET"] != "" {
			return errors.New("CONFIG_INVOICE")
		}
		return nil
	}
	if !slices.Contains(cfg.Invoices.MockHTTP.APIHosts, apiHost) ||
		!slices.Contains(cfg.Invoices.MockHTTP.CallbackURLs, expected.CallbackURL) {
		return errors.New("CONFIG_INVOICE_URL")
	}
	if len(cfg.Invoices.Connections) != 1 {
		return errors.New("CONFIG_INVOICE_MERCHANT")
	}
	connection := cfg.Invoices.Connections[0]
	id, err := parseOpsUUID(connection.ID)
	invoiceMerchant, merchantErr := parseOpsUUID(connection.MerchantID)
	secret := env[connection.WebhookSecretEnv]
	if err != nil || id == merchantID || merchantErr != nil || invoiceMerchant != merchantID ||
		connection.ProviderKind != "mock_invoice" || connection.WebhookSecretEnv != "PAYMENT_INVOICE_WEBHOOK_SECRET" ||
		strings.TrimSpace(secret) == "" || connection.EvidenceMode != "bank_credits" ||
		connection.CreationReplay != "provider_idempotent" || connection.OperationIDStrategy != "shared_operation_id" {
		return errors.New("CONFIG_INVOICE_MERCHANT")
	}
	if expected.MockEnabled && (cfg.Invoices.PollInterval != time.Second || id.String() != expected.InvoiceConnectionID ||
		crypto.SHA256Hex(secret) != expected.InvoiceWebhookSecretHash) {
		return errors.New("CONFIG_INVOICE_WEBHOOK")
	}
	return nil
}

func parseOpsUUID(value string) (uuid.UUID, error) {
	id, err := uuid.Parse(value)
	if err != nil || !strings.EqualFold(id.String(), value) || id.Variant() != uuid.RFC4122 || id.Version() < 1 || id.Version() > 8 {
		return uuid.Nil, errors.New("INVALID_UUID")
	}
	return id, nil
}

func validCallbackURL(value string) bool {
	parsed, err := url.Parse(value)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") &&
		parsed.Hostname() != "" && parsed.Path != "" && parsed.User == nil && parsed.Fragment == ""
}
