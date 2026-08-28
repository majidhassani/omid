package httpapi

import (
	"io"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/application"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// listPlans is the public price list. Prices, currency, and term are server
// owned; nothing a client sends changes them.
func (h handler) listPlans(c *gin.Context) {
	plans, err := h.services.Subscription.ListPlans(c.Request.Context())
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "plans", plans, nil)
}

type checkoutRequest struct {
	BusinessID uuid.UUID  `json:"business_id" binding:"required"`
	PlanCode   string     `json:"plan_code" binding:"max=60"`
	PlanID     *uuid.UUID `json:"plan_id"`
}

// startCheckout registers a payment and returns where to send the customer.
func (h handler) startCheckout(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	var req checkoutRequest
	if !bind(c, &req) {
		return
	}
	result, err := h.services.Payment.StartCheckout(c.Request.Context(), actingUser, role, application.CheckoutInput{
		BusinessID:     req.BusinessID,
		PlanCode:       req.PlanCode,
		PlanID:         req.PlanID,
		IdempotencyKey: c.GetHeader("Idempotency-Key"),
	})
	if err != nil {
		fail(c, err)
		return
	}
	if result.Replayed {
		ok(c, "checkout already started", result, nil)
		return
	}
	created(c, "checkout started", result)
}

func (h handler) getPayment(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	paymentID, okParam := uuidParam(c, "payment_id")
	if !okParam {
		return
	}
	payment, err := h.services.Payment.Get(c.Request.Context(), actorID, role, paymentID)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "payment", payment, nil)
}

// paymentWebhook receives gateway notifications.
//
// The gateway calls it directly, so it carries no bearer token and the adapter
// authenticates the request itself. Settling is idempotent: a replayed success
// notification reports the subscription the first one granted rather than
// granting a second.
func (h handler) paymentWebhook(c *gin.Context) {
	body, err := io.ReadAll(io.LimitReader(c.Request.Body, maxWebhookBytes))
	if err != nil {
		fail(c, apperror.New(apperror.Invalid, "could not read the callback body"))
		return
	}
	form := url.Values{}
	if strings.HasPrefix(c.ContentType(), "application/x-www-form-urlencoded") {
		if parsed, parseErr := url.ParseQuery(string(body)); parseErr == nil {
			form = parsed
		}
	}
	// Gateways that return the customer over a redirect carry their fields in
	// the query string instead of the body.
	for key, values := range c.Request.URL.Query() {
		if _, exists := form[key]; !exists {
			form[key] = values
		}
	}

	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		token = strings.TrimSpace(c.GetHeader("X-Webhook-Token"))
	}
	result, err := h.services.Payment.HandleWebhook(c.Request.Context(), application.WebhookRequest{
		Body:      body,
		Form:      form,
		Signature: c.GetHeader("X-Signature"),
		Token:     token,
	})
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "payment notification handled", result, nil)
}

func (h handler) getSubscription(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	view, err := h.services.Subscription.Get(c.Request.Context(), actorID, role, businessID)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "subscription", view, nil)
}

type redeemPromoRequest struct {
	BusinessID uuid.UUID `json:"business_id" binding:"required"`
	Code       string    `json:"code" binding:"required,max=80"`
}

func (h handler) redeemPromoCode(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	var req redeemPromoRequest
	if !bind(c, &req) {
		return
	}
	result, err := h.services.Subscription.Redeem(c.Request.Context(), actingUser, role, req.BusinessID, req.Code)
	if err != nil {
		fail(c, err)
		return
	}
	created(c, "promo code redeemed", result)
}

type grantSubscriptionRequest struct {
	PlanCode     string `json:"plan_code" binding:"max=60"`
	DurationDays int    `json:"duration_days" binding:"min=0,max=3650"`
	Reason       string `json:"reason" binding:"max=500"`
}

// adminGrantSubscription hands a business a term of access without a payment,
// which is how a 90 day trial or a support gesture is issued.
func (h handler) adminGrantSubscription(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	var req grantSubscriptionRequest
	if !bind(c, &req) {
		return
	}
	subscription, err := h.services.Subscription.Grant(c.Request.Context(), actingUser, role, businessID, application.GrantInput{
		PlanCode:     req.PlanCode,
		DurationDays: req.DurationDays,
		Reason:       req.Reason,
	})
	if err != nil {
		fail(c, err)
		return
	}
	created(c, "subscription granted", subscription)
}

// adminListAuditEvents is the trail of who changed what, filterable the same
// way every other admin listing is.
func (h handler) adminListAuditEvents(c *gin.Context) {
	_, role, okActor := actor(c)
	if !okActor {
		return
	}
	from, to, okRange := dateRange(c)
	if !okRange {
		return
	}
	filter := audit.ListFilter{From: from, To: to, Pagination: page(c)}
	if raw := strings.TrimSpace(c.Query("business_id")); raw != "" {
		businessID, okQuery := uuidQuery(c, "business_id", true)
		if !okQuery {
			return
		}
		filter.BusinessID = &businessID
	}
	if raw := strings.TrimSpace(c.Query("actor_id")); raw != "" {
		actorID, okQuery := uuidQuery(c, "actor_id", true)
		if !okQuery {
			return
		}
		filter.ActorID = &actorID
	}
	if raw := strings.ToUpper(strings.TrimSpace(c.Query("action"))); raw != "" {
		action := audit.Action(raw)
		filter.Action = &action
	}
	if raw := strings.ToUpper(strings.TrimSpace(c.Query("entity_type"))); raw != "" {
		entityType := audit.EntityType(raw)
		filter.EntityType = &entityType
	}
	events, total, err := h.services.Audit.List(c.Request.Context(), role, filter)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "audit events", events, filter.Pagination.Meta(total))
}
