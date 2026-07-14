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

type Challenge struct {
	ID         uuid.UUID
	Phone      string
	Purpose    Purpose
	CodeHash   string
	ExpiresAt  time.Time
	Attempts   int
	VerifiedAt *time.Time
	CreatedAt  time.Time
}

type Repository interface {
	Create(ctx context.Context, challenge *Challenge) error
	FindLatest(ctx context.Context, phone string) (*Challenge, error)
	CountRecent(ctx context.Context, phone string, since time.Time) (int, error)
	IncrementAttempts(ctx context.Context, id uuid.UUID) error
	MarkVerified(ctx context.Context, id uuid.UUID, at time.Time) error
}
