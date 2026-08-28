package service

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

type Service struct {
	ID              uuid.UUID `json:"id"`
	BusinessID      uuid.UUID `json:"business_id"`
	Name            string    `json:"name"`
	Description     string    `json:"description"`
	DurationMinutes int       `json:"duration_minutes"`
	PriceRials      int64     `json:"price_rials"`
	Active          bool      `json:"active"`
	// SortOrder decides the order the public page lists services in. Ties fall
	// back to the name so the order is always stable.
	SortOrder int        `json:"sort_order"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

func New(businessID uuid.UUID, name, description string, durationMinutes int, priceRials int64, now time.Time) (*Service, error) {
	if businessID == uuid.Nil {
		return nil, apperror.New(apperror.Invalid, "business id is required")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, apperror.New(apperror.Invalid, "service name is required")
	}
	if durationMinutes <= 0 {
		return nil, apperror.New(apperror.Invalid, "service duration must be positive")
	}
	if priceRials < 0 {
		return nil, apperror.New(apperror.Invalid, "service price cannot be negative")
	}
	now = now.UTC()
	return &Service{
		ID:              uuid.New(),
		BusinessID:      businessID,
		Name:            name,
		Description:     strings.TrimSpace(description),
		DurationMinutes: durationMinutes,
		PriceRials:      priceRials,
		Active:          true,
		CreatedAt:       now,
		UpdatedAt:       now,
	}, nil
}

type Repository interface {
	Create(ctx context.Context, service *Service) error
	Update(ctx context.Context, service *Service) error
	FindByID(ctx context.Context, id uuid.UUID) (*Service, error)
	ListByBusiness(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]Service, error)
	SoftDelete(ctx context.Context, id uuid.UUID) error
}
