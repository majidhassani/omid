package review

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type Status string

const (
	StatusVisible Status = "VISIBLE"
	StatusHidden  Status = "HIDDEN"
)

type Review struct {
	ID         uuid.UUID  `json:"id"`
	BookingID  uuid.UUID  `json:"booking_id"`
	BusinessID uuid.UUID  `json:"business_id"`
	CustomerID uuid.UUID  `json:"customer_id"`
	Rating     int        `json:"rating"`
	Comment    string     `json:"comment"`
	ImageURLs  []string   `json:"image_urls"`
	Status     Status     `json:"status"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	DeletedAt  *time.Time `json:"deleted_at,omitempty"`
}

type ListFilter struct {
	BusinessID *uuid.UUID
	Status     *Status
	MinRating  *int
	// Search matches the review comment.
	Search string
	// Sort names a column and a direction, such as "rating:desc".
	Sort       string
	Pagination pagination.Page
}

func New(b booking.Booking, customerID uuid.UUID, rating int, comment string, imageURLs []string, now time.Time) (*Review, error) {
	if err := CanReview(b, customerID); err != nil {
		return nil, err
	}
	if rating < 1 || rating > 5 {
		return nil, apperror.New(apperror.Invalid, "rating must be between 1 and 5")
	}
	if imageURLs == nil {
		imageURLs = []string{}
	}
	now = now.UTC()
	return &Review{
		ID:         uuid.New(),
		BookingID:  b.ID,
		BusinessID: b.BusinessID,
		CustomerID: customerID,
		Rating:     rating,
		Comment:    strings.TrimSpace(comment),
		ImageURLs:  imageURLs,
		Status:     StatusVisible,
		CreatedAt:  now,
		UpdatedAt:  now,
	}, nil
}

func CanReview(b booking.Booking, customerID uuid.UUID) error {
	if b.CustomerID == nil || *b.CustomerID != customerID {
		return apperror.New(apperror.Forbidden, "only the booking customer can review")
	}
	if b.Status != booking.StatusCompleted {
		return apperror.New(apperror.Invalid, "only completed bookings can be reviewed")
	}
	return nil
}

type Repository interface {
	Create(ctx context.Context, review *Review) error
	FindByBookingID(ctx context.Context, bookingID uuid.UUID) (*Review, error)
	List(ctx context.Context, filter ListFilter) ([]Review, int, error)
	UpdateStatus(ctx context.Context, id uuid.UUID, status Status) error
}
