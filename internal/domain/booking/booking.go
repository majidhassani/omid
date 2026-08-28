package booking

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type Status string

const (
	StatusPending             Status = "PENDING"
	StatusConfirmed           Status = "CONFIRMED"
	StatusCancelledByCustomer Status = "CANCELLED_BY_CUSTOMER"
	StatusCancelledByBusiness Status = "CANCELLED_BY_BUSINESS"
	StatusCompleted           Status = "COMPLETED"
	StatusNoShow              Status = "NO_SHOW"
)

// Source records how a booking reached the system. Manual bookings are taken
// by the owner over the phone or in person and skip the online acceptance
// window that applies to the public page.
type Source string

const (
	SourceOnline   Source = "ONLINE"
	SourceCustomer Source = "CUSTOMER"
	SourceManual   Source = "MANUAL"
)

type Booking struct {
	ID             uuid.UUID  `json:"id"`
	CustomerID     *uuid.UUID `json:"customer_id,omitempty"`
	CustomerName   string     `json:"customer_name"`
	CustomerPhone  string     `json:"customer_phone"`
	BusinessID     uuid.UUID  `json:"business_id"`
	ServiceID      uuid.UUID  `json:"service_id"`
	StaffID        *uuid.UUID `json:"staff_id,omitempty"`
	StartTime      time.Time  `json:"start_time"`
	EndTime        time.Time  `json:"end_time"`
	Status         Status     `json:"status"`
	Source         Source     `json:"source"`
	Notes          string     `json:"notes"`
	TrackingToken  string     `json:"-"`
	IdempotencyKey string     `json:"-"`
	Service        *Reference `json:"service,omitempty"`
	Staff          *Reference `json:"staff,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
	DeletedAt      *time.Time `json:"deleted_at,omitempty"`
}

type Reference struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

type ListFilter struct {
	CustomerID *uuid.UUID
	BusinessID *uuid.UUID
	StaffID    *uuid.UUID
	From       *time.Time
	To         *time.Time
	Status     *Status
	Source     *Source
	// Search matches the customer name or phone.
	Search string
	// Sort names a column and a direction, such as "start_time:asc".
	Sort       string
	Pagination pagination.Page
}

// New builds a booking for a signed-in customer. The caller passes the current
// instant so the whole request path shares one clock and a test never depends
// on the date it runs on.
func New(customerID *uuid.UUID, businessID, serviceID uuid.UUID, staffID *uuid.UUID, start time.Time, durationMinutes int, notes string, now time.Time) (*Booking, error) {
	if businessID == uuid.Nil || serviceID == uuid.Nil {
		return nil, apperror.New(apperror.Invalid, "business and service ids are required")
	}
	if durationMinutes <= 0 {
		return nil, apperror.New(apperror.Invalid, "service duration must be positive")
	}
	start = start.UTC()
	end := start.Add(time.Duration(durationMinutes) * time.Minute)
	if err := ValidateServiceDuration(start, end, durationMinutes); err != nil {
		return nil, err
	}
	now = now.UTC()
	if !start.After(now) {
		return nil, apperror.New(apperror.Invalid, "booking start time must be in the future")
	}
	return &Booking{
		ID:         uuid.New(),
		CustomerID: customerID,
		BusinessID: businessID,
		ServiceID:  serviceID,
		StaffID:    staffID,
		StartTime:  start,
		EndTime:    end,
		Status:     StatusConfirmed,
		Source:     SourceCustomer,
		Notes:      strings.TrimSpace(notes),
		CreatedAt:  now,
		UpdatedAt:  now,
	}, nil
}

// NewGuest creates a booking made from the public page. It is confirmed on the
// spot: the owner never has to approve it, and the slot becomes unavailable to
// everyone else as soon as it is stored.
func NewGuest(businessID, serviceID uuid.UUID, staffID *uuid.UUID, start time.Time, durationMinutes int, name, phone, notes, trackingToken string, now time.Time) (*Booking, error) {
	b, err := New(nil, businessID, serviceID, staffID, start, durationMinutes, notes, now)
	if err != nil {
		return nil, err
	}
	b.Source = SourceOnline
	b.CustomerName = strings.TrimSpace(name)
	b.CustomerPhone = strings.TrimSpace(phone)
	b.TrackingToken = trackingToken
	if b.CustomerName == "" || b.CustomerPhone == "" || b.TrackingToken == "" {
		return nil, apperror.New(apperror.Invalid, "customer name, phone, and tracking token are required")
	}
	return b, nil
}

// NewManual creates a booking the owner took by phone or in person.
func NewManual(businessID, serviceID uuid.UUID, staffID *uuid.UUID, start time.Time, durationMinutes int, name, phone, notes, idempotencyKey string, now time.Time) (*Booking, error) {
	b, err := New(nil, businessID, serviceID, staffID, start, durationMinutes, notes, now)
	if err != nil {
		return nil, err
	}
	b.Source = SourceManual
	b.CustomerName = strings.TrimSpace(name)
	b.CustomerPhone = strings.TrimSpace(phone)
	b.IdempotencyKey = strings.TrimSpace(idempotencyKey)
	if b.CustomerName == "" || b.CustomerPhone == "" {
		return nil, apperror.New(apperror.Invalid, "customer name and phone are required")
	}
	return b, nil
}

func ValidateServiceDuration(start, end time.Time, durationMinutes int) error {
	if start.IsZero() || end.IsZero() {
		return apperror.New(apperror.Invalid, "start and end time are required")
	}
	if !end.After(start) {
		return apperror.New(apperror.Invalid, "booking end time must be after start time")
	}
	actual := int(end.Sub(start).Minutes())
	if actual != durationMinutes {
		return apperror.New(apperror.Invalid, "booking duration must match service duration")
	}
	return nil
}

func Overlaps(existingStart, existingEnd, start, end time.Time) bool {
	return existingStart.Before(end) && existingEnd.After(start)
}

func (b *Booking) Cancel(status Status, now time.Time) error {
	if b.Status != StatusPending && b.Status != StatusConfirmed {
		return apperror.New(apperror.Invalid, "only pending or confirmed bookings can be cancelled")
	}
	if status != StatusCancelledByCustomer && status != StatusCancelledByBusiness {
		return apperror.New(apperror.Invalid, "invalid cancellation status")
	}
	b.Status = status
	b.UpdatedAt = now.UTC()
	return nil
}

func (s Status) Valid() bool {
	switch s {
	case StatusPending, StatusConfirmed, StatusCompleted, StatusCancelledByCustomer, StatusCancelledByBusiness, StatusNoShow:
		return true
	default:
		return false
	}
}

// Guard carries the invariants the database has to enforce while a booking is
// inserted. The application checks them too, but only the repository runs its
// check inside the transaction that writes the row, which is what makes two
// concurrent requests for the same slot impossible.
type Guard struct {
	// GapMinutes is the minimum distance between the end of one appointment
	// and the start of the next. Zero means back-to-back bookings are allowed.
	GapMinutes int
}

type Repository interface {
	Create(ctx context.Context, booking *Booking, guard Guard) error
	FindByID(ctx context.Context, id uuid.UUID) (*Booking, error)
	FindByIdempotencyKey(ctx context.Context, businessID uuid.UUID, key string) (*Booking, error)
	UpdateStatus(ctx context.Context, id uuid.UUID, status Status) error
	// ListActiveBetween returns the bookings that still occupy time in a range,
	// so a whole day of slots can be generated with one query.
	ListActiveBetween(ctx context.Context, businessID uuid.UUID, from, to time.Time) ([]Booking, error)
	List(ctx context.Context, filter ListFilter) ([]Booking, int, error)
}
