package application

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/notification"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/sms"
	"github.com/majid/omid-booking/internal/shared/clock"
)

// Notifier records in-app notifications and queues outbound SMS. Every SMS is
// written to the outbox rather than sent inline, so a provider outage can never
// fail or roll back the booking that produced it.
type Notifier struct {
	notifications notification.Repository
	sms           sms.Repository
	maxAttempts   int
	now           clock.Clock
}

func NewNotifier(notifications notification.Repository, outbox sms.Repository, maxAttempts int) *Notifier {
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	return &Notifier{notifications: notifications, sms: outbox, maxAttempts: maxAttempts, now: clock.System}
}

// BookingEvent carries everything the messages need without another lookup.
type BookingEvent struct {
	Business        *business.Business
	Service         *service.Service
	Booking         *booking.Booking
	OwnerPhone      string
	BookingSettings common.BookingSettings
}

func (n *Notifier) BookingCreated(ctx context.Context, event BookingEvent) {
	if n == nil {
		return
	}
	bk := event.Booking
	loc, err := event.Business.Location()
	if err != nil {
		loc = time.UTC
	}
	localStart := bk.StartTime.In(loc)
	when := localStart.Format("2006-01-02 15:04")

	if n.notifications != nil {
		item := &notification.Notification{
			ID:      uuid.New(),
			UserID:  event.Business.OwnerID,
			Type:    "BOOKING_CREATED",
			Title:   "رزرو جدید",
			Message: fmt.Sprintf("رزرو جدید: %s، %s، %s", bk.CustomerName, event.Service.Name, when),
			Data: map[string]any{
				"booking_id": bk.ID.String(),
				"service_id": event.Service.ID.String(),
				"status":     string(bk.Status),
			},
			CreatedAt: n.now.UTC(),
		}
		_ = n.notifications.Create(ctx, item)
	}
	if n.sms == nil {
		return
	}

	n.enqueue(ctx, sms.Message{
		RecipientPhone: event.OwnerPhone,
		Template:       sms.TemplateBookingCreatedOwner,
		Body:           fmt.Sprintf("رزرو جدید %s برای %s در %s", event.Service.Name, bk.CustomerName, when),
		BusinessID:     &event.Business.ID,
		BookingID:      &bk.ID,
		ScheduledAt:    n.now.UTC(),
	})

	// The customer is told straight away that the appointment is final.
	n.enqueue(ctx, sms.Message{
		RecipientPhone: bk.CustomerPhone,
		Template:       sms.TemplateBookingConfirmedCustomer,
		Body: fmt.Sprintf("نوبت شما در %s برای %s در %s قطعی شد",
			event.Business.Name, event.Service.Name, when),
		BusinessID:  &event.Business.ID,
		BookingID:   &bk.ID,
		ScheduledAt: n.now.UTC(),
	})

	if minutes := event.BookingSettings.ReminderMinutesBefore; minutes > 0 {
		remindAt := bk.StartTime.Add(-time.Duration(minutes) * time.Minute)
		if remindAt.After(n.now.Now()) {
			n.enqueue(ctx, sms.Message{
				RecipientPhone: bk.CustomerPhone,
				Template:       sms.TemplateBookingReminder,
				Body: fmt.Sprintf("یادآوری نوبت %s در %s ساعت %s",
					event.Service.Name, event.Business.Name, localStart.Format("15:04")),
				BusinessID:  &event.Business.ID,
				BookingID:   &bk.ID,
				ScheduledAt: remindAt.UTC(),
			})
		}
	}
}

// BookingStatusChanged tells the customer about a cancellation and drops any
// reminder that no longer applies.
func (n *Notifier) BookingStatusChanged(ctx context.Context, bk *booking.Booking) {
	if n == nil || n.sms == nil {
		return
	}
	switch bk.Status {
	case booking.StatusCancelledByBusiness, booking.StatusCancelledByCustomer:
		_ = n.sms.CancelForBooking(ctx, bk.ID, []sms.Template{sms.TemplateBookingReminder})
		if bk.Status == booking.StatusCancelledByBusiness && bk.CustomerPhone != "" {
			n.enqueue(ctx, sms.Message{
				RecipientPhone: bk.CustomerPhone,
				Template:       sms.TemplateBookingCancelled,
				Body:           "نوبت شما لغو شد. برای هماهنگی مجدد با ما تماس بگیرید.",
				BusinessID:     &bk.BusinessID,
				BookingID:      &bk.ID,
				ScheduledAt:    n.now.UTC(),
			})
		}
	case booking.StatusCompleted, booking.StatusNoShow:
		_ = n.sms.CancelForBooking(ctx, bk.ID, []sms.Template{sms.TemplateBookingReminder})
	}
}

// OTP queues a verification code. It is the only message that must reach the
// user quickly, so it is enqueued with a short retry budget.
func (n *Notifier) OTP(ctx context.Context, phone, code string, expiresAt time.Time) {
	if n == nil || n.sms == nil {
		return
	}
	n.enqueue(ctx, sms.Message{
		RecipientPhone: phone,
		Template:       sms.TemplateOTP,
		Body:           fmt.Sprintf("کد ورود هورا: %s", code),
		ScheduledAt:    n.now.UTC(),
		MaxAttempts:    3,
	})
}

func (n *Notifier) enqueue(ctx context.Context, message sms.Message) {
	if message.RecipientPhone == "" {
		return
	}
	now := n.now.UTC()
	message.ID = uuid.New()
	message.Status = sms.StatusPending
	if message.MaxAttempts <= 0 {
		message.MaxAttempts = n.maxAttempts
	}
	if message.ScheduledAt.IsZero() {
		message.ScheduledAt = now
	}
	message.CreatedAt = now
	message.UpdatedAt = now
	// A booking must not queue the same message twice if a retry replays the
	// call that produced it.
	if message.BookingID != nil {
		message.DedupeKey = dedupeKey(message.BookingID.String(), string(message.Template), message.RecipientPhone)
	}
	_ = n.sms.Enqueue(ctx, &message)
}

func dedupeKey(parts ...string) string {
	sum := sha256.Sum256([]byte(fmt.Sprint(parts)))
	return hex.EncodeToString(sum[:16])
}
