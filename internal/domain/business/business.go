package business

import (
	"context"
	"regexp"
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

// ThemeColors are the three brand colours the public page renders with.
type ThemeColors struct {
	Primary   string `json:"primary"`
	Secondary string `json:"secondary"`
	Accent    string `json:"accent"`
}

// Logo is the business logo as every business response exposes it. Width and
// height are null for files whose dimensions were never recorded.
type Logo struct {
	FileID   uuid.UUID `json:"file_id"`
	URL      string    `json:"url"`
	MimeType string    `json:"mime_type"`
	Width    *int      `json:"width"`
	Height   *int      `json:"height"`
}

// BookingAcceptance reports whether the public page may take new requests.
type BookingAcceptance struct {
	IsOpen    bool       `json:"is_open"`
	ReopensAt *time.Time `json:"reopens_at"`
}

type Business struct {
	ID          uuid.UUID `json:"id"`
	OwnerID     uuid.UUID `json:"owner_id"`
	Slug        string    `json:"slug"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Category    string    `json:"category"`
	Address     string    `json:"address"`
	Latitude    float64   `json:"latitude"`
	Longitude   float64   `json:"longitude"`
	Phone       string    `json:"phone"`

	Logo             *Logo       `json:"logo"`
	LogoFileID       *uuid.UUID  `json:"-"`
	ThemeColors      ThemeColors `json:"theme_colors"`
	CoverImageURL    string      `json:"cover_image_url"`
	GalleryImageURLs []string    `json:"gallery_image_urls"`

	Timezone        string                 `json:"timezone"`
	WeeklyHours     []common.WeeklyHours   `json:"weekly_hours"`
	WorkingHours    []common.WorkingPeriod `json:"working_hours"`
	BookingSettings common.BookingSettings `json:"booking_settings"`

	Published   bool       `json:"published"`
	PublishedAt *time.Time `json:"published_at,omitempty"`
	Status      Status     `json:"status"`

	AverageRating float64    `json:"average_rating"`
	ReviewCount   int        `json:"review_count"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	DeletedAt     *time.Time `json:"deleted_at,omitempty"`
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

// DefaultThemeColors matches the migration default so existing businesses and
// newly seeded ones render the same way.
func DefaultThemeColors() ThemeColors {
	return ThemeColors{Primary: "#2563EB", Secondary: "#0F172A", Accent: "#F59E0B"}
}

var hexColorPattern = regexp.MustCompile(`^#[0-9A-Fa-f]{6}$`)

// NormalizeThemeColors requires all three colours in full #RRGGBB form and
// returns them in one canonical uppercase format.
func NormalizeThemeColors(colors ThemeColors, prefix string) (ThemeColors, error) {
	fields := []struct {
		name  string
		value *string
	}{
		{"primary", &colors.Primary},
		{"secondary", &colors.Secondary},
		{"accent", &colors.Accent},
	}
	for _, field := range fields {
		value := strings.TrimSpace(*field.value)
		if value == "" {
			return colors, apperror.NewField(prefix+"."+field.name, field.name+" colour is required")
		}
		if !hexColorPattern.MatchString(value) {
			return colors, apperror.NewField(prefix+"."+field.name, field.name+" colour must use the #RRGGBB format")
		}
		*field.value = strings.ToUpper(value)
	}
	return colors, nil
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
		ID:               uuid.New(),
		OwnerID:          ownerID,
		Timezone:         "Asia/Tehran",
		Name:             name,
		Description:      strings.TrimSpace(description),
		Category:         category,
		Address:          strings.TrimSpace(address),
		Latitude:         lat,
		Longitude:        lng,
		Phone:            strings.TrimSpace(phone),
		GalleryImageURLs: []string{},
		ThemeColors:      DefaultThemeColors(),
		WeeklyHours:      common.DefaultWeeklyHours(),
		BookingSettings:  common.DefaultBookingSettings(),
		Status:           StatusPending,
		CreatedAt:        now,
		UpdatedAt:        now,
	}, nil
}

// SyncLegacyWorkingHours refreshes the compatibility view returned alongside
// the richer weekly hours.
func (b *Business) SyncLegacyWorkingHours() {
	b.WorkingHours = common.LegacyFromWeekly(b.WeeklyHours)
}

// Location resolves the business timezone used for every date calculation.
func (b *Business) Location() (*time.Location, error) {
	return common.LoadLocation(b.Timezone)
}

// Bookable reports whether the public page may accept bookings at all. Owner
// publishing and admin approval are tracked separately and both are required.
func (b *Business) Bookable() error {
	if !b.Published {
		return apperror.NewDetailed(apperror.Forbidden, "BUSINESS_NOT_PUBLISHED", "business page is not published", nil)
	}
	if b.Status != StatusActive {
		return apperror.NewDetailed(apperror.Forbidden, "BUSINESS_NOT_APPROVED", "business is not approved for public booking", nil)
	}
	return nil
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
	SlugExists(ctx context.Context, slug string, excludeID *uuid.UUID) (bool, error)
	SetPublished(ctx context.Context, id uuid.UUID, published bool) error

	// LoadAvailability returns the schedule for a business. A nil range loads
	// every stored date override and blocked time.
	LoadAvailability(ctx context.Context, id uuid.UUID, from, to *time.Time) (*common.Availability, error)
	// ReplaceAvailability writes the whole schedule atomically; nothing is
	// stored when any part of it fails.
	ReplaceAvailability(ctx context.Context, id uuid.UUID, availability common.Availability) error
	// UpsertDateOverride atomically replaces the settings of one date.
	UpsertDateOverride(ctx context.Context, id uuid.UUID, override common.DateOverride) error
	// DeleteDateOverride drops the exception so the date follows the weekly
	// schedule again. It reports whether an exception existed.
	DeleteDateOverride(ctx context.Context, id uuid.UUID, date string) (bool, error)
}
