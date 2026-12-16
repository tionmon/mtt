package server

import (
	"github.com/mtt-project/mtt/internal/config"
	"github.com/mtt-project/mtt/internal/db"
	"github.com/mtt-project/mtt/internal/gateway"
)

type AuthManager = gateway.AuthManager

func NewAuthManager(store *db.Store, boot *config.Bootstrap, hmacSecret string) (*AuthManager, error) {
	return gateway.NewAuthManager(store, boot, hmacSecret)
}
