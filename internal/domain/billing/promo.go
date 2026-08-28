package billing

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// Stable codes for promo redemption.
const (
	CodePromoNotFound = "PROMO_NOT_FOUND"
	CodePromoExpired  = "PROMO_EXPIRED"
	CodePromoUsedUp   = "PROMO_USAGE_EXCEEDED"
	CodePromoAlready  = "PROMO_ALREADY_REDEEMED"
)

// PromoCode grants a term of access without a payment. Every limit it carries
// is checked at redemption and backed by a database constraint, so a race
// cannot spend the same allowance twice.
type PromoCode struct {
	ID     uuid.UUID  `json:"id"`
	Code   string     `json:"code"`
	PlanID *uuid.UUID `json:"plan_id,omitempty"`
	// DurationDays overrides the plan term when set, which is how a code can
	// grant a period no plan sells.
	DurationDays *int `json:"duration_days,omitempty"`
	// MaxRedemptions caps the code overall. A nil value means unlimited.
	MaxRedemptions *int       `json:"max_redemptions,omitempty"`
	MaxPerUser     int        `json:"max_per_user"`
	MaxPerBusiness int        `json:"max_per_business"`
	RedeemedCount  int        `json:"redeemed_count"`
	StartsAt       *time.Time `json:"starts_at,omitempty"`
	ExpiresAt      *time.Time `json:"expires_at,omitempty"`
	Active         bool       `json:"active"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// Redeemable checks everything about the code itself: whether it is on, in its
// window, and still has allowance left. Per-user and per-business limits are
// checked against stored redemptions instead, because only the database can
// answer them without a race.
func (p PromoCode) Redeemable(now time.Time) error {
	if !p.Active {
		return apperror.NewDetailed(apperror.Forbidden, CodePromoExpired, "this code is no longer active", nil)
	}
	if p.StartsAt != nil && now.Before(*p.StartsAt) {
		return apperror.NewDetailed(apperror.Forbidden, CodePromoExpired, "this code is not active yet", nil)
	}
	if p.ExpiresAt != nil && !now.Before(*p.ExpiresAt) {
		return apperror.NewDetailed(apperror.Forbidden, CodePromoExpired, "this code has expired", nil)
	}
	if p.MaxRedemptions != nil && p.RedeemedCount >= *p.MaxRedemptions {
		return apperror.NewDetailed(apperror.Forbidden, CodePromoUsedUp, "this code has been fully redeemed", nil)
	}
	return nil
}

// Redemption records that one business, on behalf of one user, spent a code.
type Redemption struct {
	ID             uuid.UUID  `json:"id"`
	PromoCodeID    uuid.UUID  `json:"promo_code_id"`
	BusinessID     uuid.UUID  `json:"business_id"`
	UserID         uuid.UUID  `json:"user_id"`
	SubscriptionID *uuid.UUID `json:"subscription_id,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
}

// RedeemResult is what the redeeming client gets back.
type RedeemResult struct {
	Code         string        `json:"code"`
	Subscription *Subscription `json:"subscription"`
}

type PromoRepository interface {
	FindByCode(ctx context.Context, code string) (*PromoCode, error)
	// Redeem claims one use of the code and stores the subscription it granted,
	// in a single transaction. It refuses when a limit is already spent, so two
	// concurrent redemptions cannot both succeed.
	Redeem(ctx context.Context, code PromoCode, redemption *Redemption, subscription *Subscription) error
	CountRedemptionsByUser(ctx context.Context, promoCodeID, userID uuid.UUID) (int, error)
	CountRedemptionsByBusiness(ctx context.Context, promoCodeID, businessID uuid.UUID) (int, error)
}
