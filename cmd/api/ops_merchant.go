package main

import (
	"context"
	"errors"

	postgres "github.com/Seraf-seraf/payment/adapter/storage/postgres"
	"github.com/Seraf-seraf/payment/domain/merchant"
	"github.com/Seraf-seraf/payment/pkg/config"
	"github.com/Seraf-seraf/payment/pkg/crypto"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

type merchantRequest struct {
	Database    string `json:"database"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	APIKey      string `json:"api_key"`
	Secret      string `json:"shared_secret"`
	CallbackURL string `json:"callback_url"`
}

func ensureMerchant(ctx context.Context, cfg config.Config, request merchantRequest) error {
	id, err := uuid.Parse(request.ID)
	if err != nil || id == uuid.Nil || request.Name == "" || request.APIKey == "" ||
		request.Secret == "" || cfg.Security.EncryptionKey == "" || !validCallbackURL(request.CallbackURL) ||
		cfg.Providers.Default != "mock" || !cfg.Providers.Mock.Enabled {
		return errors.New("MERCHANT_INPUT")
	}
	conn, err := paymentConnectionConfig(cfg.Postgres.DSN, request.Database)
	if err != nil {
		return err
	}
	poolConfig, err := pgxpool.ParseConfig(cfg.Postgres.DSN)
	if err != nil {
		return errors.New("DATABASE_CONFIG")
	}
	poolConfig.ConnConfig = conn
	pool, err := pgxpool.NewWithConfig(ctx, poolConfig)
	if err != nil {
		return errors.New("DATABASE_PAYMENT_CONNECTION")
	}
	defer pool.Close()
	repository := postgres.NewMerchantRepository(pool, cfg.Security.EncryptionKey)
	return repository.Ensure(ctx, merchant.Merchant{
		ID: id, Name: request.Name, APIKeyHash: crypto.SHA256Hex(request.APIKey),
		SharedSecret: request.Secret, CallbackURL: request.CallbackURL,
		ProviderName: cfg.Providers.Default, IsActive: true,
	})
}
