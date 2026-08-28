package application

import (
	"context"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
)

// AvailabilityService owns the single source of truth for when a business can
// be booked, and is the only place that turns that schedule into slots.
type AvailabilityService struct {
	businesses business.Repository
	services   service.Repository
	staff      staff.Repository
	bookings   booking.Repository
	audit      *AuditService
	now        clock.Clock
}

func NewAvailabilityService(businesses business.Repository, services service.Repository, staffRepo staff.Repository, bookings booking.Repository) *AvailabilityService {
	return &AvailabilityService{businesses: businesses, services: services, staff: staffRepo, bookings: bookings, now: clock.System}
}

type Slot struct {
	StartTime time.Time  `json:"start_time"`
	EndTime   time.Time  `json:"end_time"`
	StaffID   *uuid.UUID `json:"staff_id,omitempty"`
}

// Get returns the schedule for an owner, optionally narrowed to a date range.
func (s *AvailabilityService) Get(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID, from, to *time.Time) (*common.Availability, error) {
	if _, err := s.requireManager(ctx, actorID, actorRole, businessID); err != nil {
		return nil, err
	}
	return s.businesses.LoadAvailability(ctx, businessID, from, to)
}

// Replace validates and stores the whole schedule. Validation runs before any
// write, so an invalid part leaves the stored schedule untouched.
func (s *AvailabilityService) Replace(ctx context.Context, actor Actor, actorRole user.Role, businessID uuid.UUID, input common.Availability) (*common.Availability, error) {
	actorID := uuid.Nil
	if actor.ID != nil {
		actorID = *actor.ID
	}
	b, err := s.requireManager(ctx, actorID, actorRole, businessID)
	if err != nil {
		return nil, err
	}
	if input.Timezone == "" {
		input.Timezone = b.Timezone
	}
	normalized, err := input.Normalize()
	if err != nil {
		return nil, err
	}
	if err := s.businesses.ReplaceAvailability(ctx, businessID, *normalized); err != nil {
		return nil, err
	}
	s.audit.Record(ctx, actor, audit.ActionAvailabilityReplaced, audit.EntityBusiness,
		&businessID, &businessID, map[string]any{
			"timezone":            normalized.Timezone,
			"date_override_count": len(normalized.DateOverrides),
			"blocked_time_count":  len(normalized.BlockedTimes),
		})
	return s.businesses.LoadAvailability(ctx, businessID, nil, nil)
}

// SetDate replaces the settings of one date, including its whole explicit slot
// list, so the frontend can manage single hours and save them atomically.
func (s *AvailabilityService) SetDate(ctx context.Context, actor Actor, actorRole user.Role, businessID uuid.UUID, date string, override common.DateOverride) (*common.DateOverride, error) {
	actorID := uuid.Nil
	if actor.ID != nil {
		actorID = *actor.ID
	}
	if _, err := s.requireManager(ctx, actorID, actorRole, businessID); err != nil {
		return nil, err
	}
	parsed, err := common.ParseDate(date)
	if err != nil {
		return nil, apperror.NewField("date", "date must use YYYY-MM-DD")
	}
	override.Date = parsed.Format(common.DateLayout)
	normalized, err := common.NormalizeDateOverride(override, "date_override")
	if err != nil {
		return nil, err
	}
	if err := s.businesses.UpsertDateOverride(ctx, businessID, *normalized); err != nil {
		return nil, err
	}
	s.audit.Record(ctx, actor, audit.ActionAvailabilityDateSet, audit.EntityBusiness,
		&businessID, &businessID, map[string]any{
			"date": normalized.Date, "closed": normalized.Closed, "mode": string(normalized.Mode),
		})
	return normalized, nil
}

