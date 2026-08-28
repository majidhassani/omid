package httpapi

import (
	"io"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/majid/omid-booking/internal/application"
	"github.com/majid/omid-booking/internal/domain/sms"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// maxWebhookBytes bounds a provider callback. Delivery reports are small; the
// cap only stops an unauthenticated request from buffering something large.
const maxWebhookBytes = 1 << 20

// smsDeliveryWebhook receives provider delivery reports.
//
// The endpoint is public because the provider calls it, so it authenticates the
// request itself: either an HMAC-SHA256 of the raw body in X-Signature, or the
// shared secret in the token query parameter for vendors that cannot sign.
// Applying a report is idempotent, so a retried callback is harmless.
func (h handler) smsDeliveryWebhook(c *gin.Context) {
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

	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		token = strings.TrimSpace(c.GetHeader("X-Webhook-Token"))
	}

	result, err := h.services.SMS.RecordDeliveryReceipts(c.Request.Context(), application.WebhookRequest{
		Body:      body,
		Form:      form,
		Signature: c.GetHeader("X-Signature"),
		Token:     token,
	})
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "delivery receipts recorded", result, nil)
}

// adminListSMS is the operator view of the outbox: delivery state, provider
// error, retry count, and the provider's own message id.
func (h handler) adminListSMS(c *gin.Context) {
	_, role, okActor := actor(c)
	if !okActor {
		return
	}
	filter := sms.ListFilter{Pagination: page(c)}
	if raw := strings.ToUpper(strings.TrimSpace(c.Query("status"))); raw != "" {
		status := sms.Status(raw)
		if !status.Valid() {
			fail(c, apperror.NewField("status", "status must be PENDING, SENT, DELIVERED, FAILED, or CANCELLED"))
			return
		}
		filter.Status = &status
	}
	if raw := strings.ToUpper(strings.TrimSpace(c.Query("template"))); raw != "" {
		template := sms.Template(raw)
		filter.Template = &template
	}
	if raw := strings.TrimSpace(c.Query("business_id")); raw != "" {
		businessID, okQuery := uuidQuery(c, "business_id", true)
		if !okQuery {
			return
		}
		filter.BusinessID = &businessID
	}
	messages, total, err := h.services.SMS.ListOutbox(c.Request.Context(), role, filter)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "sms messages", messages, filter.Pagination.Meta(total))
}
