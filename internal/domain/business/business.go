package business

import (
	"context"
	"fmt"
	"net/url"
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

// SocialLink is one external profile the public page links to.
type SocialLink struct {
	// Platform is a free-form key such as instagram or telegram, normalized to
	// lowercase so the frontend can map it onto an icon.
	Platform string `json:"platform"`
	URL      string `json:"url"`
	Label    string `json:"label,omitempty"`
}

// Branding is the presentation copy and the social links of a public page. It
// is one document rather than a scatter of loose columns, so adding a field
// later does not need a schema change.
type Branding struct {
	Tagline     string       `json:"tagline"`
	About       string       `json:"about"`
	SocialLinks []SocialLink `json:"social_links"`
}

// DefaultBranding is what a business starts with: nothing said, nothing linked.
func DefaultBranding() Branding {
	return Branding{SocialLinks: []SocialLink{}}
}

var socialPlatformPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,30}$`)

// NormalizeBranding validates the copy and the links, and reports the exact
// path of whatever is wrong.
func NormalizeBranding(input Branding, prefix string) (Branding, error) {
	branding := Branding{
		Tagline:     strings.TrimSpace(input.Tagline),
		About:       strings.TrimSpace(input.About),
		SocialLinks: []SocialLink{},
	}
	if len(branding.Tagline) > 160 {
		return branding, apperror.NewField(prefix+".tagline", "tagline must be at most 160 characters")
	}
	if len(branding.About) > 4000 {
		return branding, apperror.NewField(prefix+".about", "about must be at most 4000 characters")
	}
	if len(input.SocialLinks) > 12 {
		return branding, apperror.NewField(prefix+".social_links", "at most 12 social links are allowed")
	}
	seen := map[string]bool{}
	for index, link := range input.SocialLinks {
		path := fmt.Sprintf("%s.social_links[%d]", prefix, index)
		platform := strings.ToLower(strings.TrimSpace(link.Platform))
		if !socialPlatformPattern.MatchString(platform) {
			return branding, apperror.NewField(path+".platform",
				"platform must be 2-31 lowercase letters, numbers, hyphens, or underscores")
		}
		if seen[platform] {
			return branding, apperror.NewField(path+".platform", "platform must be unique")
		}
		seen[platform] = true

		value := strings.TrimSpace(link.URL)
		parsed, err := url.Parse(value)
		// Only absolute http(s) links are stored: the frontend renders these
		// straight into an anchor, so a javascript: URL must never reach it.
		if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
			return branding, apperror.NewField(path+".url", "url must be an absolute http or https address")
		}
		if len(value) > 500 {
			return branding, apperror.NewField(path+".url", "url must be at most 500 characters")
		}
		label := strings.TrimSpace(link.Label)
		if len(label) > 80 {
			return branding, apperror.NewField(path+".label", "label must be at most 80 characters")
		}
		branding.SocialLinks = append(branding.SocialLinks, SocialLink{Platform: platform, URL: value, Label: label})
	}
	return branding, nil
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
	Branding         Branding    `json:"branding"`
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

// AdminFilter is the console listing shape: free-text search, typed filters,
// an explicit sort, and pagination, the same as every other admin listing.
type AdminFilter struct {
	// Search matches the name, slug, or phone.
	Search     string
	Status     *Status
	Published  *bool
	Category   string
	Sort       string
	Pagination pagination.Page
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

func New(ownerID uuid.UUID, name, description, category, address string, lat, lng float64, phone string, now time.Time) (*Business, error) {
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
	now = now.UTC()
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
		Branding:         DefaultBranding(),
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
	ListAdmin(ctx context.Context, filter AdminFilter) ([]Business, int, error)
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
