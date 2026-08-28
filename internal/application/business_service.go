package application

import (
	"context"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/file"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
)

type BusinessService struct {
	businesses   business.Repository
	services     service.Repository
	staff        staff.Repository
	files        file.Repository
	availability *AvailabilityService
	// entitlements gates publishing and the public page on commercial access.
	// It is always wired by NewServices; a nil value only occurs in narrow
	// unit tests that are not about subscriptions.
	entitlements Entitlements
	// preview signs the short-lived links that let an owner look at an
	// unpublished page. It is always wired by NewServices.
	preview *PreviewSigner
	audit   *AuditService
	now     clock.Clock
}

func NewBusinessService(businesses business.Repository, services service.Repository, staffRepo staff.Repository, files file.Repository, availability *AvailabilityService) *BusinessService {
	return &BusinessService{
		businesses:   businesses,
		services:     services,
		staff:        staffRepo,
		files:        files,
		availability: availability,
		now:          clock.System,
	}
}

// OptionalUUID distinguishes an omitted field from an explicit null, so
// logo_file_id: null can clear the logo while omitting it leaves it alone.
type OptionalUUID struct {
	Set   bool
	Value *uuid.UUID
}

type CreateBusinessInput struct {
	OwnerID          *uuid.UUID
	Slug             string
	Name             string
	Description      string
	Category         string
	Address          string
	Latitude         float64
	Longitude        float64
	Phone            string
	LogoFileID       *uuid.UUID
	ThemeColors      *business.ThemeColors
	Branding         *business.Branding
	CoverImageURL    string
	GalleryImageURLs []string
	WorkingHours     []common.WorkingPeriod
	WeeklyHours      []common.WeeklyHours
	Timezone         string
	BookingSettings  *common.BookingSettings
	Status           business.Status
}

type UpdateBusinessInput struct {
	Slug             *string
	Name             *string
	Description      *string
	Category         *string
	Address          *string
	Latitude         *float64
	Longitude        *float64
	Phone            *string
	LogoFileID       OptionalUUID
	ThemeColors      *business.ThemeColors
	Branding         *business.Branding
	CoverImageURL    *string
	GalleryImageURLs []string
	WorkingHours     []common.WorkingPeriod
	WeeklyHours      []common.WeeklyHours
	Timezone         *string
	BookingSettings  *common.BookingSettings
	Status           *business.Status
}

type CreateServiceInput struct {
	Name            string
	Description     string
	DurationMinutes int
	PriceRials      int64
	Active          *bool
	SortOrder       *int
}

type UpdateServiceInput struct {
	Name            *string
	Description     *string
	DurationMinutes *int
	PriceRials      *int64
	Active          *bool
	SortOrder       *int
}

type CreateStaffInput struct {
	UserID             *uuid.UUID
	Name               string
	Bio                string
	AssignedServiceIDs []uuid.UUID
	WorkingHours       []common.WorkingPeriod
	WeeklyHours        []common.WeeklyHours
}

func (s *BusinessService) CreateBusiness(ctx context.Context, actorID uuid.UUID, actorRole user.Role, input CreateBusinessInput) (*business.Business, error) {
	if actorRole != user.RoleBusinessOwner && actorRole != user.RoleAdmin {
		return nil, apperror.New(apperror.Forbidden, "only business owners or admins can create businesses")
	}
	ownerID := actorID
	if actorRole == user.RoleAdmin && input.OwnerID != nil {
		ownerID = *input.OwnerID
	}
	b, err := business.New(ownerID, input.Name, input.Description, input.Category, input.Address, input.Latitude, input.Longitude, input.Phone, s.now.UTC())
	if err != nil {
		return nil, err
	}
	slug, err := ValidateSlug(input.Slug)
	if err != nil {
		return nil, err
	}
	b.Slug = slug
	if input.Timezone != "" {
		b.Timezone = strings.TrimSpace(input.Timezone)
	}
	loc, err := common.LoadLocation(b.Timezone)
	if err != nil {
		return nil, err
	}
	b.Timezone = loc.String()

	// Theme colours are required for a new business so the public page always
	// has something deliberate to render with.
	if input.ThemeColors == nil {
		return nil, apperror.NewField("theme_colors", "theme_colors is required and must contain primary, secondary, and accent")
	}
	colors, err := business.NormalizeThemeColors(*input.ThemeColors, "theme_colors")
	if err != nil {
		return nil, err
	}
	b.ThemeColors = colors

	if input.Branding != nil {
		branding, err := business.NormalizeBranding(*input.Branding, "branding")
		if err != nil {
			return nil, err
		}
		b.Branding = branding
	}

	if input.LogoFileID != nil {
		if err := s.assertOwnedFile(ctx, ownerID, *input.LogoFileID); err != nil {
			return nil, err
		}
		b.LogoFileID = input.LogoFileID
	}

	b.CoverImageURL = strings.TrimSpace(input.CoverImageURL)
	if input.GalleryImageURLs != nil {
		b.GalleryImageURLs = input.GalleryImageURLs
	}

	weekly, err := resolveWeeklyHours(input.WeeklyHours, input.WorkingHours)
	if err != nil {
		return nil, err
	}
	if weekly != nil {
		b.WeeklyHours = weekly
	}
	if input.BookingSettings != nil {
		settings, err := common.NormalizeBookingSettings(*input.BookingSettings, "booking_settings")
		if err != nil {
			return nil, err
		}
		b.BookingSettings = settings
	}
	if actorRole == user.RoleAdmin && input.Status.Valid() {
		b.Status = input.Status
	}
	b.SyncLegacyWorkingHours()
	if err := s.businesses.Create(ctx, b); err != nil {
		return nil, err
	}
	return s.businesses.FindByID(ctx, b.ID)
}

