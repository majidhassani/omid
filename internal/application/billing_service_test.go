package application

import (
	"context"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/domain/billing"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
)

// stubGateway stands in for a payment provider. It never talks to a network and
// refuses anything whose token does not match, exactly as a real adapter does.
type stubGateway struct {
	secret string
	// failCheckout makes StartCheckout report the gateway as unreachable.
	failCheckout bool
	mu           sync.Mutex
	references   map[string]int64
}

func newStubGateway(secret string) *stubGateway {
	return &stubGateway{secret: secret, references: map[string]int64{}}
}

func (g *stubGateway) Name() string { return "stub" }

func (g *stubGateway) StartCheckout(ctx context.Context, payment billing.Payment, callbackURL string) (billing.CheckoutSession, error) {
	if g.failCheckout {
		return billing.CheckoutSession{}, context.DeadlineExceeded
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	reference := "stub-" + payment.ID.String()
	g.references[reference] = payment.AmountRial
	return billing.CheckoutSession{Reference: reference, RedirectURL: "https://gateway.test/pay/" + reference}, nil
}

func (g *stubGateway) VerifyCallback(ctx context.Context, body []byte, form url.Values, headers map[string]string) (billing.GatewayCallback, error) {
	if headers["token"] != g.secret {
		return billing.GatewayCallback{}, apperror.New(apperror.Unauthenticated, "bad token")
	}
	callback := billing.GatewayCallback{
		Reference: form.Get("reference"),
		PaymentID: "stub-settled-" + form.Get("reference"),
		Succeeded: form.Get("status") == "OK",
		Reason:    form.Get("reason"),
	}
	if raw := form.Get("amount"); raw != "" {
		var amount int64
		for _, digit := range raw {
			amount = amount*10 + int64(digit-'0')
		}
		callback.Amount = &amount
	}
	return callback, nil
}

type billingFixture struct {
	businesses    *fakeBusinessRepo
	plans         *fakePlanRepo
	payments      *fakePaymentRepo
	subscriptions *fakeSubscriptionRepo
	promos        *fakePromoRepo
	events        *fakeAuditRepo
	gateway       *stubGateway
	subscription  *SubscriptionService
	payment       *PaymentService
	businessID    uuid.UUID
	ownerID       uuid.UUID
	quarterly     *billing.Plan
	now           time.Time
}

func newBillingFixture(t *testing.T, promoCodes ...*billing.PromoCode) *billingFixture {
	t.Helper()
	now := time.Date(2026, 8, 4, 9, 0, 0, 0, time.UTC)
	businessID, ownerID := uuid.New(), uuid.New()
	businesses := newFakeBusinessRepo(&business.Business{
		ID: businessID, OwnerID: ownerID, Slug: "billing-fixture",
		Status: business.StatusActive, Published: false, Timezone: "Asia/Tehran",
	})

	quarterly := &billing.Plan{
		ID: uuid.New(), Code: "QUARTERLY", Name: "سه‌ماهه", PriceRials: 13500000,
		Currency: billing.CurrencyIRR, DurationDays: 90, Active: true, SortOrder: 2,
	}
	retired := &billing.Plan{
		ID: uuid.New(), Code: "LEGACY", Name: "retired", PriceRials: 1, Currency: billing.CurrencyIRR,
		DurationDays: 30, Active: false, SortOrder: 9,
	}
	plans := newFakePlanRepo(quarterly, retired)
	payments := newFakePaymentRepo()
	subscriptions := &fakeSubscriptionRepo{}
	promos := newFakePromoRepo(subscriptions, promoCodes...)
	events := &fakeAuditRepo{}
	pinned := clock.Fixed(now)

	auditSvc := NewAuditService(events, pinned)
	subscriptionSvc := NewSubscriptionService(plans, subscriptions, promos, businesses, auditSvc, pinned)
	gateway := newStubGateway("gateway-secret")
	paymentSvc := NewPaymentService(payments, PaymentDependencies{
		Plans: plans, Businesses: businesses, Subscriptions: subscriptionSvc,
		Gateway: gateway, CallbackURL: "https://hora.test/api/v1/payments/webhook",
		Audit: auditSvc, Now: pinned,
	})

	return &billingFixture{
		businesses: businesses, plans: plans, payments: payments, subscriptions: subscriptions,
		promos: promos, events: events, gateway: gateway,
		subscription: subscriptionSvc, payment: paymentSvc,
		businessID: businessID, ownerID: ownerID, quarterly: quarterly, now: now,
	}
}

// webhook builds a verified gateway notification for a reference.
func (f *billingFixture) webhook(reference, status string, amount int64) WebhookRequest {
	form := url.Values{}
	form.Set("reference", reference)
	form.Set("status", status)
	if amount > 0 {
		form.Set("amount", formatInt(amount))
	}
	return WebhookRequest{Form: form, Token: "gateway-secret"}
}

func formatInt(value int64) string {
	if value == 0 {
		return "0"
	}
	digits := []byte{}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

func TestPlanPricesComeFromTheServer(t *testing.T) {
	f := newBillingFixture(t)
	plans, err := f.subscription.ListPlans(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// The retired plan is not on sale.
	if len(plans) != 1 || plans[0].Code != "QUARTERLY" {
		t.Fatalf("expected only the active plan, got %+v", plans)
	}

	result, err := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "quarterly", IdempotencyKey: "co-1",
	})
	if err != nil {
		t.Fatalf("checkout: %v", err)
	}
	if result.Payment.AmountRial != f.quarterly.PriceRials || result.Payment.Currency != billing.CurrencyIRR {
		t.Fatalf("the amount must come from the plan, got %d %s", result.Payment.AmountRial, result.Payment.Currency)
	}
	if result.RedirectURL == "" || result.Payment.Status != billing.PaymentPending {
		t.Fatalf("unexpected checkout result: %+v", result)
	}
}

func TestCheckoutRefusesARetiredPlan(t *testing.T) {
	f := newBillingFixture(t)
	_, err := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "LEGACY", IdempotencyKey: "co-retired",
	})
	if apperror.CodeOf(err) != "PLAN_NOT_AVAILABLE" {
		t.Fatalf("expected PLAN_NOT_AVAILABLE, got %v", err)
	}
}

