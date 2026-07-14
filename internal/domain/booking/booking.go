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

type Booking struct {
	ID            uuid.UUID  `json:"id"`
	CustomerID    *uuid.UUID `json:"customer_id,omitempty"`
	CustomerName  string     `json:"customer_name"`
	CustomerPhone string     `json:"customer_phone"`
	BusinessID    uuid.UUID  `json:"business_id"`
	ServiceID     uuid.UUID  `json:"service_id"`
	StaffID       *uuid.UUID `json:"staff_id,omitempty"`
	StartTime     time.Time  `json:"start_time"`
	EndTime       time.Time  `json:"end_time"`
	Status        Status     `json:"status"`
	Notes         string     `json:"notes"`
	TrackingToken string     `json:"-"`
	Service       *Reference `json:"service,omitempty"`
	Staff         *Reference `json:"staff,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`
	DeletedAt     *time.Time `json:"deleted_at,omitempty"`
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
	Pagination pagination.Page
}

func New(customerID *uuid.UUID, businessID, serviceID uuid.UUID, staffID *uuid.UUID, start time.Time, durationMinutes int, notes string) (*Booking, error) {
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
	now := time.Now().UTC()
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
		Status:     StatusPending,
		Notes:      strings.TrimSpace(notes),
		CreatedAt:  now,
		UpdatedAt:  now,
	}, nil
}

func NewGuest(businessID, serviceID uuid.UUID, staffID *uuid.UUID, start time.Time, durationMinutes int, name, phone, notes, trackingToken string) (*Booking, error) {
	b, err := New(nil, businessID, serviceID, staffID, start, durationMinutes, notes)
	if err != nil {
		return nil, err
	}
	b.CustomerName = strings.TrimSpace(name)
	b.CustomerPhone = strings.TrimSpace(phone)
	b.TrackingToken = trackingToken
	if b.CustomerName == "" || b.CustomerPhone == "" || b.TrackingToken == "" {
		return nil, apperror.New(apperror.Invalid, "customer name, phone, and tracking token are required")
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

func (b *Booking) Cancel(status Status) error {
	if b.Status != StatusPending && b.Status != StatusConfirmed {
		return apperror.New(apperror.Invalid, "only pending or confirmed bookings can be cancelled")
	}
	if status != StatusCancelledByCustomer && status != StatusCancelledByBusiness {
		return apperror.New(apperror.Invalid, "invalid cancellation status")
	}
	b.Status = status
	b.UpdatedAt = time.Now().UTC()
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

type Repository interface {
	Create(ctx context.Context, booking *Booking) error
	FindByID(ctx context.Context, id uuid.UUID) (*Booking, error)
	UpdateStatus(ctx context.Context, id uuid.UUID, status Status) error
	HasStaffConflict(ctx context.Context, staffID uuid.UUID, start, end time.Time, excludeBookingID *uuid.UUID) (bool, error)
	List(ctx context.Context, filter ListFilter) ([]Booking, int, error)
}
