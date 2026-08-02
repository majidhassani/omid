package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/auth"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/favorite"
	"github.com/majid/omid-booking/internal/domain/notification"
	"github.com/majid/omid-booking/internal/domain/otp"
	"github.com/majid/omid-booking/internal/domain/referral"
	"github.com/majid/omid-booking/internal/domain/review"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
	phoneutil "github.com/majid/omid-booking/internal/shared/phone"
)

type Services struct {
	Auth         *AuthService
	Business     *BusinessService
	Booking      *BookingService
	Review       *ReviewService
	Favorite     *FavoriteService
	Referral     *ReferralService
	Notification *NotificationService
	Admin        *AdminService
}

type Repositories struct {
	Users         user.Repository
	Businesses    business.Repository
	Services      service.Repository
	Staff         staff.Repository
	Bookings      booking.Repository
	Reviews       review.Repository
	Favorites     favorite.Repository
	Referrals     referral.Repository
	OTPs          otp.Repository
	Notifications notification.Repository
}

func NewServices(repos Repositories, hasher auth.PasswordHasher, issuer auth.TokenIssuer, sender notification.Sender) Services {
	businessSvc := NewBusinessService(repos.Businesses, repos.Services, repos.Staff, repos.Bookings)
	bookingSvc := NewBookingService(repos.Businesses, repos.Services, repos.Staff, repos.Bookings, BookingDependencies{
		Users: repos.Users, Notifications: repos.Notifications, Sender: sender,
	})
	return Services{
		Auth:         NewAuthService(repos.Users, repos.OTPs, hasher, issuer),
		Business:     businessSvc,
		Booking:      bookingSvc,
		Review:       NewReviewService(repos.Bookings, repos.Reviews, repos.Businesses),
		Favorite:     NewFavoriteService(repos.Businesses, repos.Favorites),
		Referral:     NewReferralService(repos.Businesses, repos.Referrals),
		Notification: NewNotificationService(repos.Notifications),
		Admin:        NewAdminService(repos),
	}
}

type AuthService struct {
	users  user.Repository
	otps   otp.Repository
	hasher auth.PasswordHasher
	issuer auth.TokenIssuer
}

type RegisterInput struct {
	Username string
	Password string
	FullName string
	Role     user.Role
}

type LoginInput struct {
	Username string
	Password string
}

type AuthResult struct {
	User        user.User   `json:"user"`
	AccessToken string      `json:"access_token"`
	Claims      auth.Claims `json:"claims"`
}

func NewAuthService(users user.Repository, otps otp.Repository, hasher auth.PasswordHasher, issuer auth.TokenIssuer) *AuthService {
	return &AuthService{users: users, otps: otps, hasher: hasher, issuer: issuer}
}

const mockOTPCode = "12345"

type OTPRequestResult struct {
	Phone     string      `json:"phone"`
	Purpose   otp.Purpose `json:"purpose"`
	ExpiresAt time.Time   `json:"expires_at"`
	MockCode  string      `json:"mock_code"`
}

func (s *AuthService) RequestOTP(ctx context.Context, rawPhone string, purpose otp.Purpose) (*OTPRequestResult, error) {
	if s.otps == nil {
		return nil, apperror.New(apperror.Unavailable, "OTP service is not configured")
	}
	phone, err := phoneutil.NormalizeIran(rawPhone)
	if err != nil {
		return nil, err
	}
	if !purpose.Valid() {
		return nil, apperror.New(apperror.Invalid, "purpose must be REGISTER or LOGIN")
	}
	now := time.Now().UTC()
	count, err := s.otps.CountRecent(ctx, phone, now.Add(-10*time.Minute))
	if err != nil {
		return nil, err
	}
	if count >= 3 {
		return nil, apperror.New(apperror.RateLimited, "OTP request limit reached; try again later")
	}
	sum := sha256.Sum256([]byte(mockOTPCode))
	challenge := &otp.Challenge{ID: uuid.New(), Phone: phone, Purpose: purpose, CodeHash: hex.EncodeToString(sum[:]), ExpiresAt: now.Add(5 * time.Minute), CreatedAt: now}
	if err := s.otps.Create(ctx, challenge); err != nil {
		return nil, err
	}
	return &OTPRequestResult{Phone: phone, Purpose: purpose, ExpiresAt: challenge.ExpiresAt, MockCode: mockOTPCode}, nil
}