func TestCheckoutRejectsAnotherOwner(t *testing.T) {
	f := newBillingFixture(t)
	_, err := f.payment.StartCheckout(context.Background(), ownerActor(uuid.New()), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "QUARTERLY", IdempotencyKey: "co-intruder",
	})
	if apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected another owner to be refused, got %v", err)
	}
}

func TestCheckoutIsIdempotent(t *testing.T) {
	f := newBillingFixture(t)
	input := CheckoutInput{BusinessID: f.businessID, PlanCode: "QUARTERLY", IdempotencyKey: "same-key"}

	first, err := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", input)
	if err != nil || first.Replayed {
		t.Fatalf("first checkout: err=%v replayed=%v", err, first.Replayed)
	}
	second, err := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", input)
	if err != nil {
		t.Fatalf("repeated checkout: %v", err)
	}
	if !second.Replayed || second.Payment.ID != first.Payment.ID {
		t.Fatalf("a repeated key must return the first checkout, got %+v", second)
	}
}

func TestCheckoutRequiresAnIdempotencyKey(t *testing.T) {
	f := newBillingFixture(t)
	_, err := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "QUARTERLY",
	})
	if apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("expected a validation error without a key, got %v", err)
	}
}

func TestSuccessfulWebhookGrantsExactlyOneSubscription(t *testing.T) {
	f := newBillingFixture(t)
	checkout, err := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "QUARTERLY", IdempotencyKey: "co-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	reference := checkout.Payment.ProviderReference

	result, err := f.payment.HandleWebhook(context.Background(), f.webhook(reference, "OK", f.quarterly.PriceRials))
	if err != nil {
		t.Fatalf("webhook: %v", err)
	}
	if !result.Applied || result.Status != billing.PaymentSucceeded || result.Subscription == nil {
		t.Fatalf("unexpected result: %+v", result)
	}
	if result.Subscription.Source != billing.SourcePayment {
		t.Fatalf("expected a payment-sourced subscription, got %s", result.Subscription.Source)
	}
	wantEnd := f.now.Add(90 * 24 * time.Hour)
	if !result.Subscription.EndsAt.Equal(wantEnd) {
		t.Fatalf("expected the term to end at %s, got %s", wantEnd, result.Subscription.EndsAt)
	}

	// A replayed success must not create a second subscription.
	for attempt := 0; attempt < 3; attempt++ {
		replay, err := f.payment.HandleWebhook(context.Background(), f.webhook(reference, "OK", f.quarterly.PriceRials))
		if err != nil {
			t.Fatalf("replay %d: %v", attempt, err)
		}
		if replay.Applied {
			t.Fatal("a replayed notification must not settle the payment again")
		}
		if replay.Subscription == nil || replay.Subscription.ID != result.Subscription.ID {
			t.Fatalf("a replay must report the original subscription, got %+v", replay.Subscription)
		}
	}
	if len(f.subscriptions.items) != 1 {
		t.Fatalf("expected exactly one subscription, got %d", len(f.subscriptions.items))
	}
}

