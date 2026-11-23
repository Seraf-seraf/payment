package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"time"

	"github.com/Seraf-seraf/payment/pkg/config"
)

const (
	maxOpsInputBytes = 64 * 1024
	opsTimeout       = 120 * time.Second
)

func runOps(ctx context.Context, args []string, input io.Reader) error {
	if len(args) < 2 || args[0] != "ops" {
		return errors.New("USAGE")
	}
	ctx, cancel := context.WithTimeout(ctx, opsTimeout)
	defer cancel()
	if args[1] == "validate-config" {
		if len(args) != 4 || args[2] != "--env-file" {
			return errors.New("USAGE_VALIDATE_CONFIG")
		}
		var expected configExpectation
		if err := readOpsInput(input, &expected); err != nil {
			return err
		}
		return validateOpsConfig(args[3], expected)
	}
	if len(args) != 2 {
		return errors.New("USAGE")
	}
	cfg, err := config.LoadFromEnv()
	if err != nil {
		return errors.New("CONFIG_INVALID")
	}
	if cfg.App.Env != "local" && cfg.App.Env != "test" {
		return errors.New("CONFIG_ENVIRONMENT")
	}
	switch args[1] {
	case "ensure-database":
		var request databaseRequest
		if err := readOpsInput(input, &request); err != nil {
			return err
		}
		return ensureDatabase(ctx, cfg.Postgres.DSN, request)
	case "ensure-merchant":
		var request merchantRequest
		if err := readOpsInput(input, &request); err != nil {
			return err
		}
		return ensureMerchant(ctx, cfg, request)
	case "migrate", "check-schema":
		var request schemaRequest
		if err := readOpsInput(input, &request); err != nil {
			return err
		}
		return manageSchema(ctx, cfg.Postgres.DSN, request, args[1] == "migrate")
	default:
		return errors.New("UNKNOWN_COMMAND")
	}
}

func readOpsInput(input io.Reader, result any) error {
	limited := &io.LimitedReader{R: input, N: maxOpsInputBytes + 1}
	decoder := json.NewDecoder(limited)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(result); err != nil {
		return errors.New("INPUT_JSON")
	}
	if err := decoder.Decode(new(any)); err != io.EOF || limited.N == 0 {
		return errors.New("INPUT_JSON")
	}
	return nil
}

func opsConfigPath() string {
	if path := os.Getenv("CONFIG_PATH"); path != "" {
		return path
	}
	return config.DefaultPath
}
