package application

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/domain/billing"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
)

// Entitlements answers whether a business currently holds commercial access.
// Publishing and public booking both depend on it, and both are refused with
// the same stable SUBSCRIPTION_REQUIRED code when it is missing.
type Entitlements interface {
	RequireActive(ctx context.Context, businessID uuid.UUID) error
}

// SubscriptionService owns terms of access: what a business currently holds,
// how an admin grants one, and how a promo code buys one.
type SubscriptionService struct {
	plans         billing.PlanRepository
	subscriptions billing.SubscriptionRepository
	promos        billing.PromoRepository
	businesses    business.Repository
	audit         *AuditService
	now           clock.Clock
}

func NewSubscriptionService(plans billing.PlanRepository, subscriptions billing.SubscriptionRepository,
	promos billing.PromoRepository, businesses business.Repository, auditSvc *AuditService, now clock.Clock) *SubscriptionService {
	return &SubscriptionService{
		plans: plans, subscriptions: subscriptions, promos: promos,
		businesses: businesses, audit: auditSvc, now: now.Or(clock.System),
	}
}

// ListPlans is the public price list. Only active plans are on sale.
func (s *SubscriptionService) ListPlans(ctx context.Context) ([]billing.Plan, error) {
	if s == nil || s.plans == nil {
		return nil, apperror.New(apperror.Unavailable, "plans are not configured")
	}
	return s.plans.List(ctx, true)
}

// RequireActive is the entitlement gate. It refuses with SUBSCRIPTION_REQUIRED
// rather than a generic forbidden, so the frontend can offer the price list.
func (s *SubscriptionService) RequireActive(ctx context.Context, businessID uuid.UUID) error {
	if s == nil || s.subscriptions == nil {
		return apperror.New(apperror.Unavailable, "subscriptions are not configured")
	}
	_, err := s.subscriptions.FindActive(ctx, businessID, s.now.UTC())
	if err != nil {
		if apperror.KindOf(err) == apperror.NotFound {
			return billing.ErrSubscriptionRequired()
		}
		return err
	}
	return nil
}

// SubscriptionView is what the owner dashboard reads: the covering term plus
// the history behind it.
type SubscriptionView struct {
	Entitlement billing.Entitlement    `json:"entitlement"`
	History     []billing.Subscription `json:"history"`
}

// Get reports the subscription state of one business. Only its owner or an
// admin may read it.
func (s *SubscriptionService) Get(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID) (*SubscriptionView, error) {
	if _, err := s.requireManager(ctx, actorID, actorRole, businessID); err != nil {
		return nil, err
	}
	now := s.now.UTC()
	view := &SubscriptionView{History: []billing.Subscription{}}
	active, err := s.subscriptions.FindActive(ctx, businessID, now)
	if err != nil && apperror.KindOf(err) != apperror.NotFound {
		return nil, err
	}
	if active != nil {
		endsAt := active.EndsAt
		view.Entitlement = billing.Entitlement{Active: true, ExpiresAt: &endsAt, Subscription: active}
	}
	history, err := s.subscriptions.ListByBusiness(ctx, businessID)
	if err != nil {
		return nil, err
	}
	view.History = history
	return view, nil
}

// GrantInput is an admin handing out access without a payment.
type GrantInput struct {
	// PlanCode names the plan whose term to grant. It is optional when
	// DurationDays is given.
	PlanCode string
	// DurationDays overrides the plan term, which is how a fixed 90 day grant
	// is expressed.
	DurationDays int
	Reason       string
}

// Grant gives a business a term of access on an admin's authority. The grant is
// recorded in the audit trail with the admin who made it and the reason given.
func (s *SubscriptionService) Grant(ctx context.Context, actor Actor, actorRole user.Role, businessID uuid.UUID, input GrantInput) (*billing.Subscription, error) {
	if actorRole != user.RoleAdmin {
		return nil, apperror.New(apperror.Forbidden, "admin role required")
	}
	if s == nil || s.subscriptions == nil {
		return nil, apperror.New(apperror.Unavailable, "subscriptions are not configured")
	}
	if _, err := s.businesses.FindByID(ctx, businessID); err != nil {
		return nil, err
	}

	duration, planID, err := s.resolveTerm(ctx, input.PlanCode, input.DurationDays)
	if err != nil {
		return nil, err
	}

	now := s.now.UTC()
	currentEnd, err := s.subscriptions.FindLatestEnd(ctx, businessID, now)
	if err != nil {
		return nil, err
	}
	subscription, err := billing.NewSubscription(businessID, billing.SourceAdmin, now, duration, currentEnd)
	if err != nil {
		return nil, err
	}
	subscription.PlanID = planID
	subscription.GrantedBy = actor.ID
	if err := s.subscriptions.Create(ctx, subscription); err != nil {
		return nil, err
	}
	s.audit.Record(ctx, actor, audit.ActionSubscriptionGranted, audit.EntitySubscription,
		&subscription.ID, &businessID, map[string]any{
			"source":        string(billing.SourceAdmin),
			"duration_days": int(duration / (24 * time.Hour)),
			"plan_code":     input.PlanCode,
			"reason":        input.Reason,
			"starts_at":     subscription.StartsAt.Format(time.RFC3339),
			"ends_at":       subscription.EndsAt.Format(time.RFC3339),
		})
	return subscription, nil
}