func (s *BusinessService) UpdateBusiness(ctx context.Context, actorID uuid.UUID, actorRole user.Role, id uuid.UUID, input UpdateBusinessInput) (*business.Business, error) {
	b, err := s.requireBusinessManager(ctx, actorID, actorRole, id)
	if err != nil {
		return nil, err
	}
	if input.Slug != nil {
		slug, err := ValidateSlug(*input.Slug)
		if err != nil {
			return nil, err
		}
		b.Slug = slug
	}
	if input.Name != nil {
		b.Name = strings.TrimSpace(*input.Name)
	}
	if input.Description != nil {
		b.Description = strings.TrimSpace(*input.Description)
	}
	if input.Category != nil {
		b.Category = strings.TrimSpace(*input.Category)
	}
	if input.Address != nil {
		b.Address = strings.TrimSpace(*input.Address)
	}
	if input.Latitude != nil {
		b.Latitude = *input.Latitude
	}
	if input.Longitude != nil {
		b.Longitude = *input.Longitude
	}
	if input.Phone != nil {
		b.Phone = strings.TrimSpace(*input.Phone)
	}
	if input.CoverImageURL != nil {
		b.CoverImageURL = strings.TrimSpace(*input.CoverImageURL)
	}
	// An explicit null clears the logo; the previous file is left in storage so
	// a mistaken change can be undone and cleanup can happen out of band.
	if input.LogoFileID.Set {
		if input.LogoFileID.Value == nil {
			b.LogoFileID = nil
			b.Logo = nil
		} else {
			if err := s.assertOwnedFile(ctx, b.OwnerID, *input.LogoFileID.Value); err != nil {
				return nil, err
			}
			b.LogoFileID = input.LogoFileID.Value
		}
	}
	if input.ThemeColors != nil {
		colors, err := business.NormalizeThemeColors(*input.ThemeColors, "theme_colors")
		if err != nil {
			return nil, err
		}
		b.ThemeColors = colors
	}
	if input.Branding != nil {
		branding, err := business.NormalizeBranding(*input.Branding, "branding")
		if err != nil {
			return nil, err
		}
		b.Branding = branding
	}
	if input.GalleryImageURLs != nil {
		b.GalleryImageURLs = input.GalleryImageURLs
	}
	weekly, err := resolveWeeklyHours(input.WeeklyHours, input.WorkingHours)
	if err != nil {
		return nil, err
	}
	if weekly != nil {
		b.WeeklyHours = weekly
	}
	if input.Timezone != nil {
		loc, err := common.LoadLocation(*input.Timezone)
		if err != nil {
			return nil, err
		}
		b.Timezone = loc.String()
	}
	if input.BookingSettings != nil {
		settings, err := common.NormalizeBookingSettings(*input.BookingSettings, "booking_settings")
		if err != nil {
			return nil, err
		}
		b.BookingSettings = settings
	}
	if input.Status != nil {
		if actorRole != user.RoleAdmin {
			return nil, apperror.New(apperror.Forbidden, "only admins can change business status")
		}
		if !input.Status.Valid() {
			return nil, apperror.New(apperror.Invalid, "invalid business status")
		}
		b.Status = *input.Status
	}
	b.UpdatedAt = s.now.UTC()
	b.SyncLegacyWorkingHours()
	if err := s.businesses.Update(ctx, b); err != nil {
		return nil, err
	}
	return s.businesses.FindByID(ctx, id)
}

