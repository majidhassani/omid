package otp

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type Purpose string

const (
	PurposeRegister Purpose = "REGISTER"
	PurposeLogin    Purpose = "LOGIN"
)

func (p Purpose) Valid() bool { return p == PurposeRegister || p == PurposeLogin }

// Stable machine-readable codes for every OTP failure.
const (
	CodeExpired     = "OTP_EXPIRED"
	CodeInvalid     = "OTP_INVALID"
	CodeRateLimited = "OTP_RATE_LIMITED"
	CodeAlreadyUsed = "OTP_ALREADY_USED"
	CodeNotFound    = "OTP_NOT_FOUND"
)

// Challenge is a single-use code bound to one phone number and one purpose.
// Only the hash of the code is persisted.
type Challenge struct {
	ID         uuid.UUID
	Phone      string
	Purpose    Purpose
	CodeHash   string
	ExpiresAt  time.Time
	Attempts   int
	VerifiedAt *time.Time
	RequestIP  string
	CreatedAt  time.Time
}

type Repository interface {
	Create(ctx context.Context, challenge *Challenge) error
	// FindLatest returns the newest unused challenge for a phone and purpose,
	// so a login code can never satisfy a registration and vice versa.
	FindLatest(ctx context.Context, phone string, purpose Purpose) (*Challenge, error)
	CountRecentByPhone(ctx context.Context, phone string, since time.Time) (int, error)
	CountRecentByIP(ctx context.Context, ip string, since time.Time) (int, error)
	IncrementAttempts(ctx context.Context, id uuid.UUID) error
	// MarkVerified consumes the challenge. It reports false when the challenge
	// was already consumed by a concurrent request.
	MarkVerified(ctx context.Context, id uuid.UUID, at time.Time) (bool, error)
}
