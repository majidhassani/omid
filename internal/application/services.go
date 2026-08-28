package application

import (
	"context"
	"crypto/rand"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/domain/auth"
	"github.com/majid/omid-booking/internal/domain/billing"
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
	"github.com/majid/omid-booking/internal/domain/stats"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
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
	SMS          *SMSService
	Subscription *SubscriptionService
	Payment      *PaymentService
	Audit        *AuditService
	Stats        *StatsService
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
	Plans         billing.PlanRepository
	Payments      billing.PaymentRepository
	Subscriptions billing.SubscriptionRepository
	Promos        billing.PromoRepository
	AuditEvents   audit.Repository
	Stats         stats.Repository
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
	// SMS carries the outbound messaging policy: which vendor is configured
	// and how its delivery callbacks are authenticated.
	SMS SMSOptions
	// Billing carries the commercial policy: which payment gateway is
	// configured and where it returns the customer.
	Billing BillingOptions
	// PreviewSecret signs the short-lived links that show an unpublished page.
	PreviewSecret string
	// PublicBaseURL is used to build ready-made preview links.
	PublicBaseURL string
	// Now pins the time source for every service. It is left unset in
	// production, where the wall clock is what every policy is measured
	// against; tests set it so behaviour never depends on the current date.
	Now clock.Clock
}

// BillingOptions configures the payment side of commercial access.
type BillingOptions struct {
	Gateway billing.Gateway
	// CallbackURL is where the gateway returns the customer. It is server
	// owned, so a client can never redirect a payment somewhere else.
	CallbackURL string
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
	o.Now = o.Now.Or(clock.System)
	return o
}

func NewServices(repos Repositories, hasher auth.PasswordHasher, issuer auth.TokenIssuer, notifier *Notifier, options Options) Services {
	options = options.withDefaults()
	availabilitySvc := NewAvailabilityService(repos.Businesses, repos.Services, repos.Staff, repos.Bookings)
	availabilitySvc.now = options.Now
	smsOptions := options.SMS
	smsOptions.Now = smsOptions.Now.Or(options.Now)
	auditSvc := NewAuditService(repos.AuditEvents, options.Now)
	subscriptionSvc := NewSubscriptionService(repos.Plans, repos.Subscriptions, repos.Promos,
		repos.Businesses, auditSvc, options.Now)
	paymentSvc := NewPaymentService(repos.Payments, PaymentDependencies{
		Plans: repos.Plans, Businesses: repos.Businesses, Subscriptions: subscriptionSvc,
		Gateway: options.Billing.Gateway, CallbackURL: options.Billing.CallbackURL,
		Audit: auditSvc, Now: options.Now,
	})
	reviewSvc := NewReviewService(repos.Bookings, repos.Reviews, repos.Businesses)
	reviewSvc.now = options.Now
	referralSvc := NewReferralService(repos.Businesses, repos.Referrals)
	referralSvc.now = options.Now
	availabilitySvc.audit = auditSvc
	businessSvc := NewBusinessService(repos.Businesses, repos.Services, repos.Staff, repos.Files, availabilitySvc)
	businessSvc.now = options.Now
	businessSvc.audit = auditSvc
	// Publishing and the public page are paid features, so the gate is wired
	// here rather than left to each caller.
	businessSvc.entitlements = subscriptionSvc
	businessSvc.preview = NewPreviewSigner(options.PreviewSecret, options.PublicBaseURL, options.Now)
	bookingSvc := NewBookingService(repos.Businesses, repos.Services, repos.Staff, repos.Bookings, BookingDependencies{
		Users: repos.Users, Availability: availabilitySvc, Notifier: notifier,
		Entitlements: subscriptionSvc, Audit: auditSvc, Now: options.Now,
	})

	return Services{
		Auth:         NewAuthService(repos.Users, repos.OTPs, repos.Sessions, hasher, issuer, notifier, options),
		Business:     businessSvc,
		Availability: availabilitySvc,
		Booking:      bookingSvc,
		Review:       reviewSvc,
		Favorite:     NewFavoriteService(repos.Businesses, repos.Favorites),
		Referral:     referralSvc,
		Notification: NewNotificationService(repos.Notifications),
		Admin:        NewAdminService(repos, auditSvc),
		SMS:          NewSMSService(repos.SMS, smsOptions),
		Subscription: subscriptionSvc,
		Payment:      paymentSvc,
		Audit:        auditSvc,
		Stats:        NewStatsService(repos.Stats, repos.Businesses, options.Now),
	}
}

