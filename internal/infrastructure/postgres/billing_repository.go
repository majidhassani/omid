package postgres

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/majid/omid-booking/internal/domain/billing"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

type PlanRepository struct{ db *pgxpool.Pool }

func NewPlanRepository(db *pgxpool.Pool) *PlanRepository { return &PlanRepository{db: db} }

const planColumns = `id, code, name, description, price_rials, currency, duration_days, active,
	sort_order, created_at, updated_at`

func (r *PlanRepository) List(ctx context.Context, activeOnly bool) ([]billing.Plan, error) {
	query := "SELECT " + planColumns + " FROM plans"
	if activeOnly {
		query += " WHERE active"
	}
	query += " ORDER BY sort_order, price_rials"
	rows, err := r.db.Query(ctx, query)
	if err != nil {
		return nil, mapErr(err, "plans not found")
	}
	defer rows.Close()
	plans := []billing.Plan{}
	for rows.Next() {
		plan, err := scanPlan(rows)
		if err != nil {
			return nil, err
		}
		plans = append(plans, *plan)
	}
	return plans, mapErr(rows.Err(), "plans not found")
}

func (r *PlanRepository) FindByID(ctx context.Context, id uuid.UUID) (*billing.Plan, error) {
	return scanPlan(r.db.QueryRow(ctx, "SELECT "+planColumns+" FROM plans WHERE id=$1", id))
}

func (r *PlanRepository) FindByCode(ctx context.Context, code string) (*billing.Plan, error) {
	return scanPlan(r.db.QueryRow(ctx, "SELECT "+planColumns+" FROM plans WHERE upper(code)=upper($1)", code))
}

func scanPlan(row scanner) (*billing.Plan, error) {
	var plan billing.Plan
	if err := row.Scan(&plan.ID, &plan.Code, &plan.Name, &plan.Description, &plan.PriceRials, &plan.Currency,
		&plan.DurationDays, &plan.Active, &plan.SortOrder, &plan.CreatedAt, &plan.UpdatedAt); err != nil {
		return nil, mapErr(err, "plan not found")
	}
	return &plan, nil
}

type PaymentRepository struct{ db *pgxpool.Pool }

func NewPaymentRepository(db *pgxpool.Pool) *PaymentRepository { return &PaymentRepository{db: db} }

const paymentColumns = `p.id, p.business_id, p.user_id, p.plan_id, pl.code, p.amount_rials, p.currency,
	p.status, p.provider, p.provider_reference, p.provider_payment_id, p.redirect_url, p.failure_reason,
	p.paid_at, p.created_at, p.updated_at`

func paymentSelect() string {
	return "SELECT " + paymentColumns + " FROM payments p JOIN plans pl ON pl.id = p.plan_id"
}

