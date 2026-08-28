package application

import (
	"context"
	"crypto/rand"
	"encoding/base64"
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
	"github.com/majid/omid-booking/internal/shared/pagination"
	phoneutil "github.com/majid/omid-booking/internal/shared/phone"
)

type BookingService struct {
	businesses   business.Repository
	services     service.Repository
	staff        staff.Repository
	bookings     booking.Repository
	users        user.Repository
	availability *AvailabilityService
	notifier     *Notifier
	// entitlements gates public bookings on commercial access. Manual owner
	// bookings are deliberately not gated: the owner is already paying for the
	// dashboard they took the call in.
	entitlements Entitlements
	audit        *AuditService
	now          clock.Clock
}

type BookingDependencies struct {
	Users        user.Repository
	Availability *AvailabilityService
	Notifier     *Notifier
	Entitlements Entitlements
	Audit        *AuditService
	// Now pins the time source. It is left unset in production, where the
	// wall clock is what every policy is measured against.
	Now clock.Clock
}

type CreateBookingInput struct {
	BusinessID     uuid.UUID
	ServiceID      uuid.UUID
	StaffID        *uuid.UUID
	StartTime      time.Time
	Notes          string
	CustomerName   string
	CustomerPhone  string
	IdempotencyKey string
}

func NewBookingService(businesses business.Repository, services service.Repository, staffRepo staff.Repository, bookings booking.Repository, dependencies ...BookingDependencies) *BookingService {
	s := &BookingService{businesses: businesses, services: services, staff: staffRepo, bookings: bookings, now: clock.System}
	if len(dependencies) > 0 {
		s.users = dependencies[0].Users
		s.availability = dependencies[0].Availability
		s.notifier = dependencies[0].Notifier
		s.entitlements = dependencies[0].Entitlements
		s.audit = dependencies[0].Audit
		s.now = dependencies[0].Now.Or(clock.System)
	}
	if s.availability == nil {
		s.availability = NewAvailabilityService(businesses, services, staffRepo, bookings)
	}
	s.availability.now = s.now
	return s
}

// CreateBooking books on behalf of a signed-in customer.
func (s *BookingService) CreateBooking(ctx context.Context, customerID uuid.UUID, input CreateBookingInput) (*booking.Booking, error) {
	return s.create(ctx, bookingRequest{
		CustomerID: &customerID, Source: booking.SourceCustomer,
		Actor: UserActor(customerID, user.RoleCustomer, ""), Input: input,
	})
}

// CreateGuestBooking books from the public page. It is confirmed immediately;
// the owner never has to approve it.
func (s *BookingService) CreateGuestBooking(ctx context.Context, input CreateBookingInput) (*booking.Booking, error) {
	phone, err := phoneutil.NormalizeIran(input.CustomerPhone)
	if err != nil {
		return nil, err
	}
	input.CustomerPhone = phone
	if strings.TrimSpace(input.CustomerName) == "" {
		return nil, apperror.New(apperror.Invalid, "customer_name is required")
	}
	token, err := secureToken()
	if err != nil {
		return nil, err
	}
	return s.create(ctx, bookingRequest{
		Source: booking.SourceOnline, TrackingToken: token,
		Actor: Actor{Role: "PUBLIC"}, Input: input,
	})
}

// CreateManualBooking records an appointment the owner took by phone or in
// person. It skips the online acceptance window but still respects the
// schedule, blocked times, and existing bookings.
func (s *BookingService) CreateManualBooking(ctx context.Context, actor Actor, actorRole user.Role, businessID uuid.UUID, input CreateBookingInput) (*booking.Booking, bool, error) {
	actorID := uuid.Nil
	if actor.ID != nil {
		actorID = *actor.ID
	}
	b, err := s.businesses.FindByID(ctx, businessID)
	if err != nil {
		return nil, false, err
	}
	if actorRole != user.RoleAdmin && (actorRole != user.RoleBusinessOwner || b.OwnerID != actorID) {
		return nil, false, apperror.New(apperror.Forbidden, "not allowed to manage this business")
	}
	key := strings.TrimSpace(input.IdempotencyKey)
	if key == "" {
		return nil, false, apperror.NewField("Idempotency-Key", "Idempotency-Key header is required")
	}
	// A repeated request must return the original booking rather than create a
	// second one.
	if existing, err := s.bookings.FindByIdempotencyKey(ctx, businessID, key); err == nil {
		return existing, true, nil
	} else if apperror.KindOf(err) != apperror.NotFound {
		return nil, false, err
	}
	phone, err := phoneutil.NormalizeIran(input.CustomerPhone)
	if err != nil {
		return nil, false, err
	}
	input.CustomerPhone = phone
	if strings.TrimSpace(input.CustomerName) == "" {
		return nil, false, apperror.NewField("customer_name", "customer_name is required")
	}
	input.BusinessID = businessID
	created, err := s.create(ctx, bookingRequest{
		Source: booking.SourceManual, IdempotencyKey: key, Actor: actor, Input: input,
	})
	if err != nil {
		return nil, false, err
	}
	return created, false, nil
}

