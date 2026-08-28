// Package billing owns commercial access: what a subscription costs, how it is
// paid for, how long it lasts, and which businesses currently hold one.
//
// Prices, currency, and duration live here and are read from the server's own
// plan records. Nothing a client sends can change what a plan costs.
package billing

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// CurrencyIRR is the only currency the plans are priced in today. It is stored
// per plan so a second currency does not need a schema change.
const CurrencyIRR = "IRR"

// Plan is a purchasable subscription term. Its price and duration are server
// owned: checkout copies them onto the payment rather than trusting the client.
type Plan struct {
	ID          uuid.UUID `json:"id"`
	Code        string    `json:"code"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	PriceRials  int64     `json:"price_rials"`
	Currency    string    `json:"currency"`
	// DurationDays is how much access a successful payment buys.
	DurationDays int       `json:"duration_days"`
	Active       bool      `json:"active"`
	SortOrder    int       `json:"sort_order"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// Duration is the plan term as a duration.
func (p Plan) Duration() time.Duration {
	return time.Duration(p.DurationDays) * 24 * time.Hour
}

// NormalizeCode puts a plan or promo code into the single stored form.
func NormalizeCode(raw string) string {
	return strings.ToUpper(strings.TrimSpace(raw))
}

// ErrPlanNotAvailable is what a client sees when it names a plan that is not on
// sale, whether it never existed or was retired.
func ErrPlanNotAvailable() error {
	return apperror.NewDetailed(apperror.NotFound, "PLAN_NOT_AVAILABLE", "this plan is not available", nil)
}

type PlanRepository interface {
	List(ctx context.Context, activeOnly bool) ([]Plan, error)
	FindByID(ctx context.Context, id uuid.UUID) (*Plan, error)
	FindByCode(ctx context.Context, code string) (*Plan, error)
}