// resolveWeeklyHours prefers the richer weekly_hours field and falls back to
// the legacy working_hours array, mapping each weekday onto a single period.
func resolveWeeklyHours(weekly []common.WeeklyHours, legacy []common.WorkingPeriod) ([]common.WeeklyHours, error) {
	if len(weekly) > 0 {
		return common.NormalizeWeeklyHours(weekly, "weekly_hours")
	}
	if len(legacy) > 0 {
		if err := common.ValidateWorkingHours(legacy); err != nil {
			return nil, err
		}
		return common.NormalizeWeeklyHours(common.WeeklyFromLegacy(legacy), "working_hours")
	}
	return nil, nil
}

func (s *BusinessService) assertOwnedFile(ctx context.Context, ownerID, fileID uuid.UUID) error {
	if s.files == nil {
		return apperror.New(apperror.Unavailable, "file storage is not configured")
	}
	item, err := s.files.FindByID(ctx, fileID)
	if err != nil {
		if apperror.KindOf(err) == apperror.NotFound {
			return apperror.NewField("logo_file_id", "logo_file_id must reference an uploaded image")
		}
		return err
	}
	if item.OwnerID != ownerID {
		return apperror.NewField("logo_file_id", "logo_file_id must reference a file uploaded by this owner")
	}
	if !strings.HasPrefix(item.MimeType, "image/") {
		return apperror.NewField("logo_file_id", "logo_file_id must reference an image file")
	}
	return nil
}

func (s *BusinessService) SearchBusinesses(ctx context.Context, filter business.SearchFilter) ([]business.Business, int, error) {
	return s.businesses.Search(ctx, filter)
}

func (s *BusinessService) GetBusiness(ctx context.Context, id uuid.UUID) (*business.Business, error) {
	return s.businesses.FindByID(ctx, id)
}

func (s *BusinessService) ListMyBusinesses(ctx context.Context, actorID uuid.UUID, actorRole user.Role) ([]business.Business, error) {
	if actorRole != user.RoleBusinessOwner && actorRole != user.RoleAdmin {
		return nil, apperror.New(apperror.Forbidden, "business owner role required")
	}
	return s.businesses.ListByOwner(ctx, actorID)
}

type PublicBusiness struct {
	Business          *business.Business         `json:"business"`
	Services          []service.Service          `json:"services"`
	Staff             []staff.StaffMember        `json:"staff"`
	BookingAcceptance business.BookingAcceptance `json:"booking_acceptance"`
	// Preview is true when the page was served through a preview link rather
	// than because it is published. Booking is closed in that mode.
	Preview bool `json:"preview"`
}

// GetPublicBusiness serves the customer-facing page. The page is only served
// once the owner published it and an admin approved the business.
//
// A valid preview token stands in for both, so an owner can review the page
// before it goes live. Preview is read-only: the response says so, and public
// booking checks publication for itself rather than trusting this call.
func (s *BusinessService) GetPublicBusiness(ctx context.Context, slug, previewToken string) (*PublicBusiness, error) {
	b, err := s.businesses.FindBySlug(ctx, strings.ToLower(strings.TrimSpace(slug)))
	if err != nil {
		return nil, err
	}
	preview := false
	if strings.TrimSpace(previewToken) != "" {
		if s.preview == nil {
			return nil, apperror.New(apperror.Unavailable, "preview links are not configured")
		}
		previewed, err := s.preview.verify(previewToken)
		if err != nil {
			return nil, err
		}
		if previewed != b.ID {
			return nil, apperror.NewDetailed(apperror.Forbidden, CodePreviewTokenInvalid,
				"the preview link is invalid or has expired", nil)
		}
		preview = true
	}
	if !preview {
		if err := b.Bookable(); err != nil {
			return nil, err
		}
		// Publishing and admin approval are not enough on their own: the public
		// page is a paid feature.
		if s.entitlements != nil {
			if err := s.entitlements.RequireActive(ctx, b.ID); err != nil {
				return nil, err
			}
		}
	}
	services, err := s.services.ListByBusiness(ctx, b.ID, true)
	if err != nil {
		return nil, err
	}
	members, err := s.staff.ListByBusiness(ctx, b.ID, true)
	if err != nil {
		return nil, err
	}
	acceptance, err := s.bookingAcceptance(b)
	if err != nil {
		return nil, err
	}
	if preview {
		// A preview must never look bookable, whatever the acceptance window
		// says, so the frontend cannot render a live booking button from it.
		acceptance = business.BookingAcceptance{IsOpen: false}
	}
	return &PublicBusiness{
		Business: b, Services: services, Staff: members,
		BookingAcceptance: acceptance, Preview: preview,
	}, nil
}

