package postgres

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/majid/omid-booking/internal/domain/billing"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// quarterlyPlan is one of the three plans the migration seeds.
const quarterlyPlanID = "60000000-0000-0000-0000-000000000002"

func seedPromoCode(t *testing.T, ctx context.Context, pool *pgxpool.Pool, code string, maxRedemptions, maxPerUser, maxPerBusiness int) uuid.UUID {
	t.Helper()
	id := uuid.New()
	if _, err := pool.Exec(ctx, `
		INSERT INTO promo_codes (id, code, duration_days, max_redemptions, max_per_user, max_per_business)
		VALUES ($1,$2,$3,$4,$5,$6)`, id, code, 90, maxRedemptions, maxPerUser, maxPerBusiness); err != nil {
		t.Fatalf("seed promo code: %v", err)
	}
	t.Cleanup(func() {
		cleanup := context.Background()
		_, _ = pool.Exec(cleanup, "DELETE FROM promo_redemptions WHERE promo_code_id=$1", id)
		_, _ = pool.Exec(cleanup, "DELETE FROM subscriptions WHERE promo_code_id=$1", id)
		_, _ = pool.Exec(cleanup, "DELETE FROM promo_codes WHERE id=$1", id)
	})
	return id
}

func cleanupBilling(t *testing.T, pool *pgxpool.Pool, b *business.Business) {
	t.Cleanup(func() {
		cleanup := context.Background()
		_, _ = pool.Exec(cleanup, "DELETE FROM promo_redemptions WHERE business_id=$1", b.ID)
		_, _ = pool.Exec(cleanup, "DELETE FROM subscriptions WHERE business_id=$1", b.ID)
		_, _ = pool.Exec(cleanup, "DELETE FROM payments WHERE business_id=$1", b.ID)
		_, _ = pool.Exec(cleanup, "DELETE FROM audit_events WHERE business_id=$1", b.ID)
	})
}

func TestPlansAreSeededAndReadable(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewPlanRepository(pool)

	plans, err := repo.List(ctx, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(plans) < 3 {
		t.Fatalf("expected the seeded plans, got %d", len(plans))
	}
	quarterly, err := repo.FindByCode(ctx, "quarterly")
	if err != nil {
		t.Fatalf("lookup by code must be case insensitive: %v", err)
	}
	if quarterly.DurationDays != 90 || quarterly.Currency != billing.CurrencyIRR {
		t.Fatalf("unexpected plan: %+v", quarterly)
	}
}

// TestPaymentSettlesExactlyOnce is the database half of webhook idempotency:
// only the first conditional update wins.
func TestPaymentSettlesExactlyOnce(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	b := seedBusiness(t, ctx, pool)
	cleanupBilling(t, pool, b)
	repo := NewPaymentRepository(pool)

	plan, err := NewPlanRepository(pool).FindByID(ctx, uuid.MustParse(quarterlyPlanID))
	if err != nil {
		t.Fatal(err)
	}
	payment, err := billing.NewPayment(b.ID, b.OwnerID, *plan, "test", "key-"+uuid.NewString(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, payment); err != nil {
		t.Fatalf("create payment: %v", err)
	}
	reference := "ref-" + uuid.NewString()
	if err := repo.SetCheckoutSession(ctx, payment.ID, billing.CheckoutSession{
		Reference: reference, RedirectURL: "https://gateway.test/pay",
	}); err != nil {
		t.Fatal(err)
	}

	const attempts = 8
	var wg sync.WaitGroup
	applied := make([]bool, attempts)
	for index := 0; index < attempts; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			ok, err := repo.MarkSucceeded(context.Background(), payment.ID, "settled-1", time.Now())
			if err == nil {
				applied[slot] = ok
			}
		}(index)
	}
	wg.Wait()

	settled := 0
	for _, was := range applied {
		if was {
			settled++
		}
	}
	if settled != 1 {
		t.Fatalf("exactly one update must settle the payment, got %d", settled)
	}

	found, err := repo.FindByProviderReference(ctx, "test", reference)
	if err != nil {
		t.Fatal(err)
	}
	if found.Status != billing.PaymentSucceeded || found.PaidAt == nil {
		t.Fatalf("unexpected stored payment: %+v", found)
	}
}

// TestOnePaymentGrantsOneSubscription proves the unique index is what finally
// stops a replayed gateway success buying a second term.
func TestOnePaymentGrantsOneSubscription(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	b := seedBusiness(t, ctx, pool)
	cleanupBilling(t, pool, b)

	payments := NewPaymentRepository(pool)
	plan, err := NewPlanRepository(pool).FindByID(ctx, uuid.MustParse(quarterlyPlanID))
	if err != nil {
		t.Fatal(err)
	}
	payment, _ := billing.NewPayment(b.ID, b.OwnerID, *plan, "test", "key-"+uuid.NewString(), time.Now())
	if err := payments.Create(ctx, payment); err != nil {
		t.Fatal(err)
	}

	repo := NewSubscriptionRepository(pool)
	now := time.Now().UTC()
	for attempt := 0; attempt < 2; attempt++ {
		subscription, err := billing.NewSubscription(b.ID, billing.SourcePayment, now, plan.Duration(), nil)
		if err != nil {
			t.Fatal(err)
		}
		planID, paymentID := plan.ID, payment.ID
		subscription.PlanID = &planID
		subscription.PaymentID = &paymentID
		err = repo.Create(ctx, subscription)
		if attempt == 0 && err != nil {
			t.Fatalf("first subscription: %v", err)
		}
		if attempt == 1 && apperror.KindOf(err) != apperror.Conflict {
			t.Fatalf("a second subscription for one payment must be refused, got %v", err)
		}
	}
}