// DeleteDate removes the exception so the date follows the weekly schedule.
func (s *AvailabilityService) DeleteDate(ctx context.Context, actor Actor, actorRole user.Role, businessID uuid.UUID, date string) error {
	actorID := uuid.Nil
	if actor.ID != nil {
		actorID = *actor.ID
	}
	if _, err := s.requireManager(ctx, actorID, actorRole, businessID); err != nil {
		return err
	}
	parsed, err := common.ParseDate(date)
	if err != nil {
		return apperror.NewField("date", "date must use YYYY-MM-DD")
	}
	removed, err := s.businesses.DeleteDateOverride(ctx, businessID, parsed.Format(common.DateLayout))
	if err != nil {
		return err
	}
	if !removed {
		return apperror.New(apperror.NotFound, "no availability exception exists for this date")
	}
	s.audit.Record(ctx, actor, audit.ActionAvailabilityDateCle, audit.EntityBusiness,
		&businessID, &businessID, map[string]any{"date": parsed.Format(common.DateLayout)})
	return nil
}

// LoadForDate reads only the part of the schedule that a single local date
// needs, which is what slot generation and booking validation work against.
func (s *AvailabilityService) LoadForDate(ctx context.Context, businessID uuid.UUID, date time.Time) (*common.Availability, error) {
	day := date.UTC().Truncate(24 * time.Hour)
	from := day.AddDate(0, 0, -1)
	to := day.AddDate(0, 0, 1)
	return s.businesses.LoadAvailability(ctx, businessID, &from, &to)
}

// Slots lists the bookable start times for one service on one local date. The
// date is a calendar day read in the business timezone; an empty value means
// today there.
//
// The order of resolution is fixed: business timezone, then the date override,
// then the weekly schedule, then blocked times and existing bookings, and
// finally the service duration, appointment gap, minimum notice, and horizon.
func (s *AvailabilityService) Slots(ctx context.Context, businessID, serviceID uuid.UUID, staffID *uuid.UUID, date string) ([]Slot, error) {
	b, err := s.businesses.FindByID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if b.Status != business.StatusActive {
		return nil, apperror.New(apperror.Invalid, "business is not active")
	}
	svc, err := s.services.FindByID(ctx, serviceID)
	if err != nil {
		return nil, err
	}
	if svc.BusinessID != businessID || !svc.Active {
		return nil, apperror.New(apperror.Invalid, "service is not available for this business")
	}
	loc, err := b.Location()
	if err != nil {
		return nil, err
	}
	// Midday keeps the local date stable across any timezone offset.
	local := s.now.Now().In(loc)
	if strings.TrimSpace(date) != "" {
		parsed, err := common.ParseDate(date)
		if err != nil {
			return nil, apperror.NewField("date", "date must use YYYY-MM-DD")
		}
		local = parsed
	}
	local = time.Date(local.Year(), local.Month(), local.Day(), 12, 0, 0, 0, loc)

	availability, err := s.LoadForDate(ctx, businessID, local)
	if err != nil {
		return nil, err
	}
	plan := availability.ResolveDay(local, loc)
	if plan.Closed {
		return []Slot{}, nil
	}

	settings := availability.BookingSettings
	duration := time.Duration(svc.DurationMinutes) * time.Minute
	gap := time.Duration(settings.AppointmentGapMinutes) * time.Minute
	now := s.now.Now()
	earliest := now.Add(time.Duration(settings.MinNoticeMinutes) * time.Minute)
	latest := now.AddDate(0, 0, settings.BookingHorizonDays)

	candidates := candidateStarts(plan, duration, gap)
	if len(candidates) == 0 {
		return []Slot{}, nil
	}

	members, err := s.eligibleStaff(ctx, businessID, serviceID, staffID)
	if err != nil {
		return nil, err
	}

	dayStart := candidates[0].Add(-gap)
	dayEnd := candidates[len(candidates)-1].Add(duration).Add(gap)
	existing, err := s.bookings.ListActiveBetween(ctx, businessID, dayStart, dayEnd)
	if err != nil {
		return nil, err
	}

	slots := []Slot{}
	for _, start := range candidates {
		end := start.Add(duration)
		if start.Before(earliest) || start.After(latest) {
			continue
		}
		if availability.IsBlocked(start, end) {
			continue
		}
		if len(members) == 0 {
			if conflicts(existing, nil, start, end, gap) {
				continue
			}
			slots = append(slots, Slot{StartTime: start.UTC(), EndTime: end.UTC()})
			continue
		}
		for _, member := range members {
			memberPlan := memberDayPlan(availability, member, local, loc)
			if !planCovers(memberPlan, start, end, gap) {
				continue
			}
			id := member.ID
			if conflicts(existing, &id, start, end, gap) {
				continue
			}
			slots = append(slots, Slot{StartTime: start.UTC(), EndTime: end.UTC(), StaffID: &id})
		}
	}
	return slots, nil
}

