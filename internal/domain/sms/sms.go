package sms

import (
	"context"
	"net/url"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type Status string

const (
	StatusPending Status = "PENDING"
	// StatusSent means a provider accepted the message. Whether it reached a
	// handset is only known once a delivery receipt arrives.
	StatusSent      Status = "SENT"
	StatusDelivered Status = "DELIVERED"
	StatusFailed    Status = "FAILED"
	StatusCancelled Status = "CANCELLED"
)

func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusSent, StatusDelivered, StatusFailed, StatusCancelled:
		return true
	default:
		return false
	}
}

// Template names the kind of message so operators can filter the outbox and
// providers can map it onto an approved pattern.
type Template string

const (
	TemplateBookingCreatedOwner      Template = "BOOKING_CREATED_OWNER"
	TemplateBookingConfirmedCustomer Template = "BOOKING_CONFIRMED_CUSTOMER"
	TemplateBookingCancelled         Template = "BOOKING_CANCELLED"
	TemplateBookingReminder          Template = "BOOKING_REMINDER"
	TemplateOTP                      Template = "OTP"
)

// Message is one queued outbound SMS. It is persisted before any provider call
// so a failed send never rolls back the transaction that produced it.
type Message struct {
	ID                uuid.UUID  `json:"id"`
	RecipientPhone    string     `json:"recipient_phone"`
	Template          Template   `json:"template"`
	Body              string     `json:"body"`
	Status            Status     `json:"status"`
	Attempts          int        `json:"attempts"`
	MaxAttempts       int        `json:"max_attempts"`
	ScheduledAt       time.Time  `json:"scheduled_at"`
	SentAt            *time.Time `json:"sent_at,omitempty"`
	LastError         string     `json:"last_error"`
	Provider          string     `json:"provider"`
	ProviderMessageID string     `json:"provider_message_id"`
	// ProviderStatus is the vendor's own last word about the message, kept
	// verbatim so an operator can quote it back to the vendor.
	ProviderStatus string     `json:"provider_status"`
	DeliveredAt    *time.Time `json:"delivered_at,omitempty"`
	BusinessID     *uuid.UUID `json:"business_id,omitempty"`
	BookingID      *uuid.UUID `json:"booking_id,omitempty"`
	DedupeKey      string     `json:"-"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// Outcome is the vendor-neutral reading of a delivery status report.
type Outcome string

const (
	// OutcomeInFlight means the provider has the message but has not reported
	// a final result yet.
	OutcomeInFlight  Outcome = "IN_FLIGHT"
	OutcomeDelivered Outcome = "DELIVERED"
	OutcomeFailed    Outcome = "FAILED"
)

// StatusReport is one entry of a provider delivery callback, already read out
// of whatever payload shape the vendor uses.
type StatusReport struct {
	ProviderMessageID string
	Outcome           Outcome
	// ProviderStatus is the vendor's own wording, kept verbatim so an operator
	// can quote it back to the vendor.
	ProviderStatus string
}

// ReceiptDecoder turns a provider's callback payload into status reports. A
// vendor with no callback API simply does not implement it, and the webhook
// endpoint then reports that callbacks are unavailable.
type ReceiptDecoder interface {
	DecodeReceipts(body []byte, form url.Values) ([]StatusReport, error)
}

// Receipt is what the outbox stores for one status report.
type Receipt struct {
	Provider          string
	ProviderMessageID string
	ProviderStatus    string
	Delivered         bool
	Failed            bool
	FailureReason     string
	At                time.Time
}

// ListFilter narrows the outbox for the operator view.
type ListFilter struct {
	Status     *Status
	Template   *Template
	BusinessID *uuid.UUID
	Pagination pagination.Page
}

// Result is what a provider reports back for a single send attempt.
type Result struct {
	Provider          string
	ProviderMessageID string
}

// Provider is the seam an SMS vendor plugs into. Implementations must be safe
// for concurrent use and should return an error rather than panic so the
// dispatcher can retry.
type Provider interface {
	// Name identifies the provider in the outbox and in logs.
	Name() string
	Send(ctx context.Context, phone, body string) (Result, error)
}

type Repository interface {
	Enqueue(ctx context.Context, message *Message) error
	// ClaimDue locks up to limit messages that are ready to send, so several
	// dispatchers can share one queue.
	ClaimDue(ctx context.Context, now time.Time, limit int) ([]Message, error)
	MarkSent(ctx context.Context, id uuid.UUID, result Result, at time.Time) error
	// MarkFailed records the provider error and either reschedules the message
	// or gives up once max attempts are reached.
	MarkFailed(ctx context.Context, id uuid.UUID, reason string, retryAt *time.Time) error
	CancelForBooking(ctx context.Context, bookingID uuid.UUID, templates []Template) error
	ListByBooking(ctx context.Context, bookingID uuid.UUID) ([]Message, error)
	// ApplyReceipt records what a provider callback said about a message it
	// accepted earlier. It reports false when no message matches, so a replayed
	// or forged callback changes nothing.
	ApplyReceipt(ctx context.Context, receipt Receipt) (bool, error)
	List(ctx context.Context, filter ListFilter) ([]Message, int, error)
}
