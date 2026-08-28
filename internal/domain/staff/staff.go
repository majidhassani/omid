package staff

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

type StaffMember struct {
	ID                 uuid.UUID            `json:"id"`
	BusinessID         uuid.UUID            `json:"business_id"`
	UserID             *uuid.UUID           `json:"user_id,omitempty"`
	Name               string               `json:"name"`
	Bio                string               `json:"bio"`
	Active             bool                 `json:"active"`
	AssignedServiceIDs []uuid.UUID          `json:"assigned_service_ids"`
	WeeklyHours        []common.WeeklyHours `json:"weekly_hours"`
	// ArchivedAt records when the member was taken off the roster. Their past
	// bookings stay exactly as they were; only future slots stop being offered.
	ArchivedAt *time.Time `json:"archived_at,omitempty"`
	CreatedAt  time.Time  `json:"created_at"`
	UpdatedAt  time.Time  `json:"updated_at"`
	DeletedAt  *time.Time `json:"deleted_at,omitempty"`
}

// Archive takes a member off the roster without deleting anything. Historic
// bookings keep pointing at them, and they disappear from the public page and
// from slot generation because both only look at active members.
func (s *StaffMember) Archive(now time.Time) error {
	if !s.Active {
		return apperror.New(apperror.Invalid, "staff member is already archived")
	}
	stamp := now.UTC()
	s.Active = false
	s.ArchivedAt = &stamp
	s.UpdatedAt = stamp
	return nil
}

// Restore puts an archived member back on the roster.
func (s *StaffMember) Restore(now time.Time) error {
	if s.Active {
		return apperror.New(apperror.Invalid, "staff member is already active")
	}
	s.Active = true
	s.ArchivedAt = nil
	s.UpdatedAt = now.UTC()
	return nil
}

func New(businessID uuid.UUID, userID *uuid.UUID, name, bio string, assigned []uuid.UUID, now time.Time) (*StaffMember, error) {
	if businessID == uuid.Nil {
		return nil, apperror.New(apperror.Invalid, "business id is required")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, apperror.New(apperror.Invalid, "staff name is required")
	}
	now = now.UTC()
	return &StaffMember{
		ID:                 uuid.New(),
		BusinessID:         businessID,
		UserID:             userID,
		Name:               name,
		Bio:                strings.TrimSpace(bio),
		Active:             true,
		AssignedServiceIDs: assigned,
		WeeklyHours:        common.DefaultWeeklyHours(),
		CreatedAt:          now,
		UpdatedAt:          now,
	}, nil
}

func (s StaffMember) CanPerform(serviceID uuid.UUID) bool {
	if len(s.AssignedServiceIDs) == 0 {
		return true
	}
	for _, id := range s.AssignedServiceIDs {
		if id == serviceID {
			return true
		}
	}
	return false
}

type Repository interface {
	Create(ctx context.Context, staff *StaffMember) error
	Update(ctx context.Context, staff *StaffMember) error
	FindByID(ctx context.Context, id uuid.UUID) (*StaffMember, error)
	ListByBusiness(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]StaffMember, error)
	// CountActiveBookings reports how many future appointments a member still
	// holds, so archiving can warn rather than silently orphan them.
	CountActiveBookings(ctx context.Context, staffID uuid.UUID, from time.Time) (int, error)
}