func TestWebhookRejectsAnUnverifiedNotification(t *testing.T) {
	f := newBillingFixture(t)
	checkout, _ := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "QUARTERLY", IdempotencyKey: "co-1",
	})
	request := f.webhook(checkout.Payment.ProviderReference, "OK", f.quarterly.PriceRials)
	request.Token = "not-the-secret"

	if _, err := f.payment.HandleWebhook(context.Background(), request); apperror.CodeOf(err) != billing.CodeWebhookUnverified {
		t.Fatalf("expected PAYMENT_WEBHOOK_INVALID, got %v", err)
	}
	if len(f.subscriptions.items) != 0 {
		t.Fatal("an unverified notification must grant nothing")
	}
}

// TestWebhookRejectsATamperedAmount is the guard against buying a year for the
// price of a month by editing what the gateway reports.
func TestWebhookRejectsATamperedAmount(t *testing.T) {
	f := newBillingFixture(t)
	checkout, _ := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "QUARTERLY", IdempotencyKey: "co-1",
	})
	_, err := f.payment.HandleWebhook(context.Background(), f.webhook(checkout.Payment.ProviderReference, "OK", 1000))
	if apperror.CodeOf(err) != billing.CodeAmountMismatch {
		t.Fatalf("expected PAYMENT_AMOUNT_MISMATCH, got %v", err)
	}
	if len(f.subscriptions.items) != 0 {
		t.Fatal("a mismatched amount must grant nothing")
	}
}

func TestFailedWebhookClosesThePaymentWithoutGranting(t *testing.T) {
	f := newBillingFixture(t)
	checkout, _ := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "QUARTERLY", IdempotencyKey: "co-1",
	})
	result, err := f.payment.HandleWebhook(context.Background(), f.webhook(checkout.Payment.ProviderReference, "NOK", 0))
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != billing.PaymentFailed || result.Subscription != nil {
		t.Fatalf("unexpected result: %+v", result)
	}
	if len(f.subscriptions.items) != 0 {
		t.Fatal("a failed payment must grant nothing")
	}
}

// TestConcurrentWebhookDeliveriesGrantOneSubscription is the race the gateway
// actually produces when it retries a notification it thinks was lost.
func TestConcurrentWebhookDeliveriesGrantOneSubscription(t *testing.T) {
	f := newBillingFixture(t)
	checkout, _ := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "QUARTERLY", IdempotencyKey: "co-1",
	})
	request := f.webhook(checkout.Payment.ProviderReference, "OK", f.quarterly.PriceRials)

	const attempts = 8
	var wg sync.WaitGroup
	applied := make([]bool, attempts)
	for index := 0; index < attempts; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			result, err := f.payment.HandleWebhook(context.Background(), request)
			if err == nil {
				applied[slot] = result.Applied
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
		t.Fatalf("exactly one delivery must settle the payment, got %d", settled)
	}
	if len(f.subscriptions.items) != 1 {
		t.Fatalf("expected exactly one subscription, got %d", len(f.subscriptions.items))
	}
}