func (s *AuthService) VerifyOTP(ctx context.Context, rawPhone, code, fullName string, role user.Role) (*AuthResult, error) {
	if s.otps == nil {
		return nil, apperror.New(apperror.Unavailable, "OTP service is not configured")
	}
	phone, err := phoneutil.NormalizeIran(rawPhone)
	if err != nil {
		return nil, err
	}
	challenge, err := s.otps.FindLatest(ctx, phone)
	if err != nil {
		return nil, apperror.New(apperror.Unauthenticated, "OTP was not requested")
	}
	now := time.Now().UTC()
	if now.After(challenge.ExpiresAt) {
		return nil, apperror.New(apperror.Unauthenticated, "OTP code has expired")
	}
	if challenge.Attempts >= 5 {
		return nil, apperror.New(apperror.RateLimited, "too many failed OTP attempts")
	}
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	if hex.EncodeToString(sum[:]) != challenge.CodeHash {
		_ = s.otps.IncrementAttempts(ctx, challenge.ID)
		return nil, apperror.New(apperror.Unauthenticated, "invalid OTP code")
	}
	if role == "" {
		role = user.RoleBusinessOwner
	}
	if role != user.RoleBusinessOwner {
		return nil, apperror.New(apperror.Invalid, "OTP flow supports BUSINESS_OWNER role")
	}
	u, err := s.users.FindByPhone(ctx, phone)
	if err != nil {
		if apperror.KindOf(err) != apperror.NotFound {
			return nil, err
		}
		if challenge.Purpose == otp.PurposeLogin {
			return nil, apperror.New(apperror.Unauthenticated, "account not found")
		}
		if strings.TrimSpace(fullName) == "" {
			return nil, apperror.New(apperror.Invalid, "full_name is required for registration")
		}
		u, err = user.NewWithPhone(phone, fullName, role)
		if err != nil {
			return nil, err
		}
		if err := s.users.Create(ctx, u); err != nil {
			return nil, err
		}
	} else {
		if u.Role != user.RoleBusinessOwner {
			return nil, apperror.New(apperror.Forbidden, "phone belongs to an unsupported account role")
		}
		if err := s.users.UpdateOTPProfile(ctx, u.ID, fullName, now); err != nil {
			return nil, err
		}
		u, err = s.users.FindByID(ctx, u.ID)
		if err != nil {
			return nil, err
		}
	}
	if err := s.otps.MarkVerified(ctx, challenge.ID, now); err != nil {
		return nil, err
	}
	return s.issue(ctx, *u)
}

func (s *AuthService) Register(ctx context.Context, input RegisterInput) (*AuthResult, error) {
	input.Username = strings.TrimSpace(strings.ToLower(input.Username))
	if len(input.Password) < 8 {
		return nil, apperror.New(apperror.Invalid, "password must be at least 8 characters")
	}
	if len(input.Password) > 72 {
		return nil, apperror.New(apperror.Invalid, "password must be at most 72 characters")
	}
	if input.Role == "" {
		input.Role = user.RoleCustomer
	}
	if !input.Role.Valid() {
		return nil, apperror.New(apperror.Invalid, "invalid role")
	}
	if input.Role == user.RoleAdmin {
		return nil, apperror.New(apperror.Forbidden, "admin users must be created by an administrator")
	}
	if _, err := s.users.FindByUsername(ctx, input.Username); err == nil {
		return nil, apperror.New(apperror.Conflict, "username already exists")
	} else if apperror.KindOf(err) != apperror.NotFound {
		return nil, err
	}
	hash, err := s.hasher.Hash(input.Password)
	if err != nil {
		return nil, apperror.Wrap(apperror.Internal, "could not hash password", err)
	}
	u, err := user.New(input.Username, hash, input.FullName, input.Role)
	if err != nil {
		return nil, err
	}
	if err := s.users.Create(ctx, u); err != nil {
		return nil, err
	}
	return s.issue(ctx, *u)
}

func (s *AuthService) Login(ctx context.Context, input LoginInput) (*AuthResult, error) {
	u, err := s.users.FindByUsername(ctx, strings.TrimSpace(input.Username))
	if err != nil {
		return nil, apperror.New(apperror.Unauthenticated, "invalid username or password")
	}
	if err := s.hasher.Compare(u.PasswordHash, input.Password); err != nil {
		return nil, apperror.New(apperror.Unauthenticated, "invalid username or password")
	}
	return s.issue(ctx, *u)
}

func (s *AuthService) Me(ctx context.Context, id uuid.UUID) (*user.User, error) {
	return s.users.FindByID(ctx, id)
}

func (s *AuthService) issue(ctx context.Context, u user.User) (*AuthResult, error) {
	token, claims, err := s.issuer.Issue(ctx, u)
	if err != nil {
		return nil, apperror.Wrap(apperror.Internal, "could not issue token", err)
	}
	return &AuthResult{User: u, AccessToken: token, Claims: claims}, nil
}

type BusinessService struct {
	businesses business.Repository
	services   service.Repository
	staff      staff.Repository
	bookings   booking.Repository
}

type CreateBusinessInput struct {
	OwnerID               *uuid.UUID
	Slug                  string
	Name                  string
	Description           string
	Category              string
	Address               string
	Latitude              float64
	Longitude             float64
	Phone                 string
	LogoURL               string
	CoverImageURL         string
	GalleryImageURLs      []string
	WorkingHours          []common.WorkingPeriod
	Timezone              string
	AvailabilityOverrides []common.AvailabilityOverride
	OnlineBookingHours    common.OnlineBookingHours
	Status                business.Status
}

type UpdateBusinessInput struct {
	Slug                  *string
	Name                  *string
	Description           *string
	Category              *string
	Address               *string
	Latitude              *float64
	Longitude             *float64
	Phone                 *string
	LogoURL               *string
	CoverImageURL         *string
	GalleryImageURLs      []string
	WorkingHours          []common.WorkingPeriod
	Timezone              *string
	AvailabilityOverrides []common.AvailabilityOverride
	OnlineBookingHours    *common.OnlineBookingHours
	Status                *business.Status
}

type CreateServiceInput struct {
	Name            string
	Description     string
	DurationMinutes int
	PriceRials      int64
	Active          *bool
}

type UpdateServiceInput struct {
	Name            *string
	Description     *string
	DurationMinutes *int
	PriceRials      *int64
	Active          *bool
}

