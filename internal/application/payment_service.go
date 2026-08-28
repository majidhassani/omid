package application

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/domain/billing"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
)

// PaymentService starts checkouts and turns settled payments into
// subscriptions. The gateway is a port, so the vendor never leaks past here.
type PaymentService struct {
	payments      billing.PaymentRepository
	plans         billing.PlanRepository
	businesses    business.Repository
	subscriptions *SubscriptionService
	gateway       billing.Gateway
	// callbackURL is where the gateway returns the customer. It is server
	// owned so a client cannot redirect a payment somewhere else.
	callbackURL string
	audit       *AuditService
	now         clock.Clock
}

type PaymentDependencies struct {
	Plans         billing.PlanRepository
	Businesses    business.Repository
	Subscriptions *SubscriptionService
	Gateway       billing.Gateway
	CallbackURL   string
	Audit         *AuditService
	Now           clock.Clock
}

func NewPaymentService(payments billing.PaymentRepository, dependencies PaymentDependencies) *PaymentService {
	return &PaymentService{
		payments:      payments,
		plans:         dependencies.Plans,
		businesses:    dependencies.Businesses,
		subscriptions: dependencies.Subscriptions,
		gateway:       dependencies.Gateway,
		callbackURL:   strings.TrimSpace(dependencies.CallbackURL),
		audit:         dependencies.Audit,
		now:           dependencies.Now.Or(clock.System),
	}
}

// CheckoutInput names what to buy. The price is never part of it.
type CheckoutInput struct {
	BusinessID uuid.UUID
	// PlanCode or PlanID identifies the plan; the code is what a client
	// normally sends.
	PlanCode       string
	PlanID         *uuid.UUID
	IdempotencyKey string
}

// CheckoutResult is what the client needs in order to send the customer on.
type CheckoutResult struct {
	Payment *billing.Payment `json:"payment"`
	// RedirectURL is where the customer completes the payment.
	RedirectURL string `json:"redirect_url"`
	// Replayed reports that this key had already started a checkout, so the
	// original attempt is being returned rather than a second one created.
	Replayed bool `json:"replayed"`
}

// StartCheckout registers a payment for a plan and returns where to send the
// customer. Amount, currency, and term are read from the server's own plan
// record, so a client cannot buy a year for the price of a month.
func (s *PaymentService) StartCheckout(ctx context.Context, actor Actor, actorRole user.Role, input CheckoutInput) (*CheckoutResult, error) {
	if s == nil || s.payments == nil {
		return nil, apperror.New(apperror.Unavailable, "payments are not configured")
	}
	if s.gateway == nil {
		return nil, apperror.NewDetailed(apperror.Unavailable, billing.CodePaymentNotConfigured,
			"no payment gateway is configured", nil)
	}
	if actor.ID == nil {
		return nil, apperror.New(apperror.Unauthenticated, "authentication required")
	}
	if _, err := s.requireManager(ctx, *actor.ID, actorRole, input.BusinessID); err != nil {
		return nil, err
	}

	key := strings.TrimSpace(input.IdempotencyKey)
	if key == "" {
		return nil, apperror.NewField("Idempotency-Key", "Idempotency-Key header is required")
	}
	// A repeated request returns the checkout it already started rather than
	// charging the customer twice.
	if existing, err := s.payments.FindByIdempotencyKey(ctx, input.BusinessID, key); err == nil {
		return &CheckoutResult{Payment: existing, RedirectURL: existing.RedirectURL, Replayed: true}, nil
	} else if apperror.KindOf(err) != apperror.NotFound {
		return nil, err
	}

	plan, err := s.resolvePlan(ctx, input)
	if err != nil {
		return nil, err
	}
	payment, err := billing.NewPayment(input.BusinessID, *actor.ID, *plan, s.gateway.Name(), key, s.now.UTC())
	if err != nil {
		return nil, err
	}
	if err := s.payments.Create(ctx, payment); err != nil {
		return nil, err
	}

	session, err := s.gateway.StartCheckout(ctx, *payment, s.callbackURL)
	if err != nil {
		// The payment row stays, marked failed, so the attempt is visible
		// rather than a silent gap in the ledger.
		_, _ = s.payments.MarkFailed(ctx, payment.ID, billing.PaymentFailed, err.Error(), s.now.UTC())
		return nil, apperror.Wrap(apperror.Unavailable, "the payment gateway could not start this checkout", err)
	}
	if err := s.payments.SetCheckoutSession(ctx, payment.ID, session); err != nil {
		return nil, err
	}
	payment.ProviderReference = session.Reference
	payment.RedirectURL = session.RedirectURL
	payment.PlanCode = plan.Code

	s.audit.Record(ctx, actor, audit.ActionPaymentStarted, audit.EntityPayment,
		&payment.ID, &input.BusinessID, map[string]any{
			"plan_code":    plan.Code,
			"amount_rials": payment.AmountRial,
			"currency":     payment.Currency,
			"provider":     payment.Provider,
		})
	return &CheckoutResult{Payment: payment, RedirectURL: session.RedirectURL}, nil
}

