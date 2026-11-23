package main

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"regexp"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

const databaseSetupLock int64 = 713628094

var databaseNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]{0,62}$`)

type databaseRequest struct {
	Database string `json:"database"`
	AdminDSN string `json:"admin_dsn"`
}

type schemaRequest struct {
	Database string `json:"database"`
}

func paymentConnectionConfig(dsn, expectedDatabase string) (*pgx.ConnConfig, error) {
	parsed, err := url.Parse(dsn)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") ||
		parsed.Hostname() == "" || parsed.Fragment != "" || parsed.User == nil || parsed.User.Username() != expectedDatabase ||
		parsed.Path != "/"+expectedDatabase || !databaseNamePattern.MatchString(expectedDatabase) {
		return nil, errors.New("DATABASE_IDENTITY")
	}
	password, ok := parsed.User.Password()
	if !ok || password == "" {
		return nil, errors.New("DATABASE_CREDENTIALS")
	}
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil || cfg.User != expectedDatabase || cfg.Database != expectedDatabase || cfg.Password != password ||
		cfg.Host != parsed.Hostname() || cfg.Host[0] == '/' {
		return nil, errors.New("DATABASE_CONFIG")
	}
	for _, fallback := range cfg.Fallbacks {
		if fallback.Host != cfg.Host || fallback.Port != cfg.Port {
			return nil, errors.New("DATABASE_CONFIG")
		}
	}
	return cfg, nil
}

func ensureDatabase(ctx context.Context, dsn string, request databaseRequest) error {
	cfg, err := paymentConnectionConfig(dsn, request.Database)
	if err != nil {
		return err
	}
	adminConfig, err := pgx.ParseConfig(request.AdminDSN)
	if err != nil || adminConfig.Host != cfg.Host || adminConfig.Port != cfg.Port ||
		adminConfig.Database == cfg.Database || adminConfig.User == cfg.User ||
		adminConfig.Database == "" || adminConfig.User == "" || request.AdminDSN == "" {
		return errors.New("DATABASE_ADMIN_CONFIG")
	}
	for _, fallback := range adminConfig.Fallbacks {
		if fallback.Host != cfg.Host || fallback.Port != cfg.Port {
			return errors.New("DATABASE_ADMIN_CONFIG")
		}
	}
	admin, err := pgx.ConnectConfig(ctx, adminConfig)
	if err != nil {
		return errors.New("DATABASE_ADMIN_CONNECTION")
	}
	defer admin.Close(context.Background())

	if _, err := admin.Exec(ctx, "SELECT pg_advisory_lock($1)", databaseSetupLock); err != nil {
		return errors.New("DATABASE_LOCK")
	}
	var roleExists, roleConflict, databaseExists, ownerConflict bool
	err = admin.QueryRow(ctx, `
SELECT EXISTS (SELECT FROM pg_roles WHERE rolname = $1),
       EXISTS (SELECT FROM pg_roles r WHERE rolname = $1 AND
           (rolsuper OR rolcreatedb OR rolcreaterole OR NOT rolcanlogin OR rolreplication OR rolbypassrls
            OR EXISTS (SELECT FROM pg_auth_members WHERE member = r.oid)
            OR EXISTS (SELECT FROM pg_database WHERE datdba = r.oid AND datname <> $1))),
       EXISTS (SELECT FROM pg_database WHERE datname = $1),
       EXISTS (SELECT FROM pg_database WHERE datname = $1 AND pg_get_userbyid(datdba) <> $1)
`, cfg.Database).Scan(&roleExists, &roleConflict, &databaseExists, &ownerConflict)
	if err != nil {
		return errors.New("DATABASE_INSPECTION")
	}
	if roleConflict {
		return errors.New("DATABASE_ROLE_PRIVILEGES")
	}
	if ownerConflict {
		return errors.New("DATABASE_OWNER")
	}
	identifier := pgx.Identifier{cfg.Database}.Sanitize()
	if roleExists && !databaseExists {
		// Confirm the existing role's credentials before creating a database it might not be able to use.
		probe := cfg.Copy()
		probe.Database = adminConfig.Database
		client, err := pgx.ConnectConfig(ctx, probe)
		if err == nil {
			client.Close(context.Background())
		} else {
			var failure *pgconn.PgError
			// PostgreSQL checks CONNECT privilege after authenticating the role.
			if !errors.As(err, &failure) || failure.Code != "42501" {
				return errors.New("DATABASE_PAYMENT_CONNECTION")
			}
		}
	}
	if !roleExists {
		var quotedPassword string
		if err := admin.QueryRow(ctx, "SELECT quote_literal($1::text)", cfg.Password).Scan(&quotedPassword); err != nil {
			return errors.New("DATABASE_CREDENTIALS")
		}
		if _, err := admin.Exec(ctx, "CREATE ROLE "+identifier+" LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD "+quotedPassword); err != nil {
			return errors.New("DATABASE_CREATE_ROLE")
		}
	}
	if !databaseExists {
		if _, err := admin.Exec(ctx, "CREATE DATABASE "+identifier+" OWNER "+identifier); err != nil {
			return errors.New("DATABASE_CREATE")
		}
	}
	client, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return errors.New("DATABASE_PAYMENT_CONNECTION")
	}
	defer client.Close(context.Background())
	if err := client.Ping(ctx); err != nil {
		return errors.New("DATABASE_PAYMENT_CONNECTION")
	}
	return nil
}

func manageSchema(ctx context.Context, dsn string, request schemaRequest, migrate bool) error {
	cfg, err := paymentConnectionConfig(dsn, request.Database)
	if err != nil {
		return err
	}
	db := stdlib.OpenDB(*cfg)
	defer db.Close()

	directory := os.Getenv("PAYMENT_MIGRATIONS_DIR")
	if directory == "" {
		directory = "migrations"
	}
	locker, err := lock.NewPostgresSessionLocker()
	if err != nil {
		return errors.New("SCHEMA_LOCK")
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS(directory),
		goose.WithSessionLocker(locker), goose.WithDisableGlobalRegistry(true), goose.WithLogger(goose.NopLogger()))
	if err != nil {
		return errors.New("SCHEMA_SUPPLY")
	}
	if migrate {
		if _, err := provider.Up(ctx); err != nil {
			return errors.New("SCHEMA_MIGRATE")
		}
		return nil
	}
	tx, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return errors.New("SCHEMA_CONNECTION")
	}
	defer tx.Rollback()
	rows, err := tx.QueryContext(ctx, `
SELECT version_id FROM (
    SELECT DISTINCT ON (version_id) version_id, is_applied
    FROM goose_db_version ORDER BY version_id, id DESC
) AS latest WHERE version_id > 0 AND is_applied ORDER BY version_id`)
	if err != nil {
		return errors.New("SCHEMA_HISTORY")
	}
	defer rows.Close()
	actual := make([]int64, 0)
	for rows.Next() {
		var version int64
		if err := rows.Scan(&version); err != nil {
			return errors.New("SCHEMA_HISTORY")
		}
		actual = append(actual, version)
	}
	if rows.Err() != nil {
		return errors.New("SCHEMA_HISTORY")
	}
	expected := make([]int64, 0)
	for _, migration := range provider.ListSources() {
		expected = append(expected, migration.Version)
	}
	if !slices.Equal(actual, expected) {
		return errors.New("SCHEMA_VERSION_MISMATCH")
	}
	return nil
}
