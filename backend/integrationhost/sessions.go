package integrationhost

import (
	"fmt"
	"strings"
	"time"

	"backend/database"

	"git.msgmate.io/open-chat/open-chat-go-integration-interface/integrationinterface"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

// sessionsAdapter implements integrationinterface.Sessions on top of the
// core's session table. It exists so an integration that runs outside an HTTP
// request (a scheduled controller, a background worker) can authenticate a
// bounded piece of work against the core API as the owner it already acts for,
// instead of the deployment having to provision and rotate a long-lived API
// token for it.
//
// The adapter is deliberately tiny: it mints a random, expiring session row and
// deletes it again. It never reads or extends an existing session, so a leaked
// minted token is worthless after its ttl.
type sessionsAdapter struct{}

// MintSession creates a session for userID expiring after ttl.
func (sessionsAdapter) MintSession(db *gorm.DB, userID uint, ttl time.Duration) (string, error) {
	if db == nil {
		return "", fmt.Errorf("sessions: database handle is required")
	}
	if userID == 0 {
		return "", fmt.Errorf("sessions: user id is required")
	}
	if ttl <= 0 {
		ttl = integrationinterface.DefaultSessionTTL
	}
	token := uuid.NewString()
	session := database.Session{
		UserId: userID,
		Token:  token,
		Expiry: time.Now().Add(ttl),
	}
	if err := db.Create(&session).Error; err != nil {
		return "", fmt.Errorf("sessions: mint session: %w", err)
	}
	return token, nil
}

// RevokeSession deletes the session identified by token. An unknown or already
// deleted token is a no-op.
func (sessionsAdapter) RevokeSession(db *gorm.DB, token string) error {
	token = strings.TrimSpace(token)
	if db == nil || token == "" {
		return nil
	}
	if err := db.Where("token = ?", token).Delete(&database.Session{}).Error; err != nil {
		return fmt.Errorf("sessions: revoke session: %w", err)
	}
	return nil
}