type ReviewService struct {
	bookings   booking.Repository
	reviews    review.Repository
	businesses business.Repository
	now        clock.Clock
}

type CreateReviewInput struct {
	BookingID uuid.UUID
	Rating    int
	Comment   string
	ImageURLs []string
}

func NewReviewService(bookings booking.Repository, reviews review.Repository, businesses business.Repository) *ReviewService {
	return &ReviewService{bookings: bookings, reviews: reviews, businesses: businesses, now: clock.System}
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
	r, err := review.New(*bk, customerID, input.Rating, input.Comment, input.ImageURLs, s.now.UTC())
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
	now        clock.Clock
}

type CreateReferralInput struct {
	BusinessID      uuid.UUID
	ReceiverName    string
	ReceiverContact string
	Message         string
}

func NewReferralService(businesses business.Repository, referrals referral.Repository) *ReferralService {
	return &ReferralService{businesses: businesses, referrals: referrals, now: clock.System}
}

func (s *ReferralService) Create(ctx context.Context, senderID uuid.UUID, input CreateReferralInput) (*referral.Referral, error) {
	if _, err := s.businesses.FindByID(ctx, input.BusinessID); err != nil {
		return nil, err
	}
	code, err := s.uniqueReferralCode(ctx)
	if err != nil {
		return nil, err
	}
	r, err := referral.New(senderID, input.BusinessID, input.ReceiverName, input.ReceiverContact, input.Message, code, s.now.UTC())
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

// AdminService serves the superadmin console. Every listing it exposes takes
// the same search, filter, sort, and pagination shape, so one frontend table
// component can drive all of them.
type AdminService struct {
	repos Repositories
	audit *AuditService
}

func NewAdminService(repos Repositories, auditSvc *AuditService) *AdminService {
	return &AdminService{repos: repos, audit: auditSvc}
}

func (s *AdminService) ListUsers(ctx context.Context, actorRole user.Role, filter user.ListFilter) ([]user.User, int, error) {
	if actorRole != user.RoleAdmin {
		return nil, 0, apperror.New(apperror.Forbidden, "admin role required")
	}
	return s.repos.Users.List(ctx, filter)
}

func (s *AdminService) ListBusinesses(ctx context.Context, actorRole user.Role, filter business.AdminFilter) ([]business.Business, int, error) {
	if actorRole != user.RoleAdmin {
		return nil, 0, apperror.New(apperror.Forbidden, "admin role required")
	}
	return s.repos.Businesses.ListAdmin(ctx, filter)
}

func (s *AdminService) SetBusinessStatus(ctx context.Context, actor Actor, actorRole user.Role, id uuid.UUID, status business.Status) error {
	if actorRole != user.RoleAdmin {
		return apperror.New(apperror.Forbidden, "admin role required")
	}
	if !status.Valid() {
		return apperror.New(apperror.Invalid, "invalid business status")
	}
	if err := s.repos.Businesses.UpdateStatus(ctx, id, status); err != nil {
		return err
	}
	s.audit.Record(ctx, actor, audit.ActionBusinessStatusSet, audit.EntityBusiness,
		&id, &id, map[string]any{"status": string(status)})
	return nil
}

func (s *AdminService) ListBookings(ctx context.Context, actorRole user.Role, filter booking.ListFilter) ([]booking.Booking, int, error) {
	if actorRole != user.RoleAdmin {
		return nil, 0, apperror.New(apperror.Forbidden, "admin role required")
	}
	return s.repos.Bookings.List(ctx, filter)
}

func (s *AdminService) ListReviews(ctx context.Context, actorRole user.Role, filter review.ListFilter) ([]review.Review, int, error) {
	if actorRole != user.RoleAdmin {
		return nil, 0, apperror.New(apperror.Forbidden, "admin role required")
	}
	return s.repos.Reviews.List(ctx, filter)
}

func (s *AdminService) SetReviewStatus(ctx context.Context, actor Actor, actorRole user.Role, id uuid.UUID, status review.Status) error {
	if actorRole != user.RoleAdmin {
		return apperror.New(apperror.Forbidden, "admin role required")
	}
	if status != review.StatusVisible && status != review.StatusHidden {
		return apperror.New(apperror.Invalid, "invalid review status")
	}
	if err := s.repos.Reviews.UpdateStatus(ctx, id, status); err != nil {
		return err
	}
	s.audit.Record(ctx, actor, audit.ActionReviewStatusSet, audit.EntityReview,
		&id, nil, map[string]any{"status": string(status)})
	return nil
}
