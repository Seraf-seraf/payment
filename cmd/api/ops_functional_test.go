//go:build functional

package main

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"

	"github.com/Seraf-seraf/payment/internal/testpostgres"
	"github.com/jackc/pgx/v5"
)

func TestMain(m *testing.M) { os.Exit(testpostgres.Run(m)) }

func TestFunctionalPaymentOps(t *testing.T) {
	const database = "payment_ops_test"
	adminDSN := testpostgres.ClusterDSN(t)
	dsn, err := url.Parse(adminDSN)
	requireOpsOK(t, err)
	dsn.User = url.UserPassword(database, "ops$secret#password")
	dsn.Path = "/" + database

	configPath := t.TempDir() + "/config.yaml"
	requireOpsOK(t, os.WriteFile(configPath, []byte("postgres:\n  dsn: "+dsn.String()+"\n"), 0600))
	t.Setenv("CONFIG_PATH", configPath)
	t.Setenv("SECURITY_ENCRYPTION_KEY", "encryption$secret#key")
	t.Setenv("PAYMENT_MIGRATIONS_DIR", "../../migrations")
	ctx := t.Context()

	provision := `{"database":"payment_ops_test","admin_dsn":"` + adminDSN + `"}`
	schema := `{"database":"payment_ops_test"}`
	admin, err := pgx.Connect(ctx, adminDSN)
	requireOpsOK(t, err)
	defer admin.Close(context.Background())
	_, err = admin.Exec(ctx, "CREATE ROLE payment_ops_test LOGIN PASSWORD 'unexpected'")
	requireOpsOK(t, err)
	expectOpsError(t, runOps(ctx, []string{"ops", "ensure-database"}, strings.NewReader(provision)), "DATABASE_PAYMENT_CONNECTION")
	var exists bool
	requireOpsOK(t, admin.QueryRow(ctx, "SELECT EXISTS (SELECT FROM pg_database WHERE datname = $1)", database).Scan(&exists))
	if exists {
		t.Fatal("database was created despite a credential conflict")
	}
	_, err = admin.Exec(ctx, "DROP ROLE payment_ops_test")
	requireOpsOK(t, err)

	testConcurrentOps(t, ctx, "ensure-database", provision)
	requireOpsOK(t, runOps(ctx, []string{"ops", "ensure-database"}, strings.NewReader(provision)))

	_, err = admin.Exec(ctx, "GRANT pg_read_all_data TO payment_ops_test")
	requireOpsOK(t, err)
	expectOpsError(t, runOps(ctx, []string{"ops", "ensure-database"}, strings.NewReader(provision)), "DATABASE_ROLE_PRIVILEGES")
	_, err = admin.Exec(ctx, "REVOKE pg_read_all_data FROM payment_ops_test")
	requireOpsOK(t, err)
	_, err = admin.Exec(ctx, "ALTER DATABASE payment_ops_test OWNER TO payment_test")
	requireOpsOK(t, err)
	expectOpsError(t, runOps(ctx, []string{"ops", "ensure-database"}, strings.NewReader(provision)), "DATABASE_OWNER")
	_, err = admin.Exec(ctx, "ALTER DATABASE payment_ops_test OWNER TO payment_ops_test")
	requireOpsOK(t, err)

	expectOpsError(t, runOps(ctx, []string{"ops", "check-schema"}, strings.NewReader(schema)), "SCHEMA_HISTORY")
	testConcurrentOps(t, ctx, "migrate", schema)
	requireOpsOK(t, runOps(ctx, []string{"ops", "check-schema"}, strings.NewReader(schema)))

	merchant := `{"database":"payment_ops_test","id":"04444444-4444-4444-8444-444444444444","name":"Test","api_key":"api$key#literal","shared_secret":"shared$secret#literal","callback_url":"http://web/callback"}`
	testConcurrentOps(t, ctx, "ensure-merchant", merchant)
	requireOpsOK(t, runOps(ctx, []string{"ops", "ensure-merchant"}, strings.NewReader(merchant)))
	for _, conflict := range []string{
		strings.Replace(merchant, "shared$secret#literal", "different", 1),
		strings.Replace(merchant, "04444444", "14444444", 1),
	} {
		expectOpsError(t, runOps(ctx, []string{"ops", "ensure-merchant"}, strings.NewReader(conflict)), "MERCHANT_CONFLICT")
	}
	requireOpsOK(t, runOps(ctx, []string{"ops", "ensure-merchant"}, strings.NewReader(merchant)))
}

func testConcurrentOps(t *testing.T, ctx context.Context, command, input string) {
	t.Helper()
	start := make(chan struct{})
	results := make(chan error, 2)
	for range 2 {
		go func() {
			<-start
			results <- runOps(ctx, []string{"ops", command}, strings.NewReader(input))
		}()
	}
	close(start)
	for range 2 {
		requireOpsOK(t, <-results)
	}
}

func requireOpsOK(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("operation failed: %T %s", err, err)
	}
}

func expectOpsError(t *testing.T, err error, code string) {
	t.Helper()
	if err == nil || err.Error() != code {
		t.Fatalf("expected %s, got %v", code, err)
	}
}
