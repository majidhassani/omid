package user

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type Repository interface {
	Create(ctx context.Context, user *User) error
	FindByID(ctx context.Context, id uuid.UUID) (*User, error)
	FindByUsername(ctx context.Context, username string) (*User, error)
	FindByPhone(ctx context.Context, phone string) (*User, error)
	UpdateOTPProfile(ctx context.Context, id uuid.UUID, fullName string, verifiedAt time.Time) error
	List(ctx context.Context, filter ListFilter) ([]User, int, error)
}
