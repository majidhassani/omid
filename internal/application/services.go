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
	"github.com/majid/omid-booking/internal/domain/favorite"
	"github.com/majid/omid-booking/internal/domain/file"
	"github.com/majid/omid-booking/internal/domain/notification"
	"github.com/majid/omid-booking/internal/domain/otp"
	"github.com/majid/omid-booking/internal/domain/referral"
	"github.com/majid/omid-booking/internal/domain/review"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/session"
	"github.com/majid/omid-booking/internal/domain/sms"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type Services struct {
	Auth         *AuthService
	Business     *BusinessService
	Availability *AvailabilityService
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
	Files         file.Repository
	Sessions      session.Repository
	SMS           sms.Repository
}

// Options carries the runtime policy the services need but should not read
// from the environment themselves.
type Options struct {
	AccessTokenTTL  time.Duration
	RefreshTokenTTL time.Duration
	// ExposeOTPCode returns the generated code in the request response. It must
	// stay false outside development.
	ExposeOTPCode bool
	// OTPCodeLength is the number of digits in a generated code.
	OTPCodeLength int
	OTPTTL        time.Duration
}

func (o Options) withDefaults() Options {
	if o.RefreshTokenTTL <= 0 {
		o.RefreshTokenTTL = 30 * 24 * time.Hour
	}
	if o.OTPCodeLength < 4 {
		o.OTPCodeLength = 5
	}
	if o.OTPTTL <= 0 {
		o.OTPTTL = 5 * time.Minute
	}
	return o
}

func NewServices(repos Repositories, hasher auth.PasswordHasher, issuer auth.TokenIssuer, notifier *Notifier, options Options) Services {
	options = options.withDefaults()
	availabilitySvc := NewAvailabilityService(repos.Businesses, repos.Services, repos.Staff, repos.Bookings)
	businessSvc := NewBusinessService(repos.Businesses, repos.Services, repos.Staff, repos.Files, availabilitySvc)
	bookingSvc := NewBookingService(repos.Businesses, repos.Services, repos.Staff, repos.Bookings, BookingDependencies{
		Users: repos.Users, Availability: availabilitySvc, Notifier: notifier,
	})
	return Services{
		Auth:         NewAuthService(repos.Users, repos.OTPs, repos.Sessions, hasher, issuer, notifier, options),
		Business:     businessSvc,
		Availability: availabilitySvc,
		Booking:      bookingSvc,
		Review:       NewReviewService(repos.Bookings, repos.Reviews, repos.Businesses),
		Favorite:     NewFavoriteService(repos.Businesses, repos.Favorites),
		Referral:     NewReferralService(repos.Businesses, repos.Referrals),
		Notification: NewNotificationService(repos.Notifications),
		Admin:        NewAdminService(repos),
	}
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
