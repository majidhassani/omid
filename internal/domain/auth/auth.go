package auth

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/user"
)

type Claims struct {
	UserID    uuid.UUID `json:"user_id"`
	Username  string    `json:"username"`
	Role      user.Role `json:"role"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

type PasswordHasher interface {
	Hash(password string) (string, error)
	Compare(hash, password string) error
}

type TokenIssuer interface {
	Issue(ctx context.Context, u user.User) (string, Claims, error)
	Parse(ctx context.Context, token string) (Claims, error)
}
