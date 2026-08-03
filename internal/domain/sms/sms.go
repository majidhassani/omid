package sms

import (
	"context"
	"time"

	"github.com/google/uuid"
)

type Status string

const (
	StatusPending   Status = "PENDING"
	StatusSent      Status = "SENT"
	StatusFailed    Status = "FAILED"
	StatusCancelled Status = "CANCELLED"
)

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
	BusinessID        *uuid.UUID `json:"business_id,omitempty"`
	BookingID         *uuid.UUID `json:"booking_id,omitempty"`
	DedupeKey         string     `json:"-"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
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
}