func TestAdminGrantsAFixedNinetyDayTerm(t *testing.T) {
	f := newBillingFixture(t)
	adminID := uuid.New()
	subscription, err := f.subscription.Grant(context.Background(), adminActor(adminID), "ADMIN", f.businessID, GrantInput{
		DurationDays: 90, Reason: "پشتیبانی",
	})
	if err != nil {
		t.Fatalf("grant: %v", err)
	}
	if subscription.Source != billing.SourceAdmin {
		t.Fatalf("expected an admin-sourced term, got %s", subscription.Source)
	}
	if subscription.GrantedBy == nil || *subscription.GrantedBy != adminID {
		t.Fatal("the grant must record the admin behind it")
	}
	if got := subscription.EndsAt.Sub(subscription.StartsAt); got != 90*24*time.Hour {
		t.Fatalf("expected a 90 day term, got %s", got)
	}
	if !f.events.has(audit.ActionSubscriptionGranted) {
		t.Fatalf("a grant must be audited, trail was %v", f.events.actions())
	}
}

func TestOnlyAdminsCanGrantASubscription(t *testing.T) {
	f := newBillingFixture(t)
	_, err := f.subscription.Grant(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, GrantInput{
		DurationDays: 90,
	})
	if apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected an owner to be refused, got %v", err)
	}
}

// TestGrantExtendsAnExistingTerm proves a renewal stacks rather than throwing
// away days the business already holds.
func TestGrantExtendsAnExistingTerm(t *testing.T) {
	f := newBillingFixture(t)
	adminID := uuid.New()
	first, err := f.subscription.Grant(context.Background(), adminActor(adminID), "ADMIN", f.businessID, GrantInput{DurationDays: 30})
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.subscription.Grant(context.Background(), adminActor(adminID), "ADMIN", f.businessID, GrantInput{DurationDays: 30})
	if err != nil {
		t.Fatal(err)
	}
	if !second.StartsAt.Equal(first.EndsAt) {
		t.Fatalf("expected the second term to start where the first ends, got %s vs %s", second.StartsAt, first.EndsAt)
	}
}

func promoCode(code string, durationDays, maxRedemptions, maxPerUser, maxPerBusiness int) *billing.PromoCode {
	promo := &billing.PromoCode{
		ID: uuid.New(), Code: code, Active: true,
		MaxPerUser: maxPerUser, MaxPerBusiness: maxPerBusiness,
	}
	days := durationDays
	promo.DurationDays = &days
	if maxRedemptions > 0 {
		cap := maxRedemptions
		promo.MaxRedemptions = &cap
	}
	return promo
}

func TestPromoCodeGrantsATerm(t *testing.T) {
	f := newBillingFixture(t, promoCode("WELCOME90", 90, 5, 1, 1))
	result, err := f.subscription.Redeem(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, " welcome90 ")
	if err != nil {
		t.Fatalf("redeem: %v", err)
	}
	if result.Subscription.Source != billing.SourcePromo {
		t.Fatalf("expected a promo-sourced term, got %s", result.Subscription.Source)
	}
	if got := result.Subscription.EndsAt.Sub(result.Subscription.StartsAt); got != 90*24*time.Hour {
		t.Fatalf("expected a 90 day term, got %s", got)
	}
	if !f.events.has(audit.ActionPromoRedeemed) {
		t.Fatalf("a redemption must be audited, trail was %v", f.events.actions())
	}
}

