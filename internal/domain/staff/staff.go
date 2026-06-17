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
	ID                 uuid.UUID              `json:"id"`
	BusinessID         uuid.UUID              `json:"business_id"`
	UserID             *uuid.UUID             `json:"user_id,omitempty"`
	Name               string                 `json:"name"`
	Bio                string                 `json:"bio"`
	Active             bool                   `json:"active"`
	AssignedServiceIDs []uuid.UUID            `json:"assigned_service_ids"`
	WorkingHours       []common.WorkingPeriod `json:"working_hours"`
	CreatedAt          time.Time              `json:"created_at"`
	UpdatedAt          time.Time              `json:"updated_at"`
	DeletedAt          *time.Time             `json:"deleted_at,omitempty"`
}

func New(businessID uuid.UUID, userID *uuid.UUID, name, bio string, assigned []uuid.UUID) (*StaffMember, error) {
	if businessID == uuid.Nil {
		return nil, apperror.New(apperror.Invalid, "business id is required")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, apperror.New(apperror.Invalid, "staff name is required")
	}
	now := time.Now().UTC()
	return &StaffMember{
		ID:                 uuid.New(),
		BusinessID:         businessID,
		UserID:             userID,
		Name:               name,
		Bio:                strings.TrimSpace(bio),
		Active:             true,
		AssignedServiceIDs: assigned,
		WorkingHours:       common.DefaultWorkingHours(),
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
}
