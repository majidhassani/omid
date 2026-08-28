package billing

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// SubscriptionStatus is the lifecycle of one purchased or granted term.
type SubscriptionStatus string

const (
	SubscriptionActive    SubscriptionStatus = "ACTIVE"
	SubscriptionExpired   SubscriptionStatus = "EXPIRED"
	SubscriptionCancelled SubscriptionStatus = "CANCELLED"
)

// Source records how a business came by its access, which is what the finance
// and support views need in order to explain a subscription.
type Source string

const (
	SourcePayment Source = "payment"
	SourcePromo   Source = "promo"
	SourceAdmin   Source = "admin"
)

func (s Source) Valid() bool {
	return s == SourcePayment || s == SourcePromo || s == SourceAdmin
}

// CodeSubscriptionRequired is the stable code publishing and public booking
// return when a business has no commercial access.
const CodeSubscriptionRequired = "SUBSCRIPTION_REQUIRED"

// Subscription is one term of commercial access for a business.
type Subscription struct {
	ID          uuid.UUID          `json:"id"`
	BusinessID  uuid.UUID          `json:"business_id"`
	PlanID      *uuid.UUID         `json:"plan_id,omitempty"`
	PlanCode    string             `json:"plan_code,omitempty"`
	Status      SubscriptionStatus `json:"status"`
	Source      Source             `json:"source"`
	PaymentID   *uuid.UUID         `json:"payment_id,omitempty"`
	PromoCodeID *uuid.UUID         `json:"promo_code_id,omitempty"`
	// GrantedBy names the admin behind an admin-sourced subscription.
	GrantedBy *uuid.UUID `json:"granted_by,omitempty"`
	StartsAt  time.Time  `json:"starts_at"`
	EndsAt    time.Time  `json:"ends_at"`
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

// Active reports whether the subscription covers the given instant.
func (s Subscription) Active(now time.Time) bool {
	return s.Status == SubscriptionActive && !now.Before(s.StartsAt) && now.Before(s.EndsAt)
}

// NewSubscription builds a term that starts now, or extends the end of a term
// the business already holds so a renewal never throws away paid-for days.
func NewSubscription(businessID uuid.UUID, source Source, now time.Time, duration time.Duration, currentEnd *time.Time) (*Subscription, error) {
	if businessID == uuid.Nil {
		return nil, apperror.New(apperror.Invalid, "business id is required")
	}
	if !source.Valid() {
		return nil, apperror.NewField("source", "source must be payment, promo, or admin")
	}
	if duration <= 0 {
		return nil, apperror.New(apperror.Invalid, "subscription duration must be positive")
	}
	now = now.UTC()
	startsAt := now
	if currentEnd != nil && currentEnd.After(now) {
		startsAt = currentEnd.UTC()
	}
	return &Subscription{
		ID:         uuid.New(),
		BusinessID: businessID,
		Status:     SubscriptionActive,
		Source:     source,
		StartsAt:   startsAt,
		EndsAt:     startsAt.Add(duration),
		CreatedAt:  now,
		UpdatedAt:  now,
	}, nil
}

// Entitlement is the answer the publish and public booking paths need.
type Entitlement struct {
	Active bool `json:"active"`
	// ExpiresAt is the end of the covering term, or null when there is none.
	ExpiresAt    *time.Time    `json:"expires_at"`
	Subscription *Subscription `json:"subscription"`
}

// ErrSubscriptionRequired is returned wherever commercial access is missing.
func ErrSubscriptionRequired() error {
	return apperror.NewDetailed(apperror.Forbidden, CodeSubscriptionRequired,
		"an active subscription is required for this business", nil)
}

type SubscriptionRepository interface {
	// Create stores a new term. A payment can only ever back one subscription,
	// which the unique index on payment_id enforces.
	Create(ctx context.Context, subscription *Subscription) error
	FindByID(ctx context.Context, id uuid.UUID) (*Subscription, error)
	// FindActive returns the term covering now, or a NotFound error.
	FindActive(ctx context.Context, businessID uuid.UUID, now time.Time) (*Subscription, error)
	// FindLatestEnd returns the furthest end date the business already holds,
	// so a renewal stacks on top instead of overwriting it.
	FindLatestEnd(ctx context.Context, businessID uuid.UUID, now time.Time) (*time.Time, error)
	FindByPaymentID(ctx context.Context, paymentID uuid.UUID) (*Subscription, error)
	ListByBusiness(ctx context.Context, businessID uuid.UUID) ([]Subscription, error)
	// ExpireDue closes terms whose end has passed and reports how many changed.
	ExpireDue(ctx context.Context, now time.Time) (int, error)
}
