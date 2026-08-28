package application

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// UpdateStaffInput is a partial edit: an omitted field is left alone, and an
// explicitly empty list clears the assignment it names.
type UpdateStaffInput struct {
	Name *string
	Bio  *string
	// Active moves a member between the roster and the archive. Archiving is
	// what a delete request does, so the two paths meet here.
	Active *bool
	// AssignedServiceIDs replaces the whole assignment list when present. An
	// empty, non-nil slice means "can perform every service".
	AssignedServiceIDs []uuid.UUID
	// WeeklyHours replaces the member's own schedule. It is what makes slot
	// generation differ per member.
	WeeklyHours  []common.WeeklyHours
	WorkingHours []common.WorkingPeriod
	UserID       OptionalUUID
}

// UpdateStaff edits a member's profile, their assigned services, and their own
// weekly availability.
func (s *BusinessService) UpdateStaff(ctx context.Context, actor Actor, actorRole user.Role,
	businessID, staffID uuid.UUID, input UpdateStaffInput) (*staff.StaffMember, error) {
	member, err := s.requireStaffOfBusiness(ctx, actor, actorRole, businessID, staffID)
	if err != nil {
		return nil, err
	}

	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" {
			return nil, apperror.NewField("name", "name is required")
		}
		member.Name = name
	}
	if input.Bio != nil {
		member.Bio = strings.TrimSpace(*input.Bio)
	}
	if input.UserID.Set {
		member.UserID = input.UserID.Value
	}
	if input.AssignedServiceIDs != nil {
		if err := s.assertServicesBelongToBusiness(ctx, businessID, input.AssignedServiceIDs); err != nil {
			return nil, err
		}
		member.AssignedServiceIDs = input.AssignedServiceIDs
	}
	weekly, err := resolveWeeklyHours(input.WeeklyHours, input.WorkingHours)
	if err != nil {
		return nil, err
	}
	if weekly != nil {
		member.WeeklyHours = weekly
	}

	now := s.now.UTC()
	archived := false
	if input.Active != nil && *input.Active != member.Active {
		if *input.Active {
			if err := member.Restore(now); err != nil {
				return nil, err
			}
		} else {
			if err := member.Archive(now); err != nil {
				return nil, err
			}
			archived = true
		}
	}
	member.UpdatedAt = now

	if err := s.staff.Update(ctx, member); err != nil {
		return nil, err
	}
	action := audit.ActionStaffUpdated
	if archived {
		action = audit.ActionStaffArchived
	}
	s.audit.Record(ctx, actor, action, audit.EntityStaff, &member.ID, &businessID, map[string]any{
		"name":   member.Name,
		"active": member.Active,
	})
	return s.staff.FindByID(ctx, staffID)
}

// ArchiveStaffResult reports what archiving left behind, so the dashboard can
// tell the owner which appointments still need rehoming.
type ArchiveStaffResult struct {
	Staff *staff.StaffMember `json:"staff"`
	// UpcomingBookings counts the appointments the member still holds. They are
	// deliberately left alone: cancelling somebody else's booking is the
	// owner's decision, not a side effect of tidying the roster.
	UpcomingBookings int `json:"upcoming_bookings"`
}

// ArchiveStaff takes a member off the roster. Nothing is deleted: their past
// and future bookings stay exactly as they were, and they simply stop appearing
// on the public page and in newly generated slots.
func (s *BusinessService) ArchiveStaff(ctx context.Context, actor Actor, actorRole user.Role,
	businessID, staffID uuid.UUID) (*ArchiveStaffResult, error) {
	member, err := s.requireStaffOfBusiness(ctx, actor, actorRole, businessID, staffID)
	if err != nil {
		return nil, err
	}
	now := s.now.UTC()
	upcoming, err := s.staff.CountActiveBookings(ctx, staffID, now)
	if err != nil {
		return nil, err
	}
	if member.Active {
		if err := member.Archive(now); err != nil {
			return nil, err
		}
		if err := s.staff.Update(ctx, member); err != nil {
			return nil, err
		}
		s.audit.Record(ctx, actor, audit.ActionStaffArchived, audit.EntityStaff,
			&member.ID, &businessID, map[string]any{
				"name": member.Name, "upcoming_bookings": upcoming,
			})
	}
	stored, err := s.staff.FindByID(ctx, staffID)
	if err != nil {
		return nil, err
	}
	return &ArchiveStaffResult{Staff: stored, UpcomingBookings: upcoming}, nil
}

func (s *BusinessService) requireStaffOfBusiness(ctx context.Context, actor Actor, actorRole user.Role,
	businessID, staffID uuid.UUID) (*staff.StaffMember, error) {
	actorID := uuid.Nil
	if actor.ID != nil {
		actorID = *actor.ID
	}
	if _, err := s.requireBusinessManager(ctx, actorID, actorRole, businessID); err != nil {
		return nil, err
	}
	member, err := s.staff.FindByID(ctx, staffID)
	if err != nil {
		return nil, err
	}
	// A staff id from another business must read as missing, not as forbidden:
	// the caller has no business knowing it exists.
	if member.BusinessID != businessID {
		return nil, apperror.New(apperror.NotFound, "staff member not found")
	}
	return member, nil
}

func (s *BusinessService) assertServicesBelongToBusiness(ctx context.Context, businessID uuid.UUID, serviceIDs []uuid.UUID) error {
	for _, serviceID := range serviceIDs {
		svc, err := s.services.FindByID(ctx, serviceID)
		if err != nil {
			return err
		}
		if svc.BusinessID != businessID {
			return apperror.NewField("assigned_service_ids", "assigned service does not belong to this business")
		}
	}
	return nil
}