type bookingRequest struct {
	CustomerID     *uuid.UUID
	Source         booking.Source
	TrackingToken  string
	IdempotencyKey string
	Actor          Actor
	Input          CreateBookingInput
}

func (s *BookingService) create(ctx context.Context, request bookingRequest) (*booking.Booking, error) {
	input := request.Input
	b, err := s.businesses.FindByID(ctx, input.BusinessID)
	if err != nil {
		return nil, err
	}
	if b.Status != business.StatusActive {
		return nil, apperror.New(apperror.Invalid, "business is not active")
	}
	loc, err := b.Location()
	if err != nil {
		return nil, err
	}
	availability, err := s.availability.LoadForDate(ctx, b.ID, input.StartTime)
	if err != nil {
		return nil, err
	}

	// Only public requests are limited by the online acceptance window; the
	// owner's manual bookings are explicitly exempt.
	if request.Source == booking.SourceOnline {
		if err := b.Bookable(); err != nil {
			return nil, err
		}
		if s.entitlements != nil {
			if err := s.entitlements.RequireActive(ctx, b.ID); err != nil {
				return nil, err
			}
		}
		if reopensAt := availability.OnlineBookingReopensAt(s.now.Now(), loc); reopensAt != nil {
			return nil, apperror.NewDetailed(apperror.Conflict, "ONLINE_BOOKING_CLOSED", "online booking is closed", map[string]any{
				"reopens_at": reopensAt.In(loc).Format(time.RFC3339),
			})
		}
	}

	svc, err := s.services.FindByID(ctx, input.ServiceID)
	if err != nil {
		return nil, err
	}
	if svc.BusinessID != input.BusinessID || !svc.Active {
		return nil, apperror.New(apperror.Invalid, "service is not available for this business")
	}

	start := input.StartTime.UTC()
	end := start.Add(time.Duration(svc.DurationMinutes) * time.Minute)
	staffID, err := s.resolveSlot(ctx, b, availability, svc, start, end, input.StaffID, request.Source)
	if err != nil {
		return nil, err
	}

	now := s.now.UTC()
	var newBooking *booking.Booking
	switch request.Source {
	case booking.SourceOnline:
		newBooking, err = booking.NewGuest(input.BusinessID, input.ServiceID, staffID, start, svc.DurationMinutes,
			input.CustomerName, input.CustomerPhone, input.Notes, request.TrackingToken, now)
	case booking.SourceManual:
		newBooking, err = booking.NewManual(input.BusinessID, input.ServiceID, staffID, start, svc.DurationMinutes,
			input.CustomerName, input.CustomerPhone, input.Notes, request.IdempotencyKey, now)
	default:
		newBooking, err = booking.New(request.CustomerID, input.BusinessID, input.ServiceID, staffID, start, svc.DurationMinutes, input.Notes, now)
	}
	if err != nil {
		return nil, err
	}
	// The gap travels with the write so the database enforces it inside the
	// same transaction; the pre-check above only produces a friendlier error.
	guard := booking.Guard{GapMinutes: availability.BookingSettings.AppointmentGapMinutes}
	if err := s.bookings.Create(ctx, newBooking, guard); err != nil {
		return nil, err
	}
	newBooking.Service = &booking.Reference{ID: svc.ID, Name: svc.Name}
	s.notifyBookingCreated(ctx, b, svc, newBooking, availability.BookingSettings)
	s.audit.Record(ctx, request.Actor, audit.ActionBookingCreated, audit.EntityBooking,
		&newBooking.ID, &b.ID, map[string]any{
			"source":     string(newBooking.Source),
			"status":     string(newBooking.Status),
			"start_time": newBooking.StartTime.Format(time.RFC3339),
			"service_id": svc.ID.String(),
		})
	return newBooking, nil
}

