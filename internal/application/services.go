package application

import (
	"context"
	"crypto/rand"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/auth"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/favorite"
	"github.com/majid/omid-booking/internal/domain/referral"
	"github.com/majid/omid-booking/internal/domain/review"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type Services struct {
	Auth     *AuthService
	Business *BusinessService
	Booking  *BookingService
	Review   *ReviewService
	Favorite *FavoriteService
	Referral *ReferralService
	Admin    *AdminService
}

type Repositories struct {
	Users      user.Repository
	Businesses business.Repository
	Services   service.Repository
	Staff      staff.Repository
	Bookings   booking.Repository
	Reviews    review.Repository
	Favorites  favorite.Repository
	Referrals  referral.Repository
}

func NewServices(repos Repositories, hasher auth.PasswordHasher, issuer auth.TokenIssuer) Services {
	businessSvc := NewBusinessService(repos.Businesses, repos.Services, repos.Staff, repos.Bookings)
	bookingSvc := NewBookingService(repos.Businesses, repos.Services, repos.Staff, repos.Bookings)
	return Services{
		Auth:     NewAuthService(repos.Users, hasher, issuer),
		Business: businessSvc,
		Booking:  bookingSvc,
		Review:   NewReviewService(repos.Bookings, repos.Reviews, repos.Businesses),
		Favorite: NewFavoriteService(repos.Businesses, repos.Favorites),
		Referral: NewReferralService(repos.Businesses, repos.Referrals),
		Admin:    NewAdminService(repos),
	}
}

type AuthService struct {
	users  user.Repository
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

func NewAuthService(users user.Repository, hasher auth.PasswordHasher, issuer auth.TokenIssuer) *AuthService {
	return &AuthService{users: users, hasher: hasher, issuer: issuer}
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
	OwnerID          *uuid.UUID
	Name             string
	Description      string
	Category         string
	Address          string
	Latitude         float64
	Longitude        float64
	Phone            string
	CoverImageURL    string
	GalleryImageURLs []string
	WorkingHours     []common.WorkingPeriod
	Status           business.Status
}

type UpdateBusinessInput struct {
	Name             *string
	Description      *string
	Category         *string
	Address          *string
	Latitude         *float64
	Longitude        *float64
	Phone            *string
	CoverImageURL    *string
	GalleryImageURLs []string
	WorkingHours     []common.WorkingPeriod
	Status           *business.Status
}

type CreateServiceInput struct {
	Name            string
	Description     string
	DurationMinutes int
	PriceCents      int64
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
	b.CoverImageURL = strings.TrimSpace(input.CoverImageURL)
	if input.GalleryImageURLs != nil {
		b.GalleryImageURLs = input.GalleryImageURLs
	}
	if len(input.WorkingHours) > 0 {
		b.WorkingHours = input.WorkingHours
	}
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
	if input.GalleryImageURLs != nil {
		b.GalleryImageURLs = input.GalleryImageURLs
	}
	if input.WorkingHours != nil {
		b.WorkingHours = input.WorkingHours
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
	svc, err := service.New(businessID, input.Name, input.Description, input.DurationMinutes, input.PriceCents)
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

func (s *BusinessService) ListServices(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]service.Service, error) {
	return s.services.ListByBusiness(ctx, businessID, activeOnly)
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
	if len(staffCandidates) == 0 {
		open, closeAt, err := common.BoundsForDate(b.WorkingHours, date, time.UTC)
		if err != nil {
			return slots, nil
		}
		for _, slot := range generateSlots(open, closeAt, svc.DurationMinutes, nil, nil) {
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
		open, closeAt, err := common.BoundsForDate(member.WorkingHours, date, time.UTC)
		if err != nil {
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
	businesses business.Repository
	services   service.Repository
	staff      staff.Repository
	bookings   booking.Repository
}

type CreateBookingInput struct {
	BusinessID uuid.UUID
	ServiceID  uuid.UUID
	StaffID    *uuid.UUID
	StartTime  time.Time
	Notes      string
}

func NewBookingService(businesses business.Repository, services service.Repository, staff staff.Repository, bookings booking.Repository) *BookingService {
	return &BookingService{businesses: businesses, services: services, staff: staff, bookings: bookings}
}

func (s *BookingService) CreateBooking(ctx context.Context, customerID uuid.UUID, input CreateBookingInput) (*booking.Booking, error) {
	b, err := s.businesses.FindByID(ctx, input.BusinessID)
	if err != nil {
		return nil, err
	}
	if b.Status != business.StatusActive {
		return nil, apperror.New(apperror.Invalid, "business is not active")
	}
	svc, err := s.services.FindByID(ctx, input.ServiceID)
	if err != nil {
		return nil, err
	}
	if svc.BusinessID != input.BusinessID || !svc.Active {
		return nil, apperror.New(apperror.Invalid, "service is not available for this business")
	}
	workingHours := b.WorkingHours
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
	}
	newBooking, err := booking.New(customerID, input.BusinessID, input.ServiceID, input.StaffID, input.StartTime, svc.DurationMinutes, input.Notes)
	if err != nil {
		return nil, err
	}
	open, closeAt, err := common.BoundsForDate(workingHours, newBooking.StartTime, time.UTC)
	if err != nil {
		return nil, err
	}
	if newBooking.StartTime.Before(open) || newBooking.EndTime.After(closeAt) {
		return nil, apperror.New(apperror.Invalid, "booking time is outside working hours")
	}
	if input.StaffID != nil {
		conflict, err := s.bookings.HasStaffConflict(ctx, *input.StaffID, newBooking.StartTime, newBooking.EndTime, nil)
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
	return newBooking, nil
}

func (s *BookingService) CancelBooking(ctx context.Context, actorID uuid.UUID, actorRole user.Role, bookingID uuid.UUID) (*booking.Booking, error) {
	bk, err := s.bookings.FindByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	allowed := actorRole == user.RoleAdmin || bk.CustomerID == actorID
	if !allowed && actorRole == user.RoleBusinessOwner {
		b, err := s.businesses.FindByID(ctx, bk.BusinessID)
		if err != nil {
			return nil, err
		}
		allowed = b.OwnerID == actorID
	}
	if !allowed && actorRole == user.RoleStaff && bk.StaffID != nil {
		member, err := s.staff.FindByID(ctx, *bk.StaffID)
		if err != nil {
			return nil, err
		}
		allowed = member.UserID != nil && *member.UserID == actorID
	}
	if !allowed {
		return nil, apperror.New(apperror.Forbidden, "not allowed to cancel this booking")
	}
	if err := bk.Cancel(); err != nil {
		return nil, err
	}
	if err := s.bookings.UpdateStatus(ctx, bk.ID, bk.Status); err != nil {
		return nil, err
	}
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
