package business

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type Status string

const (
	StatusPending  Status = "PENDING"
	StatusActive   Status = "ACTIVE"
	StatusInactive Status = "INACTIVE"
)

type Business struct {
	ID                    uuid.UUID                     `json:"id"`
	OwnerID               uuid.UUID                     `json:"owner_id"`
	Slug                  string                        `json:"slug"`
	Name                  string                        `json:"name"`
	Description           string                        `json:"description"`
	Category              string                        `json:"category"`
	Address               string                        `json:"address"`
	Latitude              float64                       `json:"latitude"`
	Longitude             float64                       `json:"longitude"`
	Phone                 string                        `json:"phone"`
	LogoURL               string                        `json:"logo_url"`
	CoverImageURL         string                        `json:"cover_image_url"`
	GalleryImageURLs      []string                      `json:"gallery_image_urls"`
	WorkingHours          []common.WorkingPeriod        `json:"working_hours"`
	Timezone              string                        `json:"timezone"`
	AvailabilityOverrides []common.AvailabilityOverride `json:"availability_overrides"`
	OnlineBookingHours    common.OnlineBookingHours     `json:"online_booking_hours"`
	Status                Status                        `json:"status"`
	AverageRating         float64                       `json:"average_rating"`
	ReviewCount           int                           `json:"review_count"`
	CreatedAt             time.Time                     `json:"created_at"`
	UpdatedAt             time.Time                     `json:"updated_at"`
	DeletedAt             *time.Time                    `json:"deleted_at,omitempty"`
}

type SearchFilter struct {
	Category   string
	Latitude   *float64
	Longitude  *float64
	RadiusKM   *float64
	MinRating  *float64
	OpenNow    *bool
	Service    string
	Sort       string
	Pagination pagination.Page
}

func New(ownerID uuid.UUID, name, description, category, address string, lat, lng float64, phone string) (*Business, error) {
	if ownerID == uuid.Nil {
		return nil, apperror.New(apperror.Invalid, "owner id is required")
	}
	name = strings.TrimSpace(name)
	category = strings.TrimSpace(category)
	if name == "" {
		return nil, apperror.New(apperror.Invalid, "business name is required")
	}
	if category == "" {
		return nil, apperror.New(apperror.Invalid, "business category is required")
	}
	now := time.Now().UTC()
	return &Business{
		ID:                    uuid.New(),
		OwnerID:               ownerID,
		Timezone:              "Asia/Tehran",
		Name:                  name,
		Description:           strings.TrimSpace(description),
		Category:              category,
		Address:               strings.TrimSpace(address),
		Latitude:              lat,
		Longitude:             lng,
		Phone:                 strings.TrimSpace(phone),
		GalleryImageURLs:      []string{},
		WorkingHours:          common.DefaultWorkingHours(),
		AvailabilityOverrides: []common.AvailabilityOverride{},
		Status:                StatusPending,
		CreatedAt:             now,
		UpdatedAt:             now,
	}, nil
}

func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusActive, StatusInactive:
		return true
	default:
		return false
	}
}

type Repository interface {
	Create(ctx context.Context, business *Business) error
	Update(ctx context.Context, business *Business) error
	FindByID(ctx context.Context, id uuid.UUID) (*Business, error)
	FindBySlug(ctx context.Context, slug string) (*Business, error)
	ListByOwner(ctx context.Context, ownerID uuid.UUID) ([]Business, error)
	Search(ctx context.Context, filter SearchFilter) ([]Business, int, error)
	ListAdmin(ctx context.Context, page pagination.Page) ([]Business, int, error)
	UpdateStatus(ctx context.Context, id uuid.UUID, status Status) error
	UpdateRatingSummary(ctx context.Context, id uuid.UUID) error
}
