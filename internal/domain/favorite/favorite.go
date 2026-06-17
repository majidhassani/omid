package favorite

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type Favorite struct {
	UserID     uuid.UUID          `json:"user_id"`
	BusinessID uuid.UUID          `json:"business_id"`
	CreatedAt  time.Time          `json:"created_at"`
	Business   *business.Business `json:"business,omitempty"`
}

type Repository interface {
	Add(ctx context.Context, userID, businessID uuid.UUID) error
	Remove(ctx context.Context, userID, businessID uuid.UUID) error
	ListByUser(ctx context.Context, userID uuid.UUID, page pagination.Page) ([]Favorite, int, error)
}