func TestPromoCodeCannotBeUsedTwiceByOneBusiness(t *testing.T) {
	f := newBillingFixture(t, promoCode("ONEPER", 30, 10, 5, 1))
	if _, err := f.subscription.Redeem(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, "ONEPER"); err != nil {
		t.Fatal(err)
	}
	_, err := f.subscription.Redeem(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, "ONEPER")
	if apperror.CodeOf(err) != billing.CodePromoAlready {
		t.Fatalf("expected PROMO_ALREADY_REDEEMED, got %v", err)
	}
}

func TestExpiredPromoCodeIsRefused(t *testing.T) {
	expired := promoCode("OLDCODE", 30, 10, 1, 1)
	past := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	expired.ExpiresAt = &past
	f := newBillingFixture(t, expired)

	_, err := f.subscription.Redeem(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, "OLDCODE")
	if apperror.CodeOf(err) != billing.CodePromoExpired {
		t.Fatalf("expected PROMO_EXPIRED, got %v", err)
	}
}

func TestUnknownPromoCodeReportsAStableCode(t *testing.T) {
	f := newBillingFixture(t)
	_, err := f.subscription.Redeem(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, "NOPE")
	if apperror.CodeOf(err) != billing.CodePromoNotFound {
		t.Fatalf("expected PROMO_NOT_FOUND, got %v", err)
	}
}

func TestPromoCodeRejectsAnotherOwner(t *testing.T) {
	f := newBillingFixture(t, promoCode("WELCOME90", 90, 5, 1, 1))
	_, err := f.subscription.Redeem(context.Background(), ownerActor(uuid.New()), "BUSINESS_OWNER", f.businessID, "WELCOME90")
	if apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected another owner to be refused, got %v", err)
	}
}

// TestPromoUsageCapHoldsUnderConcurrency spends the last remaining use from
// several goroutines at once. Only one may win.
func TestPromoUsageCapHoldsUnderConcurrency(t *testing.T) {
	f := newBillingFixture(t, promoCode("LASTONE", 30, 1, 10, 10))

	const attempts = 8
	var wg sync.WaitGroup
	results := make([]error, attempts)
	for index := 0; index < attempts; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			_, results[slot] = f.subscription.Redeem(context.Background(),
				ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, "LASTONE")
		}(index)
	}
	wg.Wait()

	won := 0
	for _, err := range results {
		if err == nil {
			won++
			continue
		}
		if !strings.HasPrefix(apperror.CodeOf(err), "PROMO_") {
			t.Fatalf("a losing redemption must report a promo code, got %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("the usage cap must hold under concurrency, %d redemptions won", won)
	}
}

func TestEntitlementGateReportsSubscriptionRequired(t *testing.T) {
	f := newBillingFixture(t)
	err := f.subscription.RequireActive(context.Background(), f.businessID)
	if apperror.CodeOf(err) != billing.CodeSubscriptionRequired {
		t.Fatalf("expected SUBSCRIPTION_REQUIRED, got %v", err)
	}

	if _, err := f.subscription.Grant(context.Background(), adminActor(uuid.New()), "ADMIN", f.businessID, GrantInput{DurationDays: 30}); err != nil {
		t.Fatal(err)
	}
	if err := f.subscription.RequireActive(context.Background(), f.businessID); err != nil {
		t.Fatalf("a granted term must satisfy the gate: %v", err)
	}
}

func TestSubscriptionViewIsOwnerOnly(t *testing.T) {
	f := newBillingFixture(t)
	if _, err := f.subscription.Get(context.Background(), uuid.New(), "BUSINESS_OWNER", f.businessID); apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected another owner to be refused, got %v", err)
	}
	if _, err := f.subscription.Grant(context.Background(), adminActor(uuid.New()), "ADMIN", f.businessID, GrantInput{DurationDays: 30}); err != nil {
		t.Fatal(err)
	}
	view, err := f.subscription.Get(context.Background(), f.ownerID, "BUSINESS_OWNER", f.businessID)
	if err != nil {
		t.Fatal(err)
	}
	if !view.Entitlement.Active || view.Entitlement.ExpiresAt == nil || len(view.History) != 1 {
		t.Fatalf("unexpected view: %+v", view)
	}
}