type CreateStaffInput struct {
	UserID             *uuid.UUID
	Name               string
	Bio                string
	AssignedServiceIDs []uuid.UUID
	WorkingHours       []common.WorkingPeriod
}

type Slot struct {
	StartTime time.Time  `json:"start_time"`
	EndTime   time.Time  `json:"end_time"`
	StaffID   *uuid.UUID `json:"staff_id,omitempty"`
}

func NewBusinessService(businesses business.Repository, services service.Repository, staff staff.Repository, bookings booking.Repository) *BusinessService {
	return &BusinessService{businesses: businesses, services: services, staff: staff, bookings: bookings}
}

func (s *BusinessService) CreateBusiness(ctx context.Context, actorID uuid.UUID, actorRole user.Role, input CreateBusinessInput) (*business.Business, error) {
	if actorRole != user.RoleBusinessOwner && actorRole != user.RoleAdmin {
		return nil, apperror.New(apperror.Forbidden, "only business owners or admins can create businesses")
	}
	ownerID := actorID
	if actorRole == user.RoleAdmin && input.OwnerID != nil {
		ownerID = *input.OwnerID
	}
	b, err := business.New(ownerID, input.Name, input.Description, input.Category, input.Address, input.Latitude, input.Longitude, input.Phone)
	if err != nil {
		return nil, err
	}
	slug, err := validateSlug(input.Slug)
	if err != nil {
		return nil, err
	}
	b.Slug = slug
	if input.Timezone != "" {
		b.Timezone = strings.TrimSpace(input.Timezone)
	}
	if _, err := time.LoadLocation(b.Timezone); err != nil {
		return nil, apperror.NewField("timezone", "timezone must be a valid IANA timezone")
	}
	b.CoverImageURL = strings.TrimSpace(input.CoverImageURL)
	b.LogoURL = strings.TrimSpace(input.LogoURL)
	if input.GalleryImageURLs != nil {
		b.GalleryImageURLs = input.GalleryImageURLs
	}
	if len(input.WorkingHours) > 0 {
		if err := common.ValidateWorkingHours(input.WorkingHours); err != nil {
			return nil, err
		}
		b.WorkingHours = input.WorkingHours
	}
	if err := common.ValidateAvailabilityOverrides(input.AvailabilityOverrides); err != nil {
		return nil, err
	}
	if err := common.ValidateOnlineBookingHours(input.OnlineBookingHours); err != nil {
		return nil, err
	}
	b.AvailabilityOverrides = input.AvailabilityOverrides
	b.OnlineBookingHours = input.OnlineBookingHours
	if actorRole == user.RoleAdmin && input.Status.Valid() {
		b.Status = input.Status
	}
	if err := s.businesses.Create(ctx, b); err != nil {
		return nil, err
	}
	return b, nil
}

func (s *BusinessService) SearchBusinesses(ctx context.Context, filter business.SearchFilter) ([]business.Business, int, error) {
	return s.businesses.Search(ctx, filter)
}

func (s *BusinessService) GetBusiness(ctx context.Context, id uuid.UUID) (*business.Business, error) {
	return s.businesses.FindByID(ctx, id)
}