// resolveSlot enforces the same rules the slots endpoint used to produce the
// offer, then picks a staff member when the caller did not name one.
func (s *BookingService) resolveSlot(ctx context.Context, b *business.Business, availability *common.Availability, svc *service.Service, start, end time.Time, requestedStaffID *uuid.UUID, source booking.Source) (*uuid.UUID, error) {
	loc, err := b.Location()
	if err != nil {
		return nil, err
	}
	settings := availability.BookingSettings
	gap := time.Duration(settings.AppointmentGapMinutes) * time.Minute
	now := s.now.Now()

	// Notice and horizon are customer-facing policies. The owner taking a
	// booking by phone is not bound by them.
	if source != booking.SourceManual {
		if start.Before(now.Add(time.Duration(settings.MinNoticeMinutes) * time.Minute)) {
			return nil, apperror.NewDetailed(apperror.Invalid, "MIN_NOTICE_REQUIRED",
				"booking is inside the minimum notice period", map[string]any{"min_notice_minutes": settings.MinNoticeMinutes})
		}
		if start.After(now.AddDate(0, 0, settings.BookingHorizonDays)) {
			return nil, apperror.NewDetailed(apperror.Invalid, "BOOKING_HORIZON_EXCEEDED",
				"booking is beyond the booking horizon", map[string]any{"booking_horizon_days": settings.BookingHorizonDays})
		}
	}

	plan := availability.ResolveDay(start.In(loc), loc)
	if plan.Closed {
		return nil, apperror.NewDetailed(apperror.Invalid, "BUSINESS_CLOSED", "business is closed on this date", nil)
	}
	if plan.Explicit {
		matched := false
		for _, candidate := range plan.ExplicitStarts {
			if candidate.Equal(start) {
				matched = true
				break
			}
		}
		if !matched {
			return nil, apperror.NewDetailed(apperror.Invalid, "SLOT_NOT_OFFERED",
				"this start time is not offered on this date", nil)
		}
	} else if !planCovers(plan, start, end, gap) {
		return nil, apperror.NewDetailed(apperror.Invalid, "OUTSIDE_WORKING_HOURS",
			"booking time is outside working hours", nil)
	}
	if availability.IsBlocked(start, end) {
		return nil, apperror.NewDetailed(apperror.Conflict, "TIME_BLOCKED", "this time range is blocked", nil)
	}

	members, err := s.availability.eligibleStaff(ctx, b.ID, svc.ID, requestedStaffID)
	if err != nil {
		return nil, err
	}
	// The gap widens the window so a booking cannot start too soon after the
	// previous one ends.
	existing, err := s.bookings.ListActiveBetween(ctx, b.ID, start.Add(-gap), end.Add(gap))
	if err != nil {
		return nil, err
	}
	if len(members) == 0 {
		if requestedStaffID != nil {
			return nil, apperror.New(apperror.Invalid, "staff member is not available for this service")
		}
		if conflicts(existing, nil, start, end, gap) {
			return nil, errSlotTaken()
		}
		return nil, nil
	}
	for _, member := range members {
		memberPlan := memberDayPlan(availability, member, start.In(loc), loc)
		if !plan.Explicit && !planCovers(memberPlan, start, end, gap) {
			continue
		}
		id := member.ID
		if conflicts(existing, &id, start, end, gap) {
			continue
		}
		return &id, nil
	}
	return nil, errSlotTaken()
}

func errSlotTaken() error {
	return apperror.NewDetailed(apperror.Conflict, "SLOT_UNAVAILABLE", "this time slot is no longer available", nil)
}

func secureToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", apperror.Wrap(apperror.Internal, "could not generate tracking token", err)
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func (s *BookingService) notifyBookingCreated(ctx context.Context, b *business.Business, svc *service.Service, bk *booking.Booking, settings common.BookingSettings) {
	if s.notifier == nil {
		return
	}
	ownerPhone := ""
	if s.users != nil {
		if owner, err := s.users.FindByID(ctx, b.OwnerID); err == nil {
			ownerPhone = owner.Phone
		}
	}
	s.notifier.BookingCreated(ctx, BookingEvent{
		Business:        b,
		Service:         svc,
		Booking:         bk,
		OwnerPhone:      ownerPhone,
		BookingSettings: settings,
	})
}

func (s *BookingService) GetGuestBooking(ctx context.Context, bookingID uuid.UUID, token string) (*booking.Booking, error) {
	bk, err := s.bookings.FindByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if bk.TrackingToken == "" || strings.TrimSpace(token) == "" || bk.TrackingToken != strings.TrimSpace(token) {
		return nil, apperror.New(apperror.Forbidden, "invalid tracking token")
	}
	bk.TrackingToken = ""
	return bk, nil
}

// CancelGuestBooking lets the customer cancel from the tracking link. The
// owner's configured deadline is enforced here: hiding the button in the
// frontend is not enough, because the request can be made directly.
func (s *BookingService) CancelGuestBooking(ctx context.Context, bookingID uuid.UUID, token string) (*booking.Booking, error) {
	bk, err := s.GetGuestBooking(ctx, bookingID, token)
	if err != nil {
		return nil, err
	}
	if err := s.assertCancellableByCustomer(ctx, bk); err != nil {
		return nil, err
	}
	if err := bk.Cancel(booking.StatusCancelledByCustomer, s.now.UTC()); err != nil {
		return nil, err
	}
	if err := s.bookings.UpdateStatus(ctx, bk.ID, bk.Status); err != nil {
		return nil, err
	}
	s.notifyStatusChange(ctx, bk)
	return bk, nil
}

func (s *BookingService) CancelBooking(ctx context.Context, actorID uuid.UUID, actorRole user.Role, bookingID uuid.UUID) (*booking.Booking, error) {
	bk, err := s.bookings.FindByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	allowed := actorRole == user.RoleAdmin || (bk.CustomerID != nil && *bk.CustomerID == actorID)
	cancelStatus := booking.StatusCancelledByCustomer
	if !allowed && actorRole == user.RoleBusinessOwner {
		b, err := s.businesses.FindByID(ctx, bk.BusinessID)
		if err != nil {
			return nil, err
		}
		allowed = b.OwnerID == actorID
		if allowed {
			cancelStatus = booking.StatusCancelledByBusiness
		}
	}
	if !allowed && actorRole == user.RoleStaff && bk.StaffID != nil {
		member, err := s.staff.FindByID(ctx, *bk.StaffID)
		if err != nil {
			return nil, err
		}
		allowed = member.UserID != nil && *member.UserID == actorID
		if allowed {
			cancelStatus = booking.StatusCancelledByBusiness
		}
	}
	if !allowed {
		return nil, apperror.New(apperror.Forbidden, "not allowed to cancel this booking")
	}
	// The deadline is a customer-facing policy. The owner and an admin can
	// always cancel, which is what CANCELLED_BY_BUSINESS means.
	if cancelStatus == booking.StatusCancelledByCustomer {
		if err := s.assertCancellableByCustomer(ctx, bk); err != nil {
			return nil, err
		}
	}
	if err := bk.Cancel(cancelStatus, s.now.UTC()); err != nil {
		return nil, err
	}
	if err := s.bookings.UpdateStatus(ctx, bk.ID, bk.Status); err != nil {
		return nil, err
	}
	s.notifyStatusChange(ctx, bk)
	return bk, nil
}