func (s *BusinessService) bookingAcceptance(b *business.Business) (business.BookingAcceptance, error) {
	loc, err := b.Location()
	if err != nil {
		return business.BookingAcceptance{}, err
	}
	availability := common.Availability{BookingSettings: b.BookingSettings}
	reopensAt := availability.OnlineBookingReopensAt(s.now.Now(), loc)
	if reopensAt == nil {
		return business.BookingAcceptance{IsOpen: true}, nil
	}
	local := reopensAt.In(loc)
	return business.BookingAcceptance{IsOpen: false, ReopensAt: &local}, nil
}

// SlugAvailability answers the wizard's "is this address free" question. It is
// advisory only: the unique index is what finally decides.
type SlugAvailability struct {
	Slug      string `json:"slug"`
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

func (s *BusinessService) CheckSlug(ctx context.Context, actorID uuid.UUID, actorRole user.Role, raw string) (*SlugAvailability, error) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if _, err := ValidateSlug(slug); err != nil {
		return &SlugAvailability{Slug: slug, Available: false, Reason: apperror.MessageOf(err)}, nil
	}
	var exclude *uuid.UUID
	if actorRole == user.RoleBusinessOwner {
		// An owner renaming a business should not collide with itself.
		owned, err := s.businesses.ListByOwner(ctx, actorID)
		if err != nil {
			return nil, err
		}
		for index := range owned {
			if owned[index].Slug == slug {
				id := owned[index].ID
				exclude = &id
				break
			}
		}
	}
	taken, err := s.businesses.SlugExists(ctx, slug, exclude)
	if err != nil {
		return nil, err
	}
	result := &SlugAvailability{Slug: slug, Available: !taken}
	if taken {
		result.Reason = "slug is already taken"
	}
	return result, nil
}

// SetPublished flips the owner-controlled publish switch. Admin review status
// is tracked separately and is not affected.
//
// Publishing needs an active subscription; unpublishing never does, so a
// business whose term lapsed can still take its page down.
func (s *BusinessService) SetPublished(ctx context.Context, actor Actor, actorRole user.Role, id uuid.UUID, published bool) (*business.Business, error) {
	actorID := uuid.Nil
	if actor.ID != nil {
		actorID = *actor.ID
	}
	if _, err := s.requireBusinessManager(ctx, actorID, actorRole, id); err != nil {
		return nil, err
	}
	if published && s.entitlements != nil {
		if err := s.entitlements.RequireActive(ctx, id); err != nil {
			return nil, err
		}
	}
	if err := s.businesses.SetPublished(ctx, id, published); err != nil {
		return nil, err
	}
	action := audit.ActionBusinessUnpublished
	if published {
		action = audit.ActionBusinessPublished
	}
	s.audit.Record(ctx, actor, action, audit.EntityBusiness, &id, &id, nil)
	return s.businesses.FindByID(ctx, id)
}

func (s *BusinessService) CreateService(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID, input CreateServiceInput) (*service.Service, error) {
	if _, err := s.requireBusinessManager(ctx, actorID, actorRole, businessID); err != nil {
		return nil, err
	}
	svc, err := service.New(businessID, input.Name, input.Description, input.DurationMinutes, input.PriceRials, s.now.UTC())
	if err != nil {
		return nil, err
	}
	if input.Active != nil {
		svc.Active = *input.Active
	}
	if input.SortOrder != nil {
		if *input.SortOrder < 0 {
			return nil, apperror.NewField("sort_order", "sort_order cannot be negative")
		}
		svc.SortOrder = *input.SortOrder
	}
	if err := s.services.Create(ctx, svc); err != nil {
		return nil, err
	}
	return svc, nil
}

