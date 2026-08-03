package session

import (
	"context"
	"time"

	"github.com/google/uuid"
)

// RefreshToken is a rotating, revocable session credential. Only the hash of
// the token value is stored, so a database leak cannot be replayed.
type RefreshToken struct {
	ID         uuid.UUID
	UserID     uuid.UUID
	TokenHash  string
	ExpiresAt  time.Time
	RevokedAt  *time.Time
	ReplacedBy *uuid.UUID
	UserAgent  string
	ClientIP   string
	CreatedAt  time.Time
}

// Active reports whether the token can still be exchanged for a new session.
func (t RefreshToken) Active(now time.Time) bool {
	return t.RevokedAt == nil && now.Before(t.ExpiresAt)
}

type Repository interface {
	Create(ctx context.Context, token *RefreshToken) error
	FindByHash(ctx context.Context, hash string) (*RefreshToken, error)
	// Rotate revokes the current token and records its replacement in one
	// transaction so a stolen token cannot be used twice.
	Rotate(ctx context.Context, currentID uuid.UUID, next *RefreshToken) error
	Revoke(ctx context.Context, id uuid.UUID, at time.Time) error
	RevokeAllForUser(ctx context.Context, userID uuid.UUID, at time.Time) (int, error)
}