// TestGatewayFailureLeavesAVisibleFailedPayment keeps the ledger honest when
// the provider is unreachable.
func TestGatewayFailureLeavesAVisibleFailedPayment(t *testing.T) {
	f := newBillingFixture(t)
	f.gateway.failCheckout = true

	if _, err := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "QUARTERLY", IdempotencyKey: "co-1",
	}); apperror.KindOf(err) != apperror.Unavailable {
		t.Fatalf("expected the gateway failure to surface, got %v", err)
	}
	stored, err := f.payments.ListByBusiness(context.Background(), f.businessID)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored) != 1 || stored[0].Status != billing.PaymentFailed {
		t.Fatalf("expected one failed payment on record, got %+v", stored)
	}
}

func TestPaymentIsReadableOnlyByItsBusiness(t *testing.T) {
	f := newBillingFixture(t)
	checkout, _ := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "QUARTERLY", IdempotencyKey: "co-1",
	})
	if _, err := f.payment.Get(context.Background(), uuid.New(), "BUSINESS_OWNER", checkout.Payment.ID); apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected another owner to be refused, got %v", err)
	}
	if _, err := f.payment.Get(context.Background(), f.ownerID, "BUSINESS_OWNER", checkout.Payment.ID); err != nil {
		t.Fatalf("the owner must be able to read their own payment: %v", err)
	}
}

func TestFinancialActionsAreAudited(t *testing.T) {
	f := newBillingFixture(t)
	checkout, _ := f.payment.StartCheckout(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", CheckoutInput{
		BusinessID: f.businessID, PlanCode: "QUARTERLY", IdempotencyKey: "co-1",
	})
	if _, err := f.payment.HandleWebhook(context.Background(), f.webhook(checkout.Payment.ProviderReference, "OK", f.quarterly.PriceRials)); err != nil {
		t.Fatal(err)
	}
	for _, action := range []audit.Action{
		audit.ActionPaymentStarted, audit.ActionPaymentSucceeded, audit.ActionSubscriptionGranted,
	} {
		if !f.events.has(action) {
			t.Fatalf("expected %s in the trail, got %v", action, f.events.actions())
		}
	}
}

// TestNewServicesWiresTheEntitlementGate is the guard against a future refactor
// leaving publishing or public booking ungated. Both paths depend on an
// optional field, so this checks the wiring itself rather than the behaviour.
func TestNewServicesWiresTheEntitlementGate(t *testing.T) {
	services := NewServices(Repositories{
		Users:         newFakeUserRepo(),
		Businesses:    newFakeBusinessRepo(),
		Services:      &fakeServiceRepo{items: map[uuid.UUID]*service.Service{}},
		Staff:         &fakeStaffRepo{items: map[uuid.UUID]*staff.StaffMember{}},
		Bookings:      &fakeBookingRepo{},
		Plans:         newFakePlanRepo(),
		Payments:      newFakePaymentRepo(),
		Subscriptions: &fakeSubscriptionRepo{},
		Promos:        newFakePromoRepo(&fakeSubscriptionRepo{}),
		AuditEvents:   &fakeAuditRepo{},
	}, nil, nil, nil, Options{Now: clock.Fixed(time.Now())})

	if services.Business.entitlements == nil {
		t.Fatal("publishing must be gated on an active subscription")
	}
	if services.Booking.entitlements == nil {
		t.Fatal("public booking must be gated on an active subscription")
	}
	if services.Business.audit == nil || services.Booking.audit == nil || services.Availability.audit == nil {
		t.Fatal("publish, booking, and availability changes must all be audited")
	}
}