func (r *PaymentRepository) Create(ctx context.Context, payment *billing.Payment) error {
	_, err := r.db.Exec(ctx, `
		INSERT INTO payments (id, business_id, user_id, plan_id, amount_rials, currency, status, provider,
			idempotency_key, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		payment.ID, payment.BusinessID, payment.UserID, payment.PlanID, payment.AmountRial, payment.Currency,
		payment.Status, payment.Provider, nullableText(payment.IdempotencyKey), payment.CreatedAt, payment.UpdatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && strings.Contains(pgErr.ConstraintName, "idempotency") {
		return apperror.NewDetailed(apperror.Conflict, "IDEMPOTENCY_KEY_IN_USE",
			"a different checkout is already using this idempotency key", nil)
	}
	return mapErr(err, "payment not found")
}

func (r *PaymentRepository) FindByID(ctx context.Context, id uuid.UUID) (*billing.Payment, error) {
	return scanPayment(r.db.QueryRow(ctx, paymentSelect()+" WHERE p.id=$1", id))
}

func (r *PaymentRepository) FindByIdempotencyKey(ctx context.Context, businessID uuid.UUID, key string) (*billing.Payment, error) {
	return scanPayment(r.db.QueryRow(ctx, paymentSelect()+" WHERE p.business_id=$1 AND p.idempotency_key=$2", businessID, key))
}

func (r *PaymentRepository) FindByProviderReference(ctx context.Context, provider, reference string) (*billing.Payment, error) {
	return scanPayment(r.db.QueryRow(ctx,
		paymentSelect()+" WHERE p.provider=$1 AND p.provider_reference=$2", provider, reference))
}

func (r *PaymentRepository) SetCheckoutSession(ctx context.Context, id uuid.UUID, session billing.CheckoutSession) error {
	tag, err := r.db.Exec(ctx, `
		UPDATE payments SET provider_reference=$2, redirect_url=$3, updated_at=now()
		WHERE id=$1 AND status='PENDING'`, id, nullableText(session.Reference), session.RedirectURL)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		return apperror.NewDetailed(apperror.Conflict, "PAYMENT_REFERENCE_IN_USE",
			"the gateway returned a reference that is already in use", nil)
	}
	return execOne(tag, err, "payment not found")
}

// MarkSucceeded moves a pending payment to succeeded exactly once. The WHERE
// clause is the guard: a replayed gateway event updates no rows and is reported
// as already handled rather than granting a second subscription.
func (r *PaymentRepository) MarkSucceeded(ctx context.Context, id uuid.UUID, providerPaymentID string, at time.Time) (bool, error) {
	tag, err := r.db.Exec(ctx, `
		UPDATE payments
		SET status='SUCCEEDED', provider_payment_id=$2, paid_at=$3, failure_reason='', updated_at=now()
		WHERE id=$1 AND status='PENDING'`, id, providerPaymentID, at.UTC())
	if err != nil {
		return false, mapErr(err, "payment not found")
	}
	return tag.RowsAffected() > 0, nil
}

func (r *PaymentRepository) MarkFailed(ctx context.Context, id uuid.UUID, status billing.PaymentStatus, reason string, at time.Time) (bool, error) {
	if status != billing.PaymentFailed && status != billing.PaymentCancelled {
		return false, apperror.New(apperror.Invalid, "only FAILED or CANCELLED can close a payment as unsuccessful")
	}
	tag, err := r.db.Exec(ctx, `
		UPDATE payments SET status=$2, failure_reason=$3, updated_at=$4
		WHERE id=$1 AND status='PENDING'`, id, status, reason, at.UTC())
	if err != nil {
		return false, mapErr(err, "payment not found")
	}
	return tag.RowsAffected() > 0, nil
}

func (r *PaymentRepository) ListByBusiness(ctx context.Context, businessID uuid.UUID) ([]billing.Payment, error) {
	rows, err := r.db.Query(ctx, paymentSelect()+" WHERE p.business_id=$1 ORDER BY p.created_at DESC", businessID)
	if err != nil {
		return nil, mapErr(err, "payments not found")
	}
	defer rows.Close()
	payments := []billing.Payment{}
	for rows.Next() {
		payment, err := scanPayment(rows)
		if err != nil {
			return nil, err
		}
		payments = append(payments, *payment)
	}
	return payments, mapErr(rows.Err(), "payments not found")
}

func scanPayment(row scanner) (*billing.Payment, error) {
	var payment billing.Payment
	var reference sql.NullString
	var paidAt sql.NullTime
	if err := row.Scan(&payment.ID, &payment.BusinessID, &payment.UserID, &payment.PlanID, &payment.PlanCode,
		&payment.AmountRial, &payment.Currency, &payment.Status, &payment.Provider, &reference,
		&payment.ProviderPaymentID, &payment.RedirectURL, &payment.FailureReason,
		&paidAt, &payment.CreatedAt, &payment.UpdatedAt); err != nil {
		return nil, mapErr(err, "payment not found")
	}
	payment.ProviderReference = reference.String
	payment.PaidAt = nullTimePtr(paidAt)
	return &payment, nil
}

type SubscriptionRepository struct{ db *pgxpool.Pool }

func NewSubscriptionRepository(db *pgxpool.Pool) *SubscriptionRepository {
	return &SubscriptionRepository{db: db}
}

const subscriptionColumns = `s.id, s.business_id, s.plan_id::text, COALESCE(pl.code, ''), s.status, s.source,
	s.payment_id::text, s.promo_code_id::text, s.granted_by::text, s.starts_at, s.ends_at, s.created_at, s.updated_at`

func subscriptionSelect() string {
	return "SELECT " + subscriptionColumns + " FROM subscriptions s LEFT JOIN plans pl ON pl.id = s.plan_id"
}

func (r *SubscriptionRepository) Create(ctx context.Context, subscription *billing.Subscription) error {
	return createSubscription(ctx, r.db, subscription)
}

// execer is what both the pool and a transaction satisfy, so one insert helper
// serves the direct path and the promo redemption transaction.
type execer interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
}

func createSubscription(ctx context.Context, db execer, subscription *billing.Subscription) error {
	_, err := db.Exec(ctx, `
		INSERT INTO subscriptions (id, business_id, plan_id, status, source, payment_id, promo_code_id,
			granted_by, starts_at, ends_at, created_at, updated_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12)`,
		subscription.ID, subscription.BusinessID, ptrUUIDValue(subscription.PlanID), subscription.Status,
		subscription.Source, ptrUUIDValue(subscription.PaymentID), ptrUUIDValue(subscription.PromoCodeID),
		ptrUUIDValue(subscription.GrantedBy), subscription.StartsAt, subscription.EndsAt,
		subscription.CreatedAt, subscription.UpdatedAt)
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && strings.Contains(pgErr.ConstraintName, "payment") {
		return apperror.NewDetailed(apperror.Conflict, "SUBSCRIPTION_ALREADY_GRANTED",
			"this payment has already granted a subscription", nil)
	}
	return mapErr(err, "subscription not found")
}

func (r *SubscriptionRepository) FindByID(ctx context.Context, id uuid.UUID) (*billing.Subscription, error) {
	return scanSubscription(r.db.QueryRow(ctx, subscriptionSelect()+" WHERE s.id=$1", id))
}

func (r *SubscriptionRepository) FindActive(ctx context.Context, businessID uuid.UUID, now time.Time) (*billing.Subscription, error) {
	return scanSubscription(r.db.QueryRow(ctx, subscriptionSelect()+`
		WHERE s.business_id=$1 AND s.status='ACTIVE' AND s.starts_at <= $2 AND s.ends_at > $2
		ORDER BY s.ends_at DESC LIMIT 1`, businessID, now.UTC()))
}

func (r *SubscriptionRepository) FindLatestEnd(ctx context.Context, businessID uuid.UUID, now time.Time) (*time.Time, error) {
	var endsAt sql.NullTime
	err := r.db.QueryRow(ctx, `
		SELECT max(ends_at) FROM subscriptions
		WHERE business_id=$1 AND status='ACTIVE' AND ends_at > $2`, businessID, now.UTC()).Scan(&endsAt)
	if err != nil {
		return nil, mapErr(err, "subscription not found")
	}
	return nullTimePtr(endsAt), nil
}

func (r *SubscriptionRepository) FindByPaymentID(ctx context.Context, paymentID uuid.UUID) (*billing.Subscription, error) {
	return scanSubscription(r.db.QueryRow(ctx, subscriptionSelect()+" WHERE s.payment_id=$1", paymentID))
}

func (r *SubscriptionRepository) ListByBusiness(ctx context.Context, businessID uuid.UUID) ([]billing.Subscription, error) {
	rows, err := r.db.Query(ctx, subscriptionSelect()+" WHERE s.business_id=$1 ORDER BY s.starts_at DESC", businessID)
	if err != nil {
		return nil, mapErr(err, "subscriptions not found")
	}
	defer rows.Close()
	subscriptions := []billing.Subscription{}
	for rows.Next() {
		subscription, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		subscriptions = append(subscriptions, *subscription)
	}
	return subscriptions, mapErr(rows.Err(), "subscriptions not found")
}

// ExpireDue closes terms whose end has passed. Entitlement checks compare
// against the window anyway, so this only keeps the stored status honest.
func (r *SubscriptionRepository) ExpireDue(ctx context.Context, now time.Time) (int, error) {
	tag, err := r.db.Exec(ctx,
		"UPDATE subscriptions SET status='EXPIRED', updated_at=now() WHERE status='ACTIVE' AND ends_at <= $1", now.UTC())
	if err != nil {
		return 0, mapErr(err, "subscriptions not found")
	}
	return int(tag.RowsAffected()), nil
}

func scanSubscription(row scanner) (*billing.Subscription, error) {
	var subscription billing.Subscription
	var planID, paymentID, promoCodeID, grantedBy sql.NullString
	if err := row.Scan(&subscription.ID, &subscription.BusinessID, &planID, &subscription.PlanCode,
		&subscription.Status, &subscription.Source, &paymentID, &promoCodeID, &grantedBy,
		&subscription.StartsAt, &subscription.EndsAt, &subscription.CreatedAt, &subscription.UpdatedAt); err != nil {
		return nil, mapErr(err, "subscription not found")
	}
	subscription.PlanID = nullUUIDPtr(planID)
	subscription.PaymentID = nullUUIDPtr(paymentID)
	subscription.PromoCodeID = nullUUIDPtr(promoCodeID)
	subscription.GrantedBy = nullUUIDPtr(grantedBy)
	return &subscription, nil
}

type PromoRepository struct{ db *pgxpool.Pool }

func NewPromoRepository(db *pgxpool.Pool) *PromoRepository { return &PromoRepository{db: db} }

const promoColumns = `id, code, plan_id::text, duration_days, max_redemptions, max_per_user, max_per_business,
	redeemed_count, starts_at, expires_at, active, created_at, updated_at`

func (r *PromoRepository) FindByCode(ctx context.Context, code string) (*billing.PromoCode, error) {
	return scanPromo(r.db.QueryRow(ctx,
		"SELECT "+promoColumns+" FROM promo_codes WHERE upper(code)=upper($1)", strings.TrimSpace(code)))
}

// Redeem claims one use of the code, stores the subscription it granted, and
// records the redemption, all in one transaction.
//
// The claim is a conditional UPDATE rather than a read followed by a write, so
// two concurrent redemptions of the last remaining use cannot both succeed: the
// loser updates no rows. The per-user and per-business caps are counted inside
// the same transaction with the code row already locked.
func (r *PromoRepository) Redeem(ctx context.Context, code billing.PromoCode, redemption *billing.Redemption, subscription *billing.Subscription) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return mapErr(err, "promo code not found")
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE promo_codes
		SET redeemed_count = redeemed_count + 1, updated_at = now()
		WHERE id = $1
		AND active
		AND (starts_at IS NULL OR starts_at <= $2)
		AND (expires_at IS NULL OR expires_at > $2)
		AND (max_redemptions IS NULL OR redeemed_count < max_redemptions)`,
		code.ID, redemption.CreatedAt.UTC())
	if err != nil {
		return mapErr(err, "promo code not found")
	}
	if tag.RowsAffected() == 0 {
		return apperror.NewDetailed(apperror.Forbidden, billing.CodePromoUsedUp,
			"this code is no longer redeemable", nil)
	}

	var perUser, perBusiness int
	if err := tx.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE user_id = $2),
			count(*) FILTER (WHERE business_id = $3)
		FROM promo_redemptions WHERE promo_code_id = $1`,
		code.ID, redemption.UserID, redemption.BusinessID).Scan(&perUser, &perBusiness); err != nil {
		return mapErr(err, "promo code not found")
	}
	if perUser >= code.MaxPerUser {
		return apperror.NewDetailed(apperror.Forbidden, billing.CodePromoAlready,
			"this account has already used this code", nil)
	}
	if perBusiness >= code.MaxPerBusiness {
		return apperror.NewDetailed(apperror.Forbidden, billing.CodePromoAlready,
			"this business has already used this code", nil)
	}

	if err := createSubscription(ctx, tx, subscription); err != nil {
		return err
	}
	redemption.SubscriptionID = &subscription.ID
	if _, err := tx.Exec(ctx, `
		INSERT INTO promo_redemptions (id, promo_code_id, business_id, user_id, subscription_id, created_at)
		VALUES ($1,$2,$3,$4,$5,$6)`,
		redemption.ID, redemption.PromoCodeID, redemption.BusinessID, redemption.UserID,
		subscription.ID, redemption.CreatedAt); err != nil {
		return mapErr(err, "promo code not found")
	}
	return mapErr(tx.Commit(ctx), "promo code not found")
}

func (r *PromoRepository) CountRedemptionsByUser(ctx context.Context, promoCodeID, userID uuid.UUID) (int, error) {
	var count int
	err := r.db.QueryRow(ctx,
		"SELECT count(*) FROM promo_redemptions WHERE promo_code_id=$1 AND user_id=$2", promoCodeID, userID).Scan(&count)
	return count, mapErr(err, "promo code not found")
}

func (r *PromoRepository) CountRedemptionsByBusiness(ctx context.Context, promoCodeID, businessID uuid.UUID) (int, error) {
	var count int
	err := r.db.QueryRow(ctx,
		"SELECT count(*) FROM promo_redemptions WHERE promo_code_id=$1 AND business_id=$2", promoCodeID, businessID).Scan(&count)
	return count, mapErr(err, "promo code not found")
}

func scanPromo(row scanner) (*billing.PromoCode, error) {
	var promo billing.PromoCode
	var planID sql.NullString
	var durationDays, maxRedemptions sql.NullInt32
	var startsAt, expiresAt sql.NullTime
	if err := row.Scan(&promo.ID, &promo.Code, &planID, &durationDays, &maxRedemptions, &promo.MaxPerUser,
		&promo.MaxPerBusiness, &promo.RedeemedCount, &startsAt, &expiresAt, &promo.Active,
		&promo.CreatedAt, &promo.UpdatedAt); err != nil {
		return nil, mapErr(err, "promo code not found")
	}
	promo.PlanID = nullUUIDPtr(planID)
	promo.DurationDays = nullIntPtr(durationDays)
	promo.MaxRedemptions = nullIntPtr(maxRedemptions)
	promo.StartsAt = nullTimePtr(startsAt)
	promo.ExpiresAt = nullTimePtr(expiresAt)
	return &promo, nil
}
