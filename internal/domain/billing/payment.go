package billing

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// PaymentStatus is the lifecycle of one checkout attempt.
type PaymentStatus string

const (
	PaymentPending   PaymentStatus = "PENDING"
	PaymentSucceeded PaymentStatus = "SUCCEEDED"
	PaymentFailed    PaymentStatus = "FAILED"
	PaymentCancelled PaymentStatus = "CANCELLED"
)

func (s PaymentStatus) Valid() bool {
	switch s {
	case PaymentPending, PaymentSucceeded, PaymentFailed, PaymentCancelled:
		return true
	default:
		return false
	}
}

// Final reports whether the payment can still change state.
func (s PaymentStatus) Final() bool {
	return s == PaymentSucceeded || s == PaymentFailed || s == PaymentCancelled
}

// Payment is one attempt to buy a plan for a business. Amount, currency, and
// the plan term are copied from the plan record at checkout, so a later price
// change never rewrites what was charged.
type Payment struct {
	ID         uuid.UUID     `json:"id"`
	BusinessID uuid.UUID     `json:"business_id"`
	UserID     uuid.UUID     `json:"user_id"`
	PlanID     uuid.UUID     `json:"plan_id"`
	PlanCode   string        `json:"plan_code,omitempty"`
	AmountRial int64         `json:"amount_rials"`
	Currency   string        `json:"currency"`
	Status     PaymentStatus `json:"status"`
	Provider   string        `json:"provider"`
	// ProviderReference is the gateway's handle for the started checkout, which
	// is what a callback names. It is unique per provider.
	ProviderReference string `json:"provider_reference,omitempty"`
	// ProviderPaymentID is the settled transaction id the gateway reports once
	// the money moved, which is what a refund or a dispute is quoted by.
	ProviderPaymentID string     `json:"provider_payment_id,omitempty"`
	RedirectURL       string     `json:"redirect_url,omitempty"`
	FailureReason     string     `json:"failure_reason,omitempty"`
	IdempotencyKey    string     `json:"-"`
	PaidAt            *time.Time `json:"paid_at,omitempty"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// NewPayment starts a checkout for one plan. Nothing about the amount comes
// from the caller.
func NewPayment(businessID, userID uuid.UUID, plan Plan, provider, idempotencyKey string, now time.Time) (*Payment, error) {
	if businessID == uuid.Nil || userID == uuid.Nil {
		return nil, apperror.New(apperror.Invalid, "business and user ids are required")
	}
	if !plan.Active {
		return nil, ErrPlanNotAvailable()
	}
	now = now.UTC()
	return &Payment{
		ID:             uuid.New(),
		BusinessID:     businessID,
		UserID:         userID,
		PlanID:         plan.ID,
		PlanCode:       plan.Code,
		AmountRial:     plan.PriceRials,
		Currency:       plan.Currency,
		Status:         PaymentPending,
		Provider:       strings.TrimSpace(provider),
		IdempotencyKey: strings.TrimSpace(idempotencyKey),
		CreatedAt:      now,
		UpdatedAt:      now,
	}, nil
}

// CheckoutSession is what a gateway hands back when a checkout starts.
type CheckoutSession struct {
	// Reference is the gateway's handle for this checkout. A callback names it,
	// so it has to be stored before the customer is redirected.
	Reference string
	// RedirectURL is where the customer completes the payment.
	RedirectURL string
}

// GatewayCallback is a verified provider notification about one checkout.
type GatewayCallback struct {
	Reference string
	// PaymentID is the gateway's settled transaction id, present on success.
	PaymentID string
	Succeeded bool
	Reason    string
	// Amount, when the gateway reports it, is checked against what was charged
	// so a tampered callback cannot buy a plan cheaply.
	Amount *int64
}

// Gateway is the seam a payment provider plugs into.
type Gateway interface {
	Name() string
	// StartCheckout registers the payment with the provider and returns where
	// to send the customer.
	StartCheckout(ctx context.Context, payment Payment, callbackURL string) (CheckoutSession, error)
	// VerifyCallback authenticates a provider notification and reads it. It
	// must reject anything it cannot prove came from the provider, and it is
	// the only place a shared secret or signature is checked.
	VerifyCallback(ctx context.Context, body []byte, form url.Values, headers map[string]string) (GatewayCallback, error)
}

// Stable codes for the payment endpoints.
const (
	CodePaymentNotConfigured = "PAYMENT_NOT_CONFIGURED"
	CodeWebhookUnverified    = "PAYMENT_WEBHOOK_INVALID"
	CodeAmountMismatch       = "PAYMENT_AMOUNT_MISMATCH"
)

type PaymentRepository interface {
	Create(ctx context.Context, payment *Payment) error
	FindByID(ctx context.Context, id uuid.UUID) (*Payment, error)
	FindByIdempotencyKey(ctx context.Context, businessID uuid.UUID, key string) (*Payment, error)
	FindByProviderReference(ctx context.Context, provider, reference string) (*Payment, error)
	// SetCheckoutSession records where the customer was sent and under which
	// gateway reference, before any redirect happens.
	SetCheckoutSession(ctx context.Context, id uuid.UUID, session CheckoutSession) error
	// MarkSucceeded moves a pending payment to succeeded exactly once. It
	// reports false when the payment was already final, which is what makes a
	// replayed gateway callback harmless.
	MarkSucceeded(ctx context.Context, id uuid.UUID, providerPaymentID string, at time.Time) (bool, error)
	MarkFailed(ctx context.Context, id uuid.UUID, status PaymentStatus, reason string, at time.Time) (bool, error)
	ListByBusiness(ctx context.Context, businessID uuid.UUID) ([]Payment, error)
}