func (s *BusinessService) UpdateService(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID, serviceID uuid.UUID, input UpdateServiceInput) (*service.Service, error) {
	if _, err := s.requireBusinessManager(ctx, actorID, actorRole, businessID); err != nil {
		return nil, err
	}
	svc, err := s.services.FindByID(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if svc.BusinessID != businessID {
		return nil, apperror.New(apperror.NotFound, "service not found")
	}
	if input.Name != nil {
		svc.Name = strings.TrimSpace(*input.Name)
		if svc.Name == "" {
			return nil, apperror.New(apperror.Invalid, "service name is required")
		}
	}
	if input.Description != nil {
		svc.Description = strings.TrimSpace(*input.Description)
	}
	if input.DurationMinutes != nil {
		if *input.DurationMinutes <= 0 {
			return nil, apperror.New(apperror.Invalid, "service duration must be positive")
		}
		svc.DurationMinutes = *input.DurationMinutes
	}
	if input.PriceRials != nil {
		if *input.PriceRials < 0 {
			return nil, apperror.New(apperror.Invalid, "service price cannot be negative")
		}
		svc.PriceRials = *input.PriceRials
	}
	if input.Active != nil {
		svc.Active = *input.Active
	}
	if input.SortOrder != nil {
		if *input.SortOrder < 0 {
			return nil, apperror.NewField("sort_order", "sort_order cannot be negative")
		}
		svc.SortOrder = *input.SortOrder
	}
	svc.UpdatedAt = s.now.UTC()
	if err := s.services.Update(ctx, svc); err != nil {
		return nil, err
	}
	return svc, nil
}

func (s *BusinessService) DeleteService(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID, serviceID uuid.UUID) error {
	if _, err := s.requireBusinessManager(ctx, actorID, actorRole, businessID); err != nil {
		return err
	}
	svc, err := s.services.FindByID(ctx, serviceID)
	if err != nil {
		return err
	}
	if svc.BusinessID != businessID {
		return apperror.New(apperror.NotFound, "service not found")
	}
	return s.services.SoftDelete(ctx, serviceID)
}

func (s *BusinessService) ListServices(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]service.Service, error) {
	return s.services.ListByBusiness(ctx, businessID, activeOnly)
}

func (s *BusinessService) CreateStaff(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID, input CreateStaffInput) (*staff.StaffMember, error) {
	if _, err := s.requireBusinessManager(ctx, actorID, actorRole, businessID); err != nil {
		return nil, err
	}
	if err := s.assertServicesBelongToBusiness(ctx, businessID, input.AssignedServiceIDs); err != nil {
		return nil, err
	}
	// Two active members of one business must not share a name. Without this a
	// repeated wizard submission quietly leaves a second "default" member
	// behind, which then shows up twice on the public page.
	existing, err := s.staff.ListByBusiness(ctx, businessID, true)
	if err != nil {
		return nil, err
	}
	for _, member := range existing {
		if strings.EqualFold(strings.TrimSpace(member.Name), strings.TrimSpace(input.Name)) {
			return nil, apperror.NewDetailed(apperror.Conflict, "STAFF_NAME_TAKEN",
				"an active staff member with this name already exists", nil)
		}
	}
	member, err := staff.New(businessID, input.UserID, input.Name, input.Bio, input.AssignedServiceIDs, s.now.UTC())
	if err != nil {
		return nil, err
	}
	weekly, err := resolveWeeklyHours(input.WeeklyHours, input.WorkingHours)
	if err != nil {
		return nil, err
	}
	if weekly != nil {
		member.WeeklyHours = weekly
	}
	if err := s.staff.Create(ctx, member); err != nil {
		return nil, err
	}
	return member, nil
}

func (s *BusinessService) ListStaff(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]staff.StaffMember, error) {
	return s.staff.ListByBusiness(ctx, businessID, activeOnly)
}

// AvailableSlots is kept on the business service so the public slots endpoint
// keeps its route, but the calculation lives in the availability service.
func (s *BusinessService) AvailableSlots(ctx context.Context, businessID, serviceID uuid.UUID, staffID *uuid.UUID, date string) ([]Slot, error) {
	return s.availability.Slots(ctx, businessID, serviceID, staffID, date)
}

func (s *BusinessService) requireBusinessManager(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID) (*business.Business, error) {
	b, err := s.businesses.FindByID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if actorRole == user.RoleAdmin || (actorRole == user.RoleBusinessOwner && b.OwnerID == actorID) {
		return b, nil
	}
	return nil, apperror.New(apperror.Forbidden, "not allowed to manage this business")
}

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// reservedSlugs keeps public addresses that the platform itself needs, plus the
// words a dashboard route is likely to use.
var reservedSlugs = map[string]struct{}{
	"admin": {}, "api": {}, "dashboard": {}, "create": {}, "new": {}, "login": {},
	"logout": {}, "signup": {}, "register": {}, "settings": {}, "account": {},
	"swagger": {}, "docs": {}, "uploads": {}, "auth": {}, "public": {}, "health": {},
	"businesses": {}, "bookings": {}, "static": {}, "assets": {}, "www": {},
}

func ValidateSlug(raw string) (string, error) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if len(slug) < 3 || len(slug) > 80 || !slugPattern.MatchString(slug) {
		return "", apperror.NewField("slug", "slug must be 3-80 lowercase letters, numbers, or hyphens")
	}
	if _, reserved := reservedSlugs[slug]; reserved {
		return "", apperror.NewDetailed(apperror.Validation, "SLUG_RESERVED", "slug is reserved", nil)
	}
	return slug, nil
}
