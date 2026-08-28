package application

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/stats"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
)

// defaultStatsWindow is what a dashboard shows when the caller names no range.
const defaultStatsWindow = 30 * 24 * time.Hour

// maxStatsWindow keeps one request from scanning years of history.
const maxStatsWindow = 366 * 24 * time.Hour

// StatsService serves the owner and superadmin dashboards. Authorization lives
// here; the counting itself is one aggregate query per dashboard.
type StatsService struct {
	repository stats.Repository
	businesses business.Repository
	now        clock.Clock
}

func NewStatsService(repository stats.Repository, businesses business.Repository, now clock.Clock) *StatsService {
	return &StatsService{repository: repository, businesses: businesses, now: now.Or(clock.System)}
}

// ForBusiness is the owner dashboard. Only the owner of the business, or an
// admin, may read it.
func (s *StatsService) ForBusiness(ctx context.Context, actorID uuid.UUID, actorRole user.Role,
	businessID uuid.UUID, from, to *time.Time) (*stats.BusinessSummary, error) {
	if s == nil || s.repository == nil {
		return nil, apperror.New(apperror.Unavailable, "dashboard statistics are not configured")
	}
	b, err := s.businesses.FindByID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if actorRole != user.RoleAdmin && (actorRole != user.RoleBusinessOwner || b.OwnerID != actorID) {
		return nil, apperror.New(apperror.Forbidden, "not allowed to view these statistics")
	}
	now := s.now.UTC()
	start, end, err := statsRange(now, from, to)
	if err != nil {
		return nil, err
	}
	return s.repository.BusinessSummary(ctx, businessID, start, end, now)
}

// ForPlatform is the superadmin dashboard.
func (s *StatsService) ForPlatform(ctx context.Context, actorRole user.Role, from, to *time.Time) (*stats.PlatformSummary, error) {
	if actorRole != user.RoleAdmin {
		return nil, apperror.New(apperror.Forbidden, "admin role required")
	}
	if s == nil || s.repository == nil {
		return nil, apperror.New(apperror.Unavailable, "dashboard statistics are not configured")
	}
	now := s.now.UTC()
	start, end, err := statsRange(now, from, to)
	if err != nil {
		return nil, err
	}
	return s.repository.PlatformSummary(ctx, start, end, now)
}

// statsRange fills in a sensible default window and refuses one so wide it
// would scan the whole history.
func statsRange(now time.Time, from, to *time.Time) (time.Time, time.Time, error) {
	end := now
	if to != nil {
		end = to.UTC()
	}
	start := end.Add(-defaultStatsWindow)
	if from != nil {
		start = from.UTC()
	}
	if !end.After(start) {
		return time.Time{}, time.Time{}, apperror.NewField("to", "to must be after from")
	}
	if end.Sub(start) > maxStatsWindow {
		return time.Time{}, time.Time{}, apperror.NewField("from",
			"the range must not be longer than one year")
	}
	return start, end, nil
}