// UpdateBusinessBookingStatus lets the owner complete, cancel, or mark a
// no-show. Bookings arrive already confirmed, so there is no approval step.
func (s *BookingService) UpdateBusinessBookingStatus(ctx context.Context, actor Actor, actorRole user.Role, businessID, bookingID uuid.UUID, status booking.Status) (*booking.Booking, error) {
	actorID := uuid.Nil
	if actor.ID != nil {
		actorID = *actor.ID
	}
	b, err := s.businesses.FindByID(ctx, businessID)
	if err != nil {
		return nil, err
	}
	if actorRole != user.RoleAdmin && (actorRole != user.RoleBusinessOwner || b.OwnerID != actorID) {
		return nil, apperror.New(apperror.Forbidden, "not allowed to manage this booking")
	}
	if !status.Valid() || status == booking.StatusCancelledByCustomer || status == booking.StatusPending {
		return nil, apperror.New(apperror.Invalid, "invalid business booking status")
	}
	bk, err := s.bookings.FindByID(ctx, bookingID)
	if err != nil {
		return nil, err
	}
	if bk.BusinessID != businessID {
		return nil, apperror.New(apperror.NotFound, "booking not found")
	}
	if bk.Status == booking.StatusCompleted || bk.Status == booking.StatusCancelledByCustomer ||
		bk.Status == booking.StatusCancelledByBusiness || bk.Status == booking.StatusNoShow {
		return nil, apperror.New(apperror.Invalid, "booking status is final")
	}
	if err := s.bookings.UpdateStatus(ctx, bookingID, status); err != nil {
		return nil, err
	}
	bk.Status = status
	bk.UpdatedAt = s.now.UTC()
	s.notifyStatusChange(ctx, bk)
	s.audit.Record(ctx, actor, audit.ActionBookingStatusChanged, audit.EntityBooking,
		&bk.ID, &businessID, map[string]any{"status": string(status)})
	return bk, nil
}

// assertCancellableByCustomer enforces the owner's cancellation deadline. A
// deadline of zero means the customer may cancel right up to the appointment.
func (s *BookingService) assertCancellableByCustomer(ctx context.Context, bk *booking.Booking) error {
	b, err := s.businesses.FindByID(ctx, bk.BusinessID)
	if err != nil {
		return err
	}
	hours := b.BookingSettings.CancellationDeadlineHours
	if hours <= 0 {
		return nil
	}
	deadline := bk.StartTime.Add(-time.Duration(hours) * time.Hour)
	if !s.now.UTC().Before(deadline) {
		loc, locErr := b.Location()
		if locErr != nil {
			loc = time.UTC
		}
		return apperror.NewDetailed(apperror.Forbidden, "CANCELLATION_DEADLINE_PASSED",
			"the cancellation window for this appointment has closed", map[string]any{
				"cancellation_deadline_hours": hours,
				"deadline":                    deadline.In(loc).Format(time.RFC3339),
			})
	}
	return nil
}

func (s *BookingService) notifyStatusChange(ctx context.Context, bk *booking.Booking) {
	if s.notifier == nil {
		return
	}
	s.notifier.BookingStatusChanged(ctx, bk)
}

func (s *BookingService) ListCustomerBookings(ctx context.Context, customerID uuid.UUID, page pagination.Page) ([]booking.Booking, int, error) {
	return s.bookings.List(ctx, booking.ListFilter{CustomerID: &customerID, Pagination: page})
}

func (s *BookingService) ListBusinessBookings(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID, from, to *time.Time, page pagination.Page) ([]booking.Booking, int, error) {
	if actorRole != user.RoleAdmin {
		b, err := s.businesses.FindByID(ctx, businessID)
		if err != nil {
			return nil, 0, err
		}
		if actorRole != user.RoleBusinessOwner || b.OwnerID != actorID {
			return nil, 0, apperror.New(apperror.Forbidden, "not allowed to list these bookings")
		}
	}
	return s.bookings.List(ctx, booking.ListFilter{BusinessID: &businessID, From: from, To: to, Pagination: page})
}

func (s *BookingService) ListStaffBookings(ctx context.Context, actorID uuid.UUID, actorRole user.Role, staffID uuid.UUID, from, to *time.Time, page pagination.Page) ([]booking.Booking, int, error) {
	if actorRole != user.RoleAdmin {
		member, err := s.staff.FindByID(ctx, staffID)
		if err != nil {
			return nil, 0, err
		}
		if actorRole != user.RoleStaff || member.UserID == nil || *member.UserID != actorID {
			return nil, 0, apperror.New(apperror.Forbidden, "not allowed to list these bookings")
		}
	}
	return s.bookings.List(ctx, booking.ListFilter{StaffID: &staffID, From: from, To: to, Pagination: page})
}
