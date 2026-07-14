package application

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/review"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

func TestReviewServiceRequiresCompletedBooking(t *testing.T) {
	customerID := uuid.New()
	bookingID := uuid.New()
	bookings := &fakeBookingRepo{items: map[uuid.UUID]*booking.Booking{
		bookingID: {ID: bookingID, CustomerID: &customerID, BusinessID: uuid.New(), Status: booking.StatusConfirmed},
	}}
	reviews := &fakeReviewRepo{}
	businesses := &fakeBusinessRepo{items: map[uuid.UUID]*business.Business{}}
	svc := NewReviewService(bookings, reviews, businesses)

	_, err := svc.CreateReview(context.Background(), customerID, CreateReviewInput{BookingID: bookingID, Rating: 5})
	if apperror.KindOf(err) != apperror.Invalid {
		t.Fatalf("expected invalid error, got %v", err)
	}
}

func TestReviewServiceCreatesReviewAndUpdatesRating(t *testing.T) {
	customerID := uuid.New()
	businessID := uuid.New()
	bookingID := uuid.New()
	bookings := &fakeBookingRepo{items: map[uuid.UUID]*booking.Booking{
		bookingID: {
			ID:         bookingID,
			CustomerID: &customerID,
			BusinessID: businessID,
			ServiceID:  uuid.New(),
			StartTime:  time.Now().Add(-2 * time.Hour),
			EndTime:    time.Now().Add(-time.Hour),
			Status:     booking.StatusCompleted,
		},
	}}
	reviews := &fakeReviewRepo{}
	businesses := &fakeBusinessRepo{items: map[uuid.UUID]*business.Business{}}
	svc := NewReviewService(bookings, reviews, businesses)

	rv, err := svc.CreateReview(context.Background(), customerID, CreateReviewInput{BookingID: bookingID, Rating: 5, Comment: "Great"})
	if err != nil {
		t.Fatalf("create review: %v", err)
	}
	if rv.Rating != 5 || reviews.created == nil {
		t.Fatal("expected review to be created")
	}
	if !businesses.ratingUpdated {
		t.Fatal("expected business rating summary to be updated")
	}
}

type fakeReviewRepo struct {
	created   *review.Review
	byBooking map[uuid.UUID]*review.Review
}

func (r *fakeReviewRepo) Create(ctx context.Context, rv *review.Review) error {
	r.created = rv
	return nil
}

func (r *fakeReviewRepo) FindByBookingID(ctx context.Context, bookingID uuid.UUID) (*review.Review, error) {
	if r.byBooking != nil {
		if rv, ok := r.byBooking[bookingID]; ok {
			return rv, nil
		}
	}
	return nil, apperror.New(apperror.NotFound, "review not found")
}

func (r *fakeReviewRepo) List(ctx context.Context, filter review.ListFilter) ([]review.Review, int, error) {
	return nil, 0, nil
}

func (r *fakeReviewRepo) UpdateStatus(ctx context.Context, id uuid.UUID, status review.Status) error {
	return nil
}