// Get reads one payment. Only the owner of its business, or an admin, may.
func (s *PaymentService) Get(ctx context.Context, actorID uuid.UUID, actorRole user.Role, paymentID uuid.UUID) (*billing.Payment, error) {
	if s == nil || s.payments == nil {
		return nil, apperror.New(apperror.Unavailable, "payments are not configured")
	}
	payment, err := s.payments.FindByID(ctx, paymentID)
	if err != nil {
		return nil, err
	}
	if _, err := s.requireManager(ctx, actorID, actorRole, payment.BusinessID); err != nil {
		return nil, err
	}
	return payment, nil
}

// WebhookResult reports what a gateway notification did.
type WebhookResult struct {
	PaymentID uuid.UUID             `json:"payment_id"`
	Status    billing.PaymentStatus `json:"status"`
	// Applied is false when the payment was already final, which is what a
	// replayed notification looks like.
	Applied      bool                  `json:"applied"`
	Subscription *billing.Subscription `json:"subscription,omitempty"`
}

// HandleWebhook verifies a gateway notification and settles the payment it
// names.
//
// Two things make a replayed success event harmless. The payment only moves out
// of PENDING once, because the update is conditional on it still being pending;
// and a subscription carries a unique payment id, so even a lost race cannot
// grant a second term. A notification whose amount disagrees with what was
// charged is refused outright.
func (s *PaymentService) HandleWebhook(ctx context.Context, request WebhookRequest) (*WebhookResult, error) {
	if s == nil || s.payments == nil {
		return nil, apperror.New(apperror.Unavailable, "payments are not configured")
	}
	if s.gateway == nil {
		return nil, apperror.NewDetailed(apperror.Unavailable, billing.CodePaymentNotConfigured,
			"no payment gateway is configured", nil)
	}
	headers := map[string]string{"signature": request.Signature, "token": request.Token}
	callback, err := s.gateway.VerifyCallback(ctx, request.Body, request.Form, headers)
	if err != nil {
		return nil, apperror.NewDetailed(apperror.Unauthenticated, billing.CodeWebhookUnverified,
			"the payment notification could not be verified", nil)
	}

	payment, err := s.payments.FindByProviderReference(ctx, s.gateway.Name(), callback.Reference)
	if err != nil {
		return nil, err
	}
	now := s.now.UTC()

	if !callback.Succeeded {
		applied, err := s.payments.MarkFailed(ctx, payment.ID, billing.PaymentFailed, callback.Reason, now)
		if err != nil {
			return nil, err
		}
		if applied {
			s.audit.Record(ctx, SystemActor(), audit.ActionPaymentFailed, audit.EntityPayment,
				&payment.ID, &payment.BusinessID, map[string]any{"reason": callback.Reason, "provider": payment.Provider})
		}
		return &WebhookResult{PaymentID: payment.ID, Status: billing.PaymentFailed, Applied: applied}, nil
	}

	// A gateway that reports the settled amount is checked against what was
	// charged, so a tampered notification cannot buy a plan cheaply.
	if callback.Amount != nil && *callback.Amount != payment.AmountRial {
		return nil, apperror.NewDetailed(apperror.Conflict, billing.CodeAmountMismatch,
			"the notified amount does not match the amount charged", map[string]any{
				"expected_amount_rials": payment.AmountRial,
				"notified_amount_rials": *callback.Amount,
			})
	}

	applied, err := s.payments.MarkSucceeded(ctx, payment.ID, callback.PaymentID, now)
	if err != nil {
		return nil, err
	}
	if !applied {
		// The event is a replay. Report the subscription the first one granted
		// rather than granting another.
		existing, findErr := s.subscriptions.FindByPayment(ctx, payment.ID)
		if findErr != nil && apperror.KindOf(findErr) != apperror.NotFound {
			return nil, findErr
		}
		return &WebhookResult{PaymentID: payment.ID, Status: billing.PaymentSucceeded, Applied: false, Subscription: existing}, nil
	}

	s.audit.Record(ctx, SystemActor(), audit.ActionPaymentSucceeded, audit.EntityPayment,
		&payment.ID, &payment.BusinessID, map[string]any{
			"amount_rials":        payment.AmountRial,
			"currency":            payment.Currency,
			"provider":            payment.Provider,
			"provider_payment_id": callback.PaymentID,
		})

	plan, err := s.plans.FindByID(ctx, payment.PlanID)
	if err != nil {
		return nil, err
	}
	subscription, err := s.subscriptions.GrantForPayment(ctx, *payment, *plan)
	if err != nil {
		// The unique payment id on subscriptions is what a lost race hits. The
		// payment is settled either way, so report the existing term.
		if apperror.KindOf(err) == apperror.Conflict {
			existing, findErr := s.subscriptions.FindByPayment(ctx, payment.ID)
			if findErr != nil {
				return nil, err
			}
			return &WebhookResult{PaymentID: payment.ID, Status: billing.PaymentSucceeded, Applied: false, Subscription: existing}, nil
		}
		return nil, err
	}
	s.audit.Record(ctx, SystemActor(), audit.ActionSubscriptionGranted, audit.EntitySubscription,
		&subscription.ID, &payment.BusinessID, map[string]any{
			"source":     string(billing.SourcePayment),
			"payment_id": payment.ID.String(),
			"plan_code":  plan.Code,
		})
	return &WebhookResult{
		PaymentID: payment.ID, Status: billing.PaymentSucceeded, Applied: true, Subscription: subscription,
	}, nil
}

func (s *PaymentService) resolvePlan(ctx context.Context, input CheckoutInput) (*billing.Plan, error) {
	var (
		plan *billing.Plan
		err  error
	)
	switch {
	case input.PlanID != nil:
		plan, err = s.plans.FindByID(ctx, *input.PlanID)
	case strings.TrimSpace(input.PlanCode) != "":
		plan, err = s.plans.FindByCode(ctx, billing.NormalizeCode(input.PlanCode))
	default:
		return nil, apperror.NewField("plan_code", "plan_code or plan_id is required")
	}
	if err != nil {
		if apperror.KindOf(err) == apperror.NotFound {
			return nil, billing.ErrPlanNotAvailable()
		}
		return nil, err
	}
	if !plan.Active {
		return nil, billing.ErrPlanNotAvailable()
	}
	return plan, nil
}

func (s *PaymentService) requireManager(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID) (*business.Business, error) {
	b, err := s.businesses.FindByID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if actorRole == user.RoleAdmin || (actorRole == user.RoleBusinessOwner && b.OwnerID == actorID) {
		return b, nil
	}
	return nil, apperror.New(apperror.Forbidden, "not allowed to manage this business")
}
