package application

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"net/url"
	"strings"

	"github.com/majid/omid-booking/internal/domain/sms"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

// SMSService is the operator's window onto the outbox and the entry point for
// provider delivery callbacks.
type SMSService struct {
	outbox sms.Repository
	// decoder belongs to the configured vendor. A vendor with no callback API
	// leaves it nil and the webhook endpoint reports callbacks as unavailable.
	decoder sms.ReceiptDecoder
	// provider names the configured vendor, so a callback for a different one
	// cannot touch messages this deployment did not send.
	provider string
	// webhookSecret authenticates callbacks. An empty secret keeps the endpoint
	// closed rather than accepting unauthenticated traffic.
	webhookSecret string
	now           clock.Clock
}

type SMSOptions struct {
	Provider      string
	Decoder       sms.ReceiptDecoder
	WebhookSecret string
	Now           clock.Clock
}

func NewSMSService(outbox sms.Repository, options SMSOptions) *SMSService {
	return &SMSService{
		outbox:        outbox,
		decoder:       options.Decoder,
		provider:      strings.TrimSpace(options.Provider),
		webhookSecret: strings.TrimSpace(options.WebhookSecret),
		now:           options.Now.Or(clock.System),
	}
}

// WebhookRequest is the raw callback as it arrived. Verification runs against
// the untouched body, so it has to be captured before any parsing.
type WebhookRequest struct {
	Body []byte
	// Form is the parsed body for vendors that post form data.
	Form url.Values
	// Signature is the value of the signature header, for vendors that sign.
	Signature string
	// Token is the shared secret carried in the URL or a header, which is all a
	// vendor without request signing can offer.
	Token string
}

// Stable codes for the callback endpoint.
const (
	CodeWebhookNotConfigured = "WEBHOOK_NOT_CONFIGURED"
	CodeWebhookUnverified    = "WEBHOOK_SIGNATURE_INVALID"
)

// DeliveryReceiptResult reports how many of the callback's entries matched a
// message this system actually sent.
type DeliveryReceiptResult struct {
	Received int `json:"received"`
	Applied  int `json:"applied"`
}

// RecordDeliveryReceipts verifies a provider callback and applies every status
// report it carries.
//
// Verification prefers an HMAC-SHA256 over the exact bytes that arrived.
// Kavenegar, the gateway this deployment ships with, does not sign its
// callbacks, so a shared secret compared in constant time is accepted as well;
// both are configured through SMS_WEBHOOK_SECRET and the endpoint stays closed
// until one is set.
//
// Applying a receipt is idempotent: it matches on the provider's own message
// id and re-states a terminal status rather than creating anything, so a
// replayed callback is harmless.
func (s *SMSService) RecordDeliveryReceipts(ctx context.Context, request WebhookRequest) (*DeliveryReceiptResult, error) {
	if s == nil || s.outbox == nil {
		return nil, apperror.New(apperror.Unavailable, "the SMS outbox is not configured")
	}
	if s.webhookSecret == "" || s.decoder == nil {
		return nil, apperror.NewDetailed(apperror.Unavailable, CodeWebhookNotConfigured,
			"delivery callbacks are disabled until an SMS provider and SMS_WEBHOOK_SECRET are configured", nil)
	}
	if !s.verify(request) {
		return nil, apperror.NewDetailed(apperror.Unauthenticated, CodeWebhookUnverified,
			"the callback could not be verified", nil)
	}

	reports, err := s.decoder.DecodeReceipts(request.Body, request.Form)
	if err != nil {
		return nil, apperror.New(apperror.Invalid, err.Error())
	}

	result := &DeliveryReceiptResult{Received: len(reports)}
	now := s.now.UTC()
	for _, report := range reports {
		id := strings.TrimSpace(report.ProviderMessageID)
		if id == "" {
			continue
		}
		receipt := sms.Receipt{
			Provider:          s.provider,
			ProviderMessageID: id,
			ProviderStatus:    report.ProviderStatus,
			Delivered:         report.Outcome == sms.OutcomeDelivered,
			Failed:            report.Outcome == sms.OutcomeFailed,
			At:                now,
		}
		if receipt.Failed {
			receipt.FailureReason = "provider reported " + report.ProviderStatus
		}
		matched, err := s.outbox.ApplyReceipt(ctx, receipt)
		if err != nil {
			return nil, err
		}
		if matched {
			result.Applied++
		}
	}
	return result, nil
}

// verify accepts either an HMAC-SHA256 of the raw body or the shared secret
// itself, both compared in constant time.
func (s *SMSService) verify(request WebhookRequest) bool {
	if signature := strings.TrimSpace(request.Signature); signature != "" {
		signature = strings.ToLower(strings.TrimPrefix(signature, "sha256="))
		mac := hmac.New(sha256.New, []byte(s.webhookSecret))
		mac.Write(request.Body)
		return hmac.Equal([]byte(signature), []byte(hex.EncodeToString(mac.Sum(nil))))
	}
	token := strings.TrimSpace(request.Token)
	if token == "" {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(token), []byte(s.webhookSecret)) == 1
}

// ListOutbox shows delivery status, provider error, and retry count. It is
// admin-only because a message body can carry a verification code.
func (s *SMSService) ListOutbox(ctx context.Context, actorRole user.Role, filter sms.ListFilter) ([]sms.Message, int, error) {
	if actorRole != user.RoleAdmin {
		return nil, 0, apperror.New(apperror.Forbidden, "admin role required")
	}
	if s == nil || s.outbox == nil {
		return nil, 0, apperror.New(apperror.Unavailable, "the SMS outbox is not configured")
	}
	if filter.Pagination.PerPage == 0 {
		filter.Pagination = pagination.New(0, 0)
	}
	return s.outbox.List(ctx, filter)
}