func (s *BusinessService) UpdateBusiness(ctx context.Context, actorID uuid.UUID, actorRole user.Role, id uuid.UUID, input UpdateBusinessInput) (*business.Business, error) {
	b, err := s.requireBusinessManager(ctx, actorID, actorRole, id)
	if err != nil {
		return nil, err
	}
	if input.Slug != nil {
		slug, err := validateSlug(*input.Slug)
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
	if input.LogoURL != nil {
		b.LogoURL = strings.TrimSpace(*input.LogoURL)
	}
	if input.GalleryImageURLs != nil {
		b.GalleryImageURLs = input.GalleryImageURLs
	}
	if input.WorkingHours != nil {
		if err := common.ValidateWorkingHours(input.WorkingHours); err != nil {
			return nil, err
		}
		b.WorkingHours = input.WorkingHours
	}
	if input.Timezone != nil {
		zone := strings.TrimSpace(*input.Timezone)
		if _, err := time.LoadLocation(zone); err != nil {
			return nil, apperror.NewField("timezone", "timezone must be a valid IANA timezone")
		}
		b.Timezone = zone
	}
	if input.AvailabilityOverrides != nil {
		if err := common.ValidateAvailabilityOverrides(input.AvailabilityOverrides); err != nil {
			return nil, err
		}
		b.AvailabilityOverrides = input.AvailabilityOverrides
	}
	if input.OnlineBookingHours != nil {
		if err := common.ValidateOnlineBookingHours(*input.OnlineBookingHours); err != nil {
			return nil, err
		}
		b.OnlineBookingHours = *input.OnlineBookingHours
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
	b.UpdatedAt = time.Now().UTC()
	if err := s.businesses.Update(ctx, b); err != nil {
		return nil, err
	}
	return b, nil
}

func (s *BusinessService) CreateService(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID, input CreateServiceInput) (*service.Service, error) {
	if _, err := s.requireBusinessManager(ctx, actorID, actorRole, businessID); err != nil {
		return nil, err
	}
	svc, err := service.New(businessID, input.Name, input.Description, input.DurationMinutes, input.PriceRials)
	if err != nil {
		return nil, err
	}
	if input.Active != nil {
		svc.Active = *input.Active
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
	svc.UpdatedAt = time.Now().UTC()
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

type PublicBusiness struct {
	Business *business.Business  `json:"business"`
	Services []service.Service   `json:"services"`
	Staff    []staff.StaffMember `json:"staff"`
}

func (s *BusinessService) GetPublicBusiness(ctx context.Context, slug string) (*PublicBusiness, error) {
	b, err := s.businesses.FindBySlug(ctx, strings.ToLower(strings.TrimSpace(slug)))
	if err != nil {
		return nil, err
	}
	services, err := s.services.ListByBusiness(ctx, b.ID, true)
	if err != nil {
		return nil, err
	}
	members, err := s.staff.ListByBusiness(ctx, b.ID, true)
	if err != nil {
		return nil, err
	}
	return &PublicBusiness{Business: b, Services: services, Staff: members}, nil
}

func (s *BusinessService) ListMyBusinesses(ctx context.Context, actorID uuid.UUID, actorRole user.Role) ([]business.Business, error) {
	if actorRole != user.RoleBusinessOwner && actorRole != user.RoleAdmin {
		return nil, apperror.New(apperror.Forbidden, "business owner role required")
	}
	return s.businesses.ListByOwner(ctx, actorID)
}

var slugPattern = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)
var reservedSlugs = map[string]struct{}{"admin": {}, "api": {}, "dashboard": {}, "swagger": {}, "uploads": {}, "auth": {}}

func validateSlug(raw string) (string, error) {
	slug := strings.ToLower(strings.TrimSpace(raw))
	if len(slug) < 3 || len(slug) > 80 || !slugPattern.MatchString(slug) {
		return "", apperror.New(apperror.Invalid, "slug must be 3-80 lowercase letters, numbers, or hyphens")
	}
	if _, reserved := reservedSlugs[slug]; reserved {
		return "", apperror.New(apperror.Invalid, "slug is reserved")
	}
	return slug, nil
}

func (s *BusinessService) CreateStaff(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID, input CreateStaffInput) (*staff.StaffMember, error) {
	if _, err := s.requireBusinessManager(ctx, actorID, actorRole, businessID); err != nil {
		return nil, err
	}
	for _, serviceID := range input.AssignedServiceIDs {
		svc, err := s.services.FindByID(ctx, serviceID)
		if err != nil {
			return nil, err
		}
		if svc.BusinessID != businessID {
			return nil, apperror.New(apperror.Invalid, "assigned service does not belong to this business")
		}
	}
	member, err := staff.New(businessID, input.UserID, input.Name, input.Bio, input.AssignedServiceIDs)
	if err != nil {
		return nil, err
	}
	if len(input.WorkingHours) > 0 {
		member.WorkingHours = input.WorkingHours
	}
	if err := s.staff.Create(ctx, member); err != nil {
		return nil, err
	}
	return member, nil
}

func (s *BusinessService) ListStaff(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]staff.StaffMember, error) {
	return s.staff.ListByBusiness(ctx, businessID, activeOnly)
}

func (s *BusinessService) AvailableSlots(ctx context.Context, businessID, serviceID uuid.UUID, staffID *uuid.UUID, date time.Time) ([]Slot, error) {
	b, err := s.businesses.FindByID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if b.Status != business.StatusActive {
		return nil, apperror.New(apperror.Invalid, "business is not active")
	}
	svc, err := s.services.FindByID(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if svc.BusinessID != businessID || !svc.Active {
		return nil, apperror.New(apperror.Invalid, "service is not available for this business")
	}
	var staffCandidates []staff.StaffMember
	if staffID != nil {
		member, err := s.staff.FindByID(ctx, *staffID)
		if err != nil {
			return nil, err
		}
		staffCandidates = []staff.StaffMember{*member}
	} else {
		staffCandidates, err = s.staff.ListByBusiness(ctx, businessID, true)
		if err != nil {
			return nil, err
		}
	}
	slots := []Slot{}
	now := time.Now().UTC()
	loc, err := businessLocation(b.Timezone)
	if err != nil {
		return nil, err
	}
	if date.IsZero() {
		date = time.Now().In(loc)
	} else {
		date = time.Date(date.Year(), date.Month(), date.Day(), 12, 0, 0, 0, loc)
	}
	businessOpen, businessClose, businessBoundsErr := common.BoundsForBusinessDate(b.WorkingHours, b.AvailabilityOverrides, date, loc)
	if businessBoundsErr != nil {
		return slots, nil
	}
	if len(staffCandidates) == 0 {
		for _, slot := range generateSlots(businessOpen, businessClose, svc.DurationMinutes, nil, nil) {
			if slot.StartTime.After(now) {
				slots = append(slots, slot)
			}
		}
		return slots, nil
	}
	for _, member := range staffCandidates {
		if member.BusinessID != businessID || !member.Active || !member.CanPerform(serviceID) {
			continue
		}
		open, closeAt, err := common.BoundsForDate(member.WorkingHours, date, loc)
		if err != nil {
			continue
		}
		if open.Before(businessOpen) {
			open = businessOpen
		}
		if closeAt.After(businessClose) {
			closeAt = businessClose
		}
		if !closeAt.After(open) {
			continue
		}
		memberID := member.ID
		candidateSlots := generateSlots(open, closeAt, svc.DurationMinutes, &memberID, func(start, end time.Time) bool {
			conflict, err := s.bookings.HasStaffConflict(ctx, member.ID, start, end, nil)
			return err != nil || conflict
		})
		for _, slot := range candidateSlots {
			if slot.StartTime.After(now) {
				slots = append(slots, slot)
			}
		}
	}
	return slots, nil
}

func businessLocation(zone string) (*time.Location, error) {
	if strings.TrimSpace(zone) == "" {
		return time.UTC, nil
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return nil, apperror.New(apperror.Internal, "business timezone is invalid")
	}
	return loc, nil
}

func generateSlots(open, closeAt time.Time, durationMinutes int, staffID *uuid.UUID, blocked func(start, end time.Time) bool) []Slot {
	duration := time.Duration(durationMinutes) * time.Minute
	var slots []Slot
	for start := open; !start.Add(duration).After(closeAt); start = start.Add(duration) {
		end := start.Add(duration)
		if blocked != nil && blocked(start, end) {
			continue
		}
		var sid *uuid.UUID
		if staffID != nil {
			copied := *staffID
			sid = &copied
		}
		slots = append(slots, Slot{StartTime: start.UTC(), EndTime: end.UTC(), StaffID: sid})
	}
	return slots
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

type BookingService struct {
	businesses    business.Repository
	services      service.Repository
	staff         staff.Repository
	bookings      booking.Repository
	users         user.Repository
	notifications notification.Repository
	sender        notification.Sender
	now           func() time.Time
}

type BookingDependencies struct {
	Users         user.Repository
	Notifications notification.Repository
	Sender        notification.Sender
}

type CreateBookingInput struct {
	BusinessID    uuid.UUID
	ServiceID     uuid.UUID
	StaffID       *uuid.UUID
	StartTime     time.Time
	Notes         string
	CustomerName  string
	CustomerPhone string
}

func NewBookingService(businesses business.Repository, services service.Repository, staffRepo staff.Repository, bookings booking.Repository, dependencies ...BookingDependencies) *BookingService {
	s := &BookingService{businesses: businesses, services: services, staff: staffRepo, bookings: bookings, now: time.Now}
	if len(dependencies) > 0 {
		s.users = dependencies[0].Users
		s.notifications = dependencies[0].Notifications
		s.sender = dependencies[0].Sender
	}
	return s
}

func (s *BookingService) CreateBooking(ctx context.Context, customerID uuid.UUID, input CreateBookingInput) (*booking.Booking, error) {
	return s.create(ctx, &customerID, input, "")
}

func (s *BookingService) CreateGuestBooking(ctx context.Context, input CreateBookingInput) (*booking.Booking, error) {
	phone, err := phoneutil.NormalizeIran(input.CustomerPhone)
	if err != nil {
		return nil, err
	}
	input.CustomerPhone = phone
	if strings.TrimSpace(input.CustomerName) == "" {
		return nil, apperror.New(apperror.Invalid, "customer_name is required")
	}
	token, err := secureToken()
	if err != nil {
		return nil, err
	}
	return s.create(ctx, nil, input, token)
}

func (s *BookingService) create(ctx context.Context, customerID *uuid.UUID, input CreateBookingInput, trackingToken string) (*booking.Booking, error) {
	b, err := s.businesses.FindByID(ctx, input.BusinessID)
	if err != nil {
		return nil, err
	}
	if b.Status != business.StatusActive {
		return nil, apperror.New(apperror.Invalid, "business is not active")
	}
	if customerID == nil {
		loc, locationErr := businessLocation(b.Timezone)
		if locationErr != nil {
			return nil, locationErr
		}
		reopensAt, hoursErr := common.OnlineBookingReopensAt(b.OnlineBookingHours, s.now(), loc)
		if hoursErr != nil {
			return nil, apperror.Wrap(apperror.Internal, "online booking hours are invalid", hoursErr)
		}
		if reopensAt != nil {
			return nil, apperror.NewDetailed(apperror.Conflict, "ONLINE_BOOKING_CLOSED", "online booking is currently closed", map[string]any{
				"reopens_at": reopensAt.Format(time.RFC3339),
			})
		}
	}
	svc, err := s.services.FindByID(ctx, input.ServiceID)
	if err != nil {
		return nil, err
	}
	if svc.BusinessID != input.BusinessID || !svc.Active {
		return nil, apperror.New(apperror.Invalid, "service is not available for this business")
	}
	loc, err := businessLocation(b.Timezone)
	if err != nil {
		return nil, err
	}
	businessOpen, businessClose, err := common.BoundsForBusinessDate(b.WorkingHours, b.AvailabilityOverrides, input.StartTime, loc)
	if err != nil {
		return nil, err
	}
	workingHours := b.WorkingHours
	staffID := input.StaffID
	if input.StaffID != nil {
		member, err := s.staff.FindByID(ctx, *input.StaffID)
		if err != nil {
			return nil, err
		}
		if member.BusinessID != input.BusinessID || !member.Active {
			return nil, apperror.New(apperror.Invalid, "staff member is not available for this business")
		}
		if !member.CanPerform(input.ServiceID) {
			return nil, apperror.New(apperror.Invalid, "staff member is not assigned to this service")
		}
		workingHours = member.WorkingHours
	} else {
		members, err := s.staff.ListByBusiness(ctx, input.BusinessID, true)
		if err != nil {
			return nil, err
		}
		end := input.StartTime.Add(time.Duration(svc.DurationMinutes) * time.Minute)
		eligible := 0
		for _, member := range members {
			if !member.CanPerform(input.ServiceID) {
				continue
			}
			eligible++
			open, closeAt, boundsErr := common.BoundsForDate(member.WorkingHours, input.StartTime, loc)
			if boundsErr != nil || input.StartTime.Before(open) || end.After(closeAt) {
				continue
			}
			conflict, conflictErr := s.bookings.HasStaffConflict(ctx, member.ID, input.StartTime.UTC(), end.UTC(), nil)
			if conflictErr != nil {
				return nil, conflictErr
			}
			if !conflict {
				id := member.ID
				staffID = &id
				workingHours = member.WorkingHours
				break
			}
		}
		if eligible > 0 && staffID == nil {
			return nil, apperror.New(apperror.Conflict, "no staff member is available in this time range")
		}
	}
	var newBooking *booking.Booking
	if customerID == nil {
		newBooking, err = booking.NewGuest(input.BusinessID, input.ServiceID, staffID, input.StartTime, svc.DurationMinutes, input.CustomerName, input.CustomerPhone, input.Notes, trackingToken)
	} else {
		newBooking, err = booking.New(customerID, input.BusinessID, input.ServiceID, staffID, input.StartTime, svc.DurationMinutes, input.Notes)
	}
	if err != nil {
		return nil, err
	}
	open, closeAt, err := common.BoundsForDate(workingHours, newBooking.StartTime, loc)
	if err != nil {
		return nil, err
	}
	if newBooking.StartTime.Before(open) || newBooking.EndTime.After(closeAt) {
		return nil, apperror.New(apperror.Invalid, "booking time is outside working hours")
	}
	if newBooking.StartTime.Before(businessOpen) || newBooking.EndTime.After(businessClose) {
		return nil, apperror.New(apperror.Invalid, "booking time is outside business working hours")
	}
	if staffID != nil {
		conflict, err := s.bookings.HasStaffConflict(ctx, *staffID, newBooking.StartTime, newBooking.EndTime, nil)
		if err != nil {
			return nil, err
		}
		if conflict {
			return nil, apperror.New(apperror.Conflict, "staff member already has a booking in this time range")
		}
	}
	if err := s.bookings.Create(ctx, newBooking); err != nil {
		return nil, err
	}
	newBooking.Service = &booking.Reference{ID: svc.ID, Name: svc.Name}
	if customerID == nil {
		s.notifyGuestBooking(ctx, b, svc, newBooking)
	}
	return newBooking, nil
}

func secureToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", apperror.Wrap(apperror.Internal, "could not generate tracking token", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func (s *BookingService) notifyGuestBooking(ctx context.Context, b *business.Business, svc *service.Service, bk *booking.Booking) {
	message := fmt.Sprintf("رزرو جدید: %s، %s، %s", bk.CustomerName, svc.Name, bk.StartTime.Format(time.RFC3339))
	if s.notifications != nil {
		item := &notification.Notification{ID: uuid.New(), UserID: b.OwnerID, Type: "BOOKING_CREATED", Title: "رزرو جدید", Message: message,
			Data: map[string]any{"booking_id": bk.ID.String(), "service_id": svc.ID.String()}, CreatedAt: time.Now().UTC()}
		_ = s.notifications.Create(ctx, item)
	}
	if s.sender != nil {
		phone := ""
		if s.users != nil {
			if owner, err := s.users.FindByID(ctx, b.OwnerID); err == nil {
				phone = owner.Phone
			}
		}
		msg := notification.BookingMessage{RecipientPhone: phone, CustomerName: bk.CustomerName, ServiceName: svc.Name, StartTime: bk.StartTime}
		go func() { _ = s.sender.SendBookingCreated(context.Background(), msg) }()
	}
}

func (s *BookingService) GetGuestBooking(ctx context.Context, bookingID uuid.UUID, token string) (*booking.Booking, error) {
	bk, err := s.bookings.FindByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if bk.TrackingToken == "" || strings.TrimSpace(token) == "" || bk.TrackingToken != strings.TrimSpace(token) {
		return nil, apperror.New(apperror.Forbidden, "invalid tracking token")
	}
	bk.TrackingToken = ""
	return bk, nil
}

func (s *BookingService) CancelGuestBooking(ctx context.Context, bookingID uuid.UUID, token string) (*booking.Booking, error) {
	bk, err := s.GetGuestBooking(ctx, bookingID, token)
	if err != nil {
		return nil, err
	}
	if err := bk.Cancel(booking.StatusCancelledByCustomer); err != nil {
		return nil, err
	}
	if err := s.bookings.UpdateStatus(ctx, bk.ID, bk.Status); err != nil {
		return nil, err
	}
	return bk, nil
}

func (s *BookingService) CancelBooking(ctx context.Context, actorID uuid.UUID, actorRole user.Role, bookingID uuid.UUID) (*booking.Booking, error) {
	bk, err := s.bookings.FindByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	allowed := actorRole == user.RoleAdmin || (bk.CustomerID != nil && *bk.CustomerID == actorID)
	cancelStatus := booking.StatusCancelledByCustomer
	if !allowed && actorRole == user.RoleBusinessOwner {
		b, err := s.businesses.FindByID(ctx, bk.BusinessID)
		if err != nil {
			return nil, err
		}
		allowed = b.OwnerID == actorID
		if allowed {
			cancelStatus = booking.StatusCancelledByBusiness
		}
	}
	if !allowed && actorRole == user.RoleStaff && bk.StaffID != nil {
		member, err := s.staff.FindByID(ctx, *bk.StaffID)
		if err != nil {
			return nil, err
		}
		allowed = member.UserID != nil && *member.UserID == actorID
		if allowed {
			cancelStatus = booking.StatusCancelledByBusiness
		}
	}
	if !allowed {
		return nil, apperror.New(apperror.Forbidden, "not allowed to cancel this booking")
	}
	if err := bk.Cancel(cancelStatus); err != nil {
		return nil, err
	}
	if err := s.bookings.UpdateStatus(ctx, bk.ID, bk.Status); err != nil {
		return nil, err
	}
	return bk, nil
}

func (s *BookingService) UpdateBusinessBookingStatus(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID, bookingID uuid.UUID, status booking.Status) (*booking.Booking, error) {
	b, err := s.businesses.FindByID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if actorRole != user.RoleAdmin && (actorRole != user.RoleBusinessOwner || b.OwnerID != actorID) {
		return nil, apperror.New(apperror.Forbidden, "not allowed to manage this booking")
	}
	if !status.Valid() || status == booking.StatusCancelledByCustomer || status == booking.StatusPending {
		return nil, apperror.New(apperror.Invalid, "invalid business booking status")
	}
	bk, err := s.bookings.FindByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if bk.BusinessID != businessID {
		return nil, apperror.New(apperror.NotFound, "booking not found")
	}
	if bk.Status == booking.StatusCompleted || bk.Status == booking.StatusCancelledByCustomer || bk.Status == booking.StatusCancelledByBusiness || bk.Status == booking.StatusNoShow {
		return nil, apperror.New(apperror.Invalid, "booking status is final")
	}
	if err := s.bookings.UpdateStatus(ctx, bookingID, status); err != nil {
		return nil, err
	}
	bk.Status = status
	bk.UpdatedAt = time.Now().UTC()
	return bk, nil
}

func (s *BookingService) ListCustomerBookings(ctx context.Context, customerID uuid.UUID, page pagination.Page) ([]booking.Booking, int, error) {
	return s.bookings.List(ctx, booking.ListFilter{CustomerID: &customerID, Pagination: page})
}

func (s *BookingService) ListBusinessBookings(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID, from, to *time.Time, page pagination.Page) ([]booking.Booking, int, error) {
	if actorRole != user.RoleAdmin {
		b, err := s.businesses.FindByID(ctx, businessID)
		if err != nil {
			return nil, 0, err
		}
		if actorRole != user.RoleBusinessOwner || b.OwnerID != actorID {
			return nil, 0, apperror.New(apperror.Forbidden, "not allowed to list these bookings")
		}
	}
	return s.bookings.List(ctx, booking.ListFilter{BusinessID: &businessID, From: from, To: to, Pagination: page})
}

func (s *BookingService) ListStaffBookings(ctx context.Context, actorID uuid.UUID, actorRole user.Role, staffID uuid.UUID, from, to *time.Time, page pagination.Page) ([]booking.Booking, int, error) {
	if actorRole != user.RoleAdmin {
		member, err := s.staff.FindByID(ctx, staffID)
		if err != nil {
			return nil, 0, err
		}
		if actorRole != user.RoleStaff || member.UserID == nil || *member.UserID != actorID {
			return nil, 0, apperror.New(apperror.Forbidden, "not allowed to list these bookings")
		}
	}
	return s.bookings.List(ctx, booking.ListFilter{StaffID: &staffID, From: from, To: to, Pagination: page})
}

type ReviewService struct {
	bookings   booking.Repository
	reviews    review.Repository
	businesses business.Repository
}

type CreateReviewInput struct {
	BookingID uuid.UUID
	Rating    int
	Comment   string
	ImageURLs []string
}

func NewReviewService(bookings booking.Repository, reviews review.Repository, businesses business.Repository) *ReviewService {
	return &ReviewService{bookings: bookings, reviews: reviews, businesses: businesses}
}

func (s *ReviewService) CreateReview(ctx context.Context, customerID uuid.UUID, input CreateReviewInput) (*review.Review, error) {
	bk, err := s.bookings.FindByID(ctx, input.BookingID)
	if err != nil {
		return nil, err
	}
	if _, err := s.reviews.FindByBookingID(ctx, input.BookingID); err == nil {
		return nil, apperror.New(apperror.Conflict, "booking has already been reviewed")
	} else if apperror.KindOf(err) != apperror.NotFound {
		return nil, err
	}
	r, err := review.New(*bk, customerID, input.Rating, input.Comment, input.ImageURLs)
	if err != nil {
		return nil, err
	}
	if err := s.reviews.Create(ctx, r); err != nil {
		return nil, err
	}
	if err := s.businesses.UpdateRatingSummary(ctx, r.BusinessID); err != nil {
		return nil, err
	}
	return r, nil
}

func (s *ReviewService) ListBusinessReviews(ctx context.Context, businessID uuid.UUID, page pagination.Page) ([]review.Review, int, error) {
	status := review.StatusVisible
	return s.reviews.List(ctx, review.ListFilter{BusinessID: &businessID, Status: &status, Pagination: page})
}

type FavoriteService struct {
	businesses business.Repository
	favorites  favorite.Repository
}

func NewFavoriteService(businesses business.Repository, favorites favorite.Repository) *FavoriteService {
	return &FavoriteService{businesses: businesses, favorites: favorites}
}

func (s *FavoriteService) Add(ctx context.Context, userID, businessID uuid.UUID) error {
	if _, err := s.businesses.FindByID(ctx, businessID); err != nil {
		return err
	}
	return s.favorites.Add(ctx, userID, businessID)
}

func (s *FavoriteService) Remove(ctx context.Context, userID, businessID uuid.UUID) error {
	return s.favorites.Remove(ctx, userID, businessID)
}

func (s *FavoriteService) List(ctx context.Context, userID uuid.UUID, page pagination.Page) ([]favorite.Favorite, int, error) {
	return s.favorites.ListByUser(ctx, userID, page)
}

type ReferralService struct {
	businesses business.Repository
	referrals  referral.Repository
}

type CreateReferralInput struct {
	BusinessID      uuid.UUID
	ReceiverName    string
	ReceiverContact string
	Message         string
}

func NewReferralService(businesses business.Repository, referrals referral.Repository) *ReferralService {
	return &ReferralService{businesses: businesses, referrals: referrals}
}

func (s *ReferralService) Create(ctx context.Context, senderID uuid.UUID, input CreateReferralInput) (*referral.Referral, error) {
	if _, err := s.businesses.FindByID(ctx, input.BusinessID); err != nil {
		return nil, err
	}
	code, err := s.uniqueReferralCode(ctx)
	if err != nil {
		return nil, err
	}
	r, err := referral.New(senderID, input.BusinessID, input.ReceiverName, input.ReceiverContact, input.Message, code)
	if err != nil {
		return nil, err
	}
	if err := s.referrals.Create(ctx, r); err != nil {
		return nil, err
	}
	return r, nil
}

func (s *ReferralService) uniqueReferralCode(ctx context.Context) (string, error) {
	const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	for attempts := 0; attempts < 8; attempts++ {
		var b strings.Builder
		for i := 0; i < 10; i++ {
			n, err := rand.Int(rand.Reader, big.NewInt(int64(len(alphabet))))
			if err != nil {
				return "", apperror.Wrap(apperror.Internal, "could not generate referral code", err)
			}
			b.WriteByte(alphabet[n.Int64()])
		}
		code := b.String()
		exists, err := s.referrals.CodeExists(ctx, code)
		if err != nil {
			return "", err
		}
		if !exists {
			return code, nil
		}
	}
	return "", apperror.New(apperror.Conflict, "could not generate a unique referral code")
}

type AdminService struct {
	repos Repositories
}

type NotificationService struct{ repository notification.Repository }

func NewNotificationService(repository notification.Repository) *NotificationService {
	return &NotificationService{repository: repository}
}

func (s *NotificationService) List(ctx context.Context, userID uuid.UUID) ([]notification.Notification, error) {
	if s == nil || s.repository == nil {
		return []notification.Notification{}, nil
	}
	return s.repository.ListByUser(ctx, userID)
}

func (s *NotificationService) MarkRead(ctx context.Context, userID, notificationID uuid.UUID) error {
	if s == nil || s.repository == nil {
		return apperror.New(apperror.Unavailable, "notifications are not configured")
	}
	return s.repository.MarkRead(ctx, notificationID, userID)
}

func NewAdminService(repos Repositories) *AdminService {
	return &AdminService{repos: repos}
}

func (s *AdminService) ListUsers(ctx context.Context, actorRole user.Role, page pagination.Page, role *user.Role) ([]user.User, int, error) {
	if actorRole != user.RoleAdmin {
		return nil, 0, apperror.New(apperror.Forbidden, "admin role required")
	}
	return s.repos.Users.List(ctx, user.ListFilter{Role: role, Pagination: page})
}

func (s *AdminService) ListBusinesses(ctx context.Context, actorRole user.Role, page pagination.Page) ([]business.Business, int, error) {
	if actorRole != user.RoleAdmin {
		return nil, 0, apperror.New(apperror.Forbidden, "admin role required")
	}
	return s.repos.Businesses.ListAdmin(ctx, page)
}

func (s *AdminService) SetBusinessStatus(ctx context.Context, actorRole user.Role, id uuid.UUID, status business.Status) error {
	if actorRole != user.RoleAdmin {
		return apperror.New(apperror.Forbidden, "admin role required")
	}
	if !status.Valid() {
		return apperror.New(apperror.Invalid, "invalid business status")
	}
	return s.repos.Businesses.UpdateStatus(ctx, id, status)
}

func (s *AdminService) ListBookings(ctx context.Context, actorRole user.Role, from, to *time.Time, page pagination.Page) ([]booking.Booking, int, error) {
	if actorRole != user.RoleAdmin {
		return nil, 0, apperror.New(apperror.Forbidden, "admin role required")
	}
	return s.repos.Bookings.List(ctx, booking.ListFilter{From: from, To: to, Pagination: page})
}

func (s *AdminService) ListReviews(ctx context.Context, actorRole user.Role, page pagination.Page) ([]review.Review, int, error) {
	if actorRole != user.RoleAdmin {
		return nil, 0, apperror.New(apperror.Forbidden, "admin role required")
	}
	return s.repos.Reviews.List(ctx, review.ListFilter{Pagination: page})
}

func (s *AdminService) SetReviewStatus(ctx context.Context, actorRole user.Role, id uuid.UUID, status review.Status) error {
	if actorRole != user.RoleAdmin {
		return apperror.New(apperror.Forbidden, "admin role required")
	}
	if status != review.StatusVisible && status != review.StatusHidden {
		return apperror.New(apperror.Invalid, "invalid review status")
	}
	return s.repos.Reviews.UpdateStatus(ctx, id, status)
}