// candidateStarts turns a resolved day into the start times the business is
// willing to offer. In PERIODS mode a slot must fit its full service duration
// and the mandatory gap after it inside the period.
func candidateStarts(plan common.DayPlan, duration, gap time.Duration) []time.Time {
	if plan.Explicit {
		return plan.ExplicitStarts
	}
	step := duration + gap
	if step <= 0 {
		return nil
	}
	starts := []time.Time{}
	for _, period := range plan.Periods {
		for start := period.Start; !start.Add(step).After(period.End); start = start.Add(step) {
			starts = append(starts, start)
		}
	}
	return starts
}

// planCovers reports whether a staff member's own schedule can host the slot.
// Explicit dates are managed at business level, so the slot only has to fall
// inside one of the member's periods.
func planCovers(plan common.DayPlan, start, end time.Time, gap time.Duration) bool {
	if plan.Closed {
		return false
	}
	if plan.Explicit {
		for _, candidate := range plan.ExplicitStarts {
			if candidate.Equal(start) {
				return true
			}
		}
		return false
	}
	for _, period := range plan.Periods {
		if !start.Before(period.Start) && !end.Add(gap).After(period.End) {
			return true
		}
	}
	return false
}

// memberDayPlan resolves a staff member's own weekly schedule for the date.
// Date overrides, blocked times and the booking policy stay at business level.
func memberDayPlan(availability *common.Availability, member staff.StaffMember, local time.Time, loc *time.Location) common.DayPlan {
	if len(member.WeeklyHours) == 0 {
		return availability.ResolveDay(local, loc)
	}
	memberAvailability := common.Availability{
		Timezone:      availability.Timezone,
		WeeklyHours:   member.WeeklyHours,
		DateOverrides: availability.DateOverrides,
	}
	return memberAvailability.ResolveDay(local, loc)
}

// conflicts reports whether an existing booking sits too close to the
// candidate. The gap is enforced on both sides, so it is the minimum distance
// between the end of one appointment and the start of the next.
//
// A booking with no staff member occupies the business as a whole, so it blocks
// every member rather than only other unassigned bookings.
func conflicts(existing []booking.Booking, staffID *uuid.UUID, start, end time.Time, gap time.Duration) bool {
	windowStart := start.Add(-gap)
	windowEnd := end.Add(gap)
	for _, bk := range existing {
		if staffID != nil && bk.StaffID != nil && *bk.StaffID != *staffID {
			continue
		}
		if bk.StartTime.Before(windowEnd) && bk.EndTime.After(windowStart) {
			return true
		}
	}
	return false
}

func (s *AvailabilityService) eligibleStaff(ctx context.Context, businessID, serviceID uuid.UUID, staffID *uuid.UUID) ([]staff.StaffMember, error) {
	if staffID != nil {
		member, err := s.staff.FindByID(ctx, *staffID)
		if err != nil {
			return nil, err
		}
		if member.BusinessID != businessID || !member.Active || !member.CanPerform(serviceID) {
			return nil, apperror.New(apperror.Invalid, "staff member is not available for this service")
		}
		return []staff.StaffMember{*member}, nil
	}
	members, err := s.staff.ListByBusiness(ctx, businessID, true)
	if err != nil {
		return nil, err
	}
	eligible := []staff.StaffMember{}
	for _, member := range members {
		if member.CanPerform(serviceID) {
			eligible = append(eligible, member)
		}
	}
	return eligible, nil
}

func (s *AvailabilityService) requireManager(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID) (*business.Business, error) {
	b, err := s.businesses.FindByID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if actorRole == user.RoleAdmin || (actorRole == user.RoleBusinessOwner && b.OwnerID == actorID) {
		return b, nil
	}
	return nil, apperror.New(apperror.Forbidden, "not allowed to manage this business")
}
