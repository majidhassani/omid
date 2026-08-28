package application

import (
	"context"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

// AuditService writes the trail of who changed what.
//
// Recording never fails the operation it describes: an audit write that could
// block a booking or a payment would be worse than a missing line, so Record
// swallows storage errors by design and the caller carries on.
type AuditService struct {
	events audit.Repository
	now    clock.Clock
}

func NewAuditService(events audit.Repository, now clock.Clock) *AuditService {
	return &AuditService{events: events, now: now.Or(clock.System)}
}

// Actor is who performed a change. A public or provider-driven change has no
// user behind it and leaves the id nil.
type Actor struct {
	ID       *uuid.UUID
	Role     user.Role
	ClientIP string
}

// SystemActor labels a change nobody triggered by hand, such as a gateway
// callback settling a payment.
func SystemActor() Actor { return Actor{Role: "SYSTEM"} }

// UserActor labels a change made by a signed-in account.
func UserActor(id uuid.UUID, role user.Role, clientIP string) Actor {
	return Actor{ID: &id, Role: role, ClientIP: clientIP}
}

// Record appends one event.
func (s *AuditService) Record(ctx context.Context, actor Actor, action audit.Action, entityType audit.EntityType,
	entityID, businessID *uuid.UUID, metadata map[string]any) {
	if s == nil || s.events == nil {
		return
	}
	if metadata == nil {
		metadata = map[string]any{}
	}
	_ = s.events.Record(ctx, &audit.Event{
		ID:         uuid.New(),
		ActorID:    actor.ID,
		ActorRole:  string(actor.Role),
		Action:     action,
		EntityType: entityType,
		EntityID:   entityID,
		BusinessID: businessID,
		Metadata:   metadata,
		ClientIP:   actor.ClientIP,
		CreatedAt:  s.now.UTC(),
	})
}

// List is the admin view of the trail.
func (s *AuditService) List(ctx context.Context, actorRole user.Role, filter audit.ListFilter) ([]audit.Event, int, error) {
	if actorRole != user.RoleAdmin {
		return nil, 0, apperror.New(apperror.Forbidden, "admin role required")
	}
	if s == nil || s.events == nil {
		return nil, 0, apperror.New(apperror.Unavailable, "audit logging is not configured")
	}
	if filter.Pagination.PerPage == 0 {
		filter.Pagination = pagination.New(0, 0)
	}
	return s.events.List(ctx, filter)
}

// ListForBusiness is the owner view: the same trail, narrowed to one business
// they are allowed to see.
func (s *AuditService) ListForBusiness(ctx context.Context, businessID uuid.UUID, filter audit.ListFilter) ([]audit.Event, int, error) {
	if s == nil || s.events == nil {
		return nil, 0, apperror.New(apperror.Unavailable, "audit logging is not configured")
	}
	filter.BusinessID = &businessID
	if filter.Pagination.PerPage == 0 {
		filter.Pagination = pagination.New(0, 0)
	}
	return s.events.List(ctx, filter)
}