func TestActiveSubscriptionIsFoundOnlyInsideItsWindow(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	b := seedBusiness(t, ctx, pool)
	cleanupBilling(t, pool, b)
	repo := NewSubscriptionRepository(pool)

	now := time.Now().UTC()
	subscription, _ := billing.NewSubscription(b.ID, billing.SourceAdmin, now, 48*time.Hour, nil)
	if err := repo.Create(ctx, subscription); err != nil {
		t.Fatal(err)
	}

	if _, err := repo.FindActive(ctx, b.ID, now.Add(time.Hour)); err != nil {
		t.Fatalf("a term covering now must be found: %v", err)
	}
	if _, err := repo.FindActive(ctx, b.ID, now.Add(72*time.Hour)); apperror.KindOf(err) != apperror.NotFound {
		t.Fatalf("a lapsed term must not be found, got %v", err)
	}
	if _, err := repo.FindActive(ctx, b.ID, now.Add(-time.Hour)); apperror.KindOf(err) != apperror.NotFound {
		t.Fatalf("a term that has not started must not be found, got %v", err)
	}
}

// TestPromoUsageCapHoldsAgainstConcurrentRedemptions spends the last remaining
// use of a code from several goroutines. The conditional UPDATE inside the
// redemption transaction is what leaves only one winner.
func TestPromoUsageCapHoldsAgainstConcurrentRedemptions(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	b := seedBusiness(t, ctx, pool)
	cleanupBilling(t, pool, b)
	promoID := seedPromoCode(t, ctx, pool, "LASTONE-"+uuid.NewString()[:8], 1, 10, 10)

	repo := NewPromoRepository(pool)
	promo, err := repo.FindByCode(ctx, codeOf(t, ctx, pool, promoID))
	if err != nil {
		t.Fatal(err)
	}

	const attempts = 6
	var wg sync.WaitGroup
	results := make([]error, attempts)
	ready := make(chan struct{})
	for index := 0; index < attempts; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			now := time.Now().UTC()
			subscription, _ := billing.NewSubscription(b.ID, billing.SourcePromo, now, 90*24*time.Hour, nil)
			subscription.PromoCodeID = &promo.ID
			redemption := &billing.Redemption{
				ID: uuid.New(), PromoCodeID: promo.ID, BusinessID: b.ID, UserID: b.OwnerID, CreatedAt: now,
			}
			<-ready
			results[slot] = repo.Redeem(context.Background(), *promo, redemption, subscription)
		}(index)
	}
	close(ready)
	wg.Wait()

	won := 0
	for _, err := range results {
		if err == nil {
			won++
		}
	}
	if won != 1 {
		t.Fatalf("the usage cap must hold under concurrency, %d redemptions won", won)
	}

	var redeemed int
	if err := pool.QueryRow(ctx, "SELECT redeemed_count FROM promo_codes WHERE id=$1", promoID).Scan(&redeemed); err != nil {
		t.Fatal(err)
	}
	if redeemed != 1 {
		t.Fatalf("expected the counter to land on 1, got %d", redeemed)
	}
}

// TestPromoPerBusinessCapIsEnforced covers the limit that only stored
// redemptions can answer.
func TestPromoPerBusinessCapIsEnforced(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	b := seedBusiness(t, ctx, pool)
	cleanupBilling(t, pool, b)
	promoID := seedPromoCode(t, ctx, pool, "ONEPER-"+uuid.NewString()[:8], 10, 5, 1)

	repo := NewPromoRepository(pool)
	code := codeOf(t, ctx, pool, promoID)

	for attempt := 0; attempt < 2; attempt++ {
		promo, err := repo.FindByCode(ctx, code)
		if err != nil {
			t.Fatal(err)
		}
		now := time.Now().UTC()
		subscription, _ := billing.NewSubscription(b.ID, billing.SourcePromo, now, 90*24*time.Hour, nil)
		subscription.PromoCodeID = &promo.ID
		redemption := &billing.Redemption{
			ID: uuid.New(), PromoCodeID: promo.ID, BusinessID: b.ID, UserID: b.OwnerID, CreatedAt: now,
		}
		err = repo.Redeem(ctx, *promo, redemption, subscription)
		if attempt == 0 && err != nil {
			t.Fatalf("first redemption: %v", err)
		}
		if attempt == 1 && apperror.CodeOf(err) != billing.CodePromoAlready {
			t.Fatalf("expected PROMO_ALREADY_REDEEMED on the second try, got %v", err)
		}
	}
}

func codeOf(t *testing.T, ctx context.Context, pool *pgxpool.Pool, promoID uuid.UUID) string {
	t.Helper()
	var code string
	if err := pool.QueryRow(ctx, "SELECT code FROM promo_codes WHERE id=$1", promoID).Scan(&code); err != nil {
		t.Fatal(err)
	}
	return code
}
