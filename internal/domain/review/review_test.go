package review

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/booking"
)

func TestCanReviewOnlyCompletedOwnBooking(t *testing.T) {
	customerID := uuid.New()
	b := booking.Booking{
		ID:         uuid.New(),
		CustomerID: &customerID,
		BusinessID: uuid.New(),
		ServiceID:  uuid.New(),
		StartTime:  time.Now().Add(-2 * time.Hour),
		EndTime:    time.Now().Add(-time.Hour),
		Status:     booking.StatusCompleted,
	}
	if err := CanReview(b, customerID); err != nil {
		t.Fatalf("expected review to be allowed: %v", err)
	}
	b.Status = booking.StatusConfirmed
	if err := CanReview(b, customerID); err == nil {
		t.Fatal("expected non-completed booking to be rejected")
	}
	b.Status = booking.StatusCompleted
	if err := CanReview(b, uuid.New()); err == nil {
		t.Fatal("expected different customer to be rejected")
	}
}