// TestPublishAndPublicBookingAreGated exercises the two gated paths through the
// wired services rather than the gate on its own.
func TestPublishAndPublicBookingAreGated(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, loc)
	businessID, ownerID, serviceID := uuid.New(), uuid.New(), uuid.New()
	businesses := newFakeBusinessRepo(&business.Business{
		ID: businessID, OwnerID: ownerID, Slug: "gated", Status: business.StatusActive,
		Published: true, Timezone: "Asia/Tehran", WeeklyHours: openEveryDay("09:00", "20:00"),
		BookingSettings: defaultSettings(), ThemeColors: business.DefaultThemeColors(),
	})
	subscriptions := &fakeSubscriptionRepo{}
	services := NewServices(Repositories{
		Users:      newFakeUserRepo(),
		Businesses: businesses,
		Services: &fakeServiceRepo{items: map[uuid.UUID]*service.Service{
			serviceID: {ID: serviceID, BusinessID: businessID, Name: "Haircut", DurationMinutes: 60, Active: true},
		}},
		Staff:         &fakeStaffRepo{items: map[uuid.UUID]*staff.StaffMember{}},
		Bookings:      &fakeBookingRepo{items: map[uuid.UUID]*booking.Booking{}},
		Plans:         newFakePlanRepo(),
		Payments:      newFakePaymentRepo(),
		Subscriptions: subscriptions,
		Promos:        newFakePromoRepo(subscriptions),
		AuditEvents:   &fakeAuditRepo{},
	}, nil, nil, nil, Options{Now: clock.Fixed(now)})

	_, err := services.Business.SetPublished(context.Background(), ownerActor(ownerID), "BUSINESS_OWNER", businessID, true)
	if apperror.CodeOf(err) != billing.CodeSubscriptionRequired {
		t.Fatalf("publishing without a subscription must be refused, got %v", err)
	}

	_, err = services.Booking.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: businessID, ServiceID: serviceID,
		StartTime:    time.Date(2026, 8, 4, 10, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if apperror.CodeOf(err) != billing.CodeSubscriptionRequired {
		t.Fatalf("public booking without a subscription must be refused, got %v", err)
	}

	// The same paths succeed once an admin grants access.
	if _, err := services.Subscription.Grant(context.Background(), adminActor(uuid.New()), "ADMIN", businessID, GrantInput{DurationDays: 30}); err != nil {
		t.Fatal(err)
	}
	if _, err := services.Business.SetPublished(context.Background(), ownerActor(ownerID), "BUSINESS_OWNER", businessID, true); err != nil {
		t.Fatalf("publishing with a subscription must succeed: %v", err)
	}
	if _, err := services.Booking.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: businessID, ServiceID: serviceID,
		StartTime:    time.Date(2026, 8, 4, 10, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	}); err != nil {
		t.Fatalf("public booking with a subscription must succeed: %v", err)
	}
}

// TestUnpublishNeverNeedsASubscription lets a business whose term lapsed still
// take its page down.
func TestUnpublishNeverNeedsASubscription(t *testing.T) {
	businessID, ownerID := uuid.New(), uuid.New()
	businesses := newFakeBusinessRepo(&business.Business{
		ID: businessID, OwnerID: ownerID, Slug: "lapsed", Status: business.StatusActive, Published: true,
	})
	subscriptions := &fakeSubscriptionRepo{}
	services := NewServices(Repositories{
		Users:         newFakeUserRepo(),
		Businesses:    businesses,
		Services:      &fakeServiceRepo{items: map[uuid.UUID]*service.Service{}},
		Staff:         &fakeStaffRepo{items: map[uuid.UUID]*staff.StaffMember{}},
		Bookings:      &fakeBookingRepo{},
		Plans:         newFakePlanRepo(),
		Payments:      newFakePaymentRepo(),
		Subscriptions: subscriptions,
		Promos:        newFakePromoRepo(subscriptions),
		AuditEvents:   &fakeAuditRepo{},
	}, nil, nil, nil, Options{Now: clock.Fixed(time.Now())})

	updated, err := services.Business.SetPublished(context.Background(), ownerActor(ownerID), "BUSINESS_OWNER", businessID, false)
	if err != nil {
		t.Fatalf("unpublishing must not need a subscription: %v", err)
	}
	if updated.Published {
		t.Fatal("expected the business to be unpublished")
	}
}