// Redeem spends a promo code on one business.
//
// Every limit the code carries is checked and claimed inside a single
// transaction, so two concurrent redemptions of the last remaining use cannot
// both succeed.
func (s *SubscriptionService) Redeem(ctx context.Context, actor Actor, actorRole user.Role, businessID uuid.UUID, rawCode string) (*billing.RedeemResult, error) {
	if s == nil || s.promos == nil {
		return nil, apperror.New(apperror.Unavailable, "promo codes are not configured")
	}
	if actor.ID == nil {
		return nil, apperror.New(apperror.Unauthenticated, "authentication required")
	}
	if _, err := s.requireManager(ctx, *actor.ID, actorRole, businessID); err != nil {
		return nil, err
	}
	code := billing.NormalizeCode(rawCode)
	if code == "" {
		return nil, apperror.NewField("code", "code is required")
	}
	promo, err := s.promos.FindByCode(ctx, code)
	if err != nil {
		if apperror.KindOf(err) == apperror.NotFound {
			return nil, apperror.NewDetailed(apperror.NotFound, billing.CodePromoNotFound, "this code does not exist", nil)
		}
		return nil, err
	}

	now := s.now.UTC()
	if err := promo.Redeemable(now); err != nil {
		return nil, err
	}

	duration, err := s.promoDuration(ctx, *promo)
	if err != nil {
		return nil, err
	}
	currentEnd, err := s.subscriptions.FindLatestEnd(ctx, businessID, now)
	if err != nil {
		return nil, err
	}
	subscription, err := billing.NewSubscription(businessID, billing.SourcePromo, now, duration, currentEnd)
	if err != nil {
		return nil, err
	}
	subscription.PlanID = promo.PlanID
	subscription.PromoCodeID = &promo.ID

	redemption := &billing.Redemption{
		ID:          uuid.New(),
		PromoCodeID: promo.ID,
		BusinessID:  businessID,
		UserID:      *actor.ID,
		CreatedAt:   now,
	}
	if err := s.promos.Redeem(ctx, *promo, redemption, subscription); err != nil {
		return nil, err
	}
	s.audit.Record(ctx, actor, audit.ActionPromoRedeemed, audit.EntityPromoCode,
		&promo.ID, &businessID, map[string]any{
			"code":            promo.Code,
			"subscription_id": subscription.ID.String(),
			"ends_at":         subscription.EndsAt.Format(time.RFC3339),
		})
	return &billing.RedeemResult{Code: promo.Code, Subscription: subscription}, nil
}

// GrantForPayment turns a settled payment into a term of access. It is called
// from the payment service once, after the payment moved to succeeded.
func (s *SubscriptionService) GrantForPayment(ctx context.Context, payment billing.Payment, plan billing.Plan) (*billing.Subscription, error) {
	now := s.now.UTC()
	currentEnd, err := s.subscriptions.FindLatestEnd(ctx, payment.BusinessID, now)
	if err != nil {
		return nil, err
	}
	subscription, err := billing.NewSubscription(payment.BusinessID, billing.SourcePayment, now, plan.Duration(), currentEnd)
	if err != nil {
		return nil, err
	}
	planID := plan.ID
	paymentID := payment.ID
	subscription.PlanID = &planID
	subscription.PaymentID = &paymentID
	subscription.PlanCode = plan.Code
	if err := s.subscriptions.Create(ctx, subscription); err != nil {
		return nil, err
	}
	return subscription, nil
}

// FindByPayment returns the term a payment already granted, if any. It is what
// makes a replayed gateway notification report the first subscription rather
// than creating a second.
func (s *SubscriptionService) FindByPayment(ctx context.Context, paymentID uuid.UUID) (*billing.Subscription, error) {
	return s.subscriptions.FindByPaymentID(ctx, paymentID)
}

// resolveTerm reads the term of a grant: an explicit day count wins, otherwise
// the named plan decides.
func (s *SubscriptionService) resolveTerm(ctx context.Context, planCode string, durationDays int) (time.Duration, *uuid.UUID, error) {
	if durationDays < 0 || durationDays > 3650 {
		return 0, nil, apperror.NewField("duration_days", "duration_days must be between 1 and 3650")
	}
	var planID *uuid.UUID
	planDuration := time.Duration(0)
	if code := billing.NormalizeCode(planCode); code != "" {
		plan, err := s.plans.FindByCode(ctx, code)
		if err != nil {
			if apperror.KindOf(err) == apperror.NotFound {
				return 0, nil, billing.ErrPlanNotAvailable()
			}
			return 0, nil, err
		}
		id := plan.ID
		planID = &id
		planDuration = plan.Duration()
	}
	if durationDays > 0 {
		return time.Duration(durationDays) * 24 * time.Hour, planID, nil
	}
	if planDuration <= 0 {
		return 0, nil, apperror.NewField("duration_days", "either plan_code or duration_days is required")
	}
	return planDuration, planID, nil
}

func (s *SubscriptionService) promoDuration(ctx context.Context, promo billing.PromoCode) (time.Duration, error) {
	if promo.DurationDays != nil && *promo.DurationDays > 0 {
		return time.Duration(*promo.DurationDays) * 24 * time.Hour, nil
	}
	if promo.PlanID == nil {
		return 0, apperror.New(apperror.Internal, "promo code grants no term")
	}
	plan, err := s.plans.FindByID(ctx, *promo.PlanID)
	if err != nil {
		return 0, err
	}
	return plan.Duration(), nil
}

func (s *SubscriptionService) requireManager(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID) (*business.Business, error) {
	b, err := s.businesses.FindByID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if actorRole == user.RoleAdmin || (actorRole == user.RoleBusinessOwner && b.OwnerID == actorID) {
		return b, nil
	}
	return nil, apperror.New(apperror.Forbidden, "not allowed to manage this business")
}

// compile-time proof that the service satisfies the gate the publish and
// booking paths depend on.
var _ Entitlements = (*SubscriptionService)(nil)
