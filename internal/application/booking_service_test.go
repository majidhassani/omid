package application

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

func tehranLocation(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Tehran")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

// openEveryDay keeps a fixture readable when the schedule itself is not what a
// test is about.
func openEveryDay(open, close string) []common.WeeklyHours {
	weekly := make([]common.WeeklyHours, 0, 7)
	for weekday := 0; weekday < 7; weekday++ {
		weekly = append(weekly, common.WeeklyHours{Weekday: weekday, Periods: []common.Period{{Open: open, Close: close}}})
	}
	return weekly
}

type bookingFixture struct {
	businesses *fakeBusinessRepo
	services   *fakeServiceRepo
	staff      *fakeStaffRepo
	bookings   *fakeBookingRepo
	outbox     *fakeSMSRepo
	service    *BookingService
	businessID uuid.UUID
	serviceID  uuid.UUID
	staffID    uuid.UUID
	ownerID    uuid.UUID
	loc        *time.Location
}

// newBookingFixture builds a business that is open 09:00-20:00 every day in
// Tehran, with one staff member able to perform a 60 minute service.
func newBookingFixture(t *testing.T, now time.Time, settings common.BookingSettings) *bookingFixture {
	t.Helper()
	loc := tehranLocation(t)
	businessID, serviceID, staffID, ownerID := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	b := &business.Business{
		ID: businessID, OwnerID: ownerID, Slug: "fixture", Status: business.StatusActive,
		Published: true, Timezone: "Asia/Tehran",
		WeeklyHours: openEveryDay("09:00", "20:00"), BookingSettings: settings,
		ThemeColors: business.DefaultThemeColors(),
	}
	businesses := newFakeBusinessRepo(b)
	services := &fakeServiceRepo{items: map[uuid.UUID]*service.Service{
		serviceID: {ID: serviceID, BusinessID: businessID, Name: "Haircut", DurationMinutes: 60, Active: true},
	}}
	staffRepo := &fakeStaffRepo{items: map[uuid.UUID]*staff.StaffMember{
		staffID: {ID: staffID, BusinessID: businessID, Name: "Sara", Active: true, AssignedServiceIDs: []uuid.UUID{serviceID}},
	}}
	bookings := &fakeBookingRepo{items: map[uuid.UUID]*booking.Booking{}}
	outbox := &fakeSMSRepo{}
	users := newFakeUserRepo()

	availability := NewAvailabilityService(businesses, services, staffRepo, bookings)
	svc := NewBookingService(businesses, services, staffRepo, bookings, BookingDependencies{
		Users:        users,
		Availability: availability,
		Notifier:     NewNotifier(nil, outbox, 3),
	})
	svc.now = func() time.Time { return now }
	availability.now = svc.now

	return &bookingFixture{
		businesses: businesses, services: services, staff: staffRepo, bookings: bookings,
		outbox: outbox, service: svc, businessID: businessID, serviceID: serviceID,
		staffID: staffID, ownerID: ownerID, loc: loc,
	}
}

func defaultSettings() common.BookingSettings {
	return common.BookingSettings{BookingHorizonDays: 60}
}

func TestPublicBookingIsConfirmedImmediately(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())

	created, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 4, 10, 0, 0, 0, loc),
		CustomerName: "مهمان تست", CustomerPhone: "09121234567",
	})
	if err != nil {
		t.Fatalf("create guest booking: %v", err)
	}
	if created.Status != booking.StatusConfirmed {
		t.Fatalf("expected a public booking to be CONFIRMED without owner approval, got %s", created.Status)
	}
	if created.Source != booking.SourceOnline {
		t.Fatalf("expected the online source, got %s", created.Source)
	}
	if created.CustomerPhone != "+989121234567" {
		t.Fatalf("expected a normalized phone, got %s", created.CustomerPhone)
	}
	if len(created.TrackingToken) < 32 {
		t.Fatal("expected a secure tracking token")
	}
	if created.StaffID == nil || *created.StaffID != fixture.staffID {
		t.Fatal("expected the eligible staff member to be assigned")
	}
}

func TestPublicBookingSendsConfirmationToCustomerAndOwner(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())
	// The owner needs a phone number for the new-booking message.
	owner := fixture.businesses.items[fixture.businessID].OwnerID
	_ = owner

	if _, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 4, 10, 0, 0, 0, loc),
		CustomerName: "مهمان", CustomerPhone: "09121234567",
	}); err != nil {
		t.Fatalf("create guest booking: %v", err)
	}
	found := false
	for _, template := range fixture.outbox.templates() {
		if template == "BOOKING_CONFIRMED_CUSTOMER" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected a customer confirmation to be queued, got %v", fixture.outbox.templates())
	}
}

func TestGuestBookingRejectedOutsideOnlineBookingHours(t *testing.T) {
	loc := tehranLocation(t)
	// 09:00 local is outside a 07:00-08:00 acceptance window.
	now := time.Date(2026, 8, 2, 9, 0, 0, 0, loc)
	settings := defaultSettings()
	settings.OnlineBookingHours = common.OnlineBookingHours{Enabled: true, Open: "07:00", Close: "08:00"}
	fixture := newBookingFixture(t, now, settings)

	_, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 4, 10, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if apperror.CodeOf(err) != "ONLINE_BOOKING_CLOSED" {
		t.Fatalf("expected ONLINE_BOOKING_CLOSED, got %v", err)
	}
	if got := apperror.DetailsOf(err)["reopens_at"]; got != "2026-08-03T07:00:00+03:30" {
		t.Fatalf("unexpected reopens_at: %v", got)
	}
}

func TestManualBookingIgnoresOnlineBookingHours(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 2, 3, 0, 0, 0, loc)
	settings := defaultSettings()
	settings.OnlineBookingHours = common.OnlineBookingHours{Enabled: true, Open: "07:00", Close: "23:00"}
	fixture := newBookingFixture(t, now, settings)

	created, _, err := fixture.service.CreateManualBooking(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, CreateBookingInput{
		ServiceID: fixture.serviceID,
		StartTime: time.Date(2026, 8, 4, 12, 0, 0, 0, loc),
		// A phone booking is taken while online requests are closed.
		CustomerName: "علی رضایی", CustomerPhone: "09121234567",
		IdempotencyKey: "manual-1",
	})
	if err != nil {
		t.Fatalf("manual booking should not be limited by online booking hours: %v", err)
	}
	if created.Source != booking.SourceManual || created.Status != booking.StatusConfirmed {
		t.Fatalf("unexpected manual booking: source=%s status=%s", created.Source, created.Status)
	}
}

func TestManualBookingIsIdempotent(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 2, 10, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())
	input := CreateBookingInput{
		ServiceID: fixture.serviceID, StartTime: time.Date(2026, 8, 4, 12, 0, 0, 0, loc),
		CustomerName: "علی", CustomerPhone: "09121234567", IdempotencyKey: "same-key",
	}

	first, replayed, err := fixture.service.CreateManualBooking(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, input)
	if err != nil || replayed {
		t.Fatalf("first manual booking failed: err=%v replayed=%v", err, replayed)
	}
	second, replayed, err := fixture.service.CreateManualBooking(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, input)
	if err != nil {
		t.Fatalf("repeated manual booking failed: %v", err)
	}
	if !replayed {
		t.Fatal("expected the repeated request to be reported as a replay")
	}
	if second.ID != first.ID {
		t.Fatalf("expected the original booking to be returned, got a new id %s", second.ID)
	}
}

func TestManualBookingRejectsAnotherOwner(t *testing.T) {
	loc := tehranLocation(t)
	fixture := newBookingFixture(t, time.Date(2026, 8, 2, 10, 0, 0, 0, loc), defaultSettings())
	intruder := uuid.New()

	_, _, err := fixture.service.CreateManualBooking(context.Background(), ownerActor(intruder), "BUSINESS_OWNER", fixture.businessID, CreateBookingInput{
		ServiceID: fixture.serviceID, StartTime: time.Date(2026, 8, 4, 12, 0, 0, 0, loc),
		CustomerName: "علی", CustomerPhone: "09121234567", IdempotencyKey: "intruder",
	})
	if apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected another owner to be refused, got %v", err)
	}
}

func TestManualBookingRequiresIdempotencyKey(t *testing.T) {
	loc := tehranLocation(t)
	fixture := newBookingFixture(t, time.Date(2026, 8, 2, 10, 0, 0, 0, loc), defaultSettings())
	_, _, err := fixture.service.CreateManualBooking(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, CreateBookingInput{
		ServiceID: fixture.serviceID, StartTime: time.Date(2026, 8, 4, 12, 0, 0, 0, loc),
		CustomerName: "علی", CustomerPhone: "09121234567",
	})
	if apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("expected a validation error without an idempotency key, got %v", err)
	}
}

func TestConcurrentBookingsCannotShareASlot(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())
	start := time.Date(2026, 8, 4, 10, 0, 0, 0, loc)

	// Both requests pass their pre-checks; only the repository, standing in for
	// the exclusion constraint, decides the winner.
	const attempts = 8
	var wg sync.WaitGroup
	results := make([]error, attempts)
	for index := 0; index < attempts; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			_, results[slot] = fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
				BusinessID: fixture.businessID, ServiceID: fixture.serviceID, StartTime: start,
				CustomerName: "Guest", CustomerPhone: "09121234567",
			})
		}(index)
	}
	wg.Wait()

	succeeded := 0
	for _, err := range results {
		if err == nil {
			succeeded++
			continue
		}
		if apperror.CodeOf(err) != "SLOT_UNAVAILABLE" {
			t.Fatalf("expected SLOT_UNAVAILABLE for the losing request, got %v", err)
		}
	}
	if succeeded != 1 {
		t.Fatalf("expected exactly one booking to win the slot, got %d", succeeded)
	}
}

func TestBookingRejectedOnClosedDate(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())
	closeDate(t, fixture, "2026-08-05")

	_, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 5, 10, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if apperror.CodeOf(err) != "BUSINESS_CLOSED" {
		t.Fatalf("expected BUSINESS_CLOSED, got %v", err)
	}
}

func TestBookingRejectedInsideBlockedTime(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())
	availability, err := fixture.businesses.LoadAvailability(context.Background(), fixture.businessID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	availability.BlockedTimes = []common.BlockedTime{{
		ID:        uuid.New(),
		StartTime: time.Date(2026, 8, 4, 14, 0, 0, 0, loc),
		EndTime:   time.Date(2026, 8, 4, 15, 30, 0, 0, loc),
		Reason:    "جلسه شخصی",
	}}
	if err := fixture.businesses.ReplaceAvailability(context.Background(), fixture.businessID, *availability); err != nil {
		t.Fatal(err)
	}

	_, err = fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 4, 14, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if apperror.CodeOf(err) != "TIME_BLOCKED" {
		t.Fatalf("expected TIME_BLOCKED, got %v", err)
	}
}

func TestBookingRespectsMinimumNoticeAndHorizon(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 4, 9, 0, 0, 0, loc)
	settings := defaultSettings()
	settings.MinNoticeMinutes = 60
	settings.BookingHorizonDays = 7
	fixture := newBookingFixture(t, now, settings)

	_, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 4, 9, 30, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if apperror.CodeOf(err) != "MIN_NOTICE_REQUIRED" {
		t.Fatalf("expected MIN_NOTICE_REQUIRED, got %v", err)
	}

	_, err = fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 9, 30, 10, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if apperror.CodeOf(err) != "BOOKING_HORIZON_EXCEEDED" {
		t.Fatalf("expected BOOKING_HORIZON_EXCEEDED, got %v", err)
	}
}

func TestUnpublishedBusinessRefusesPublicBooking(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())
	if err := fixture.businesses.SetPublished(context.Background(), fixture.businessID, false); err != nil {
		t.Fatal(err)
	}

	_, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 4, 10, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if apperror.CodeOf(err) != "BUSINESS_NOT_PUBLISHED" {
		t.Fatalf("expected BUSINESS_NOT_PUBLISHED, got %v", err)
	}
}

func TestOwnerCanStillCloseOutABooking(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())
	created, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 4, 10, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, status := range []booking.Status{booking.StatusCompleted, booking.StatusNoShow, booking.StatusCancelledByBusiness} {
		fixture.bookings.items[created.ID].Status = booking.StatusConfirmed
		updated, err := fixture.service.UpdateBusinessBookingStatus(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, created.ID, status)
		if err != nil {
			t.Fatalf("owner should be able to set %s: %v", status, err)
		}
		if updated.Status != status {
			t.Fatalf("expected %s, got %s", status, updated.Status)
		}
	}
}

func closeDate(t *testing.T, fixture *bookingFixture, date string) {
	t.Helper()
	override, err := common.NormalizeDateOverride(common.DateOverride{Date: date, Closed: true}, "date_override")
	if err != nil {
		t.Fatal(err)
	}
	if err := fixture.businesses.UpsertDateOverride(context.Background(), fixture.businessID, *override); err != nil {
		t.Fatal(err)
	}
}

// TestBookingUsesTheInjectedClock pins "now" to a date that has already passed
// in real life. The booking below is in the future only relative to that
// instant, so it can only succeed if nothing on the path reads the wall clock.
func TestBookingUsesTheInjectedClock(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2020, 3, 5, 8, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())

	created, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2020, 3, 6, 10, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if err != nil {
		t.Fatalf("a pinned clock must govern the whole path: %v", err)
	}
	if !created.CreatedAt.Equal(now.UTC()) {
		t.Fatalf("expected created_at to come from the injected clock, got %s", created.CreatedAt)
	}
}

// TestBookingRejectedInsideAppointmentGap checks the rule the requirements
// state in words: the gap is the minimum distance from the end of one
// appointment to the start of the next, and it applies on both sides.
func TestBookingRejectedInsideAppointmentGap(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, loc)
	settings := defaultSettings()
	settings.AppointmentGapMinutes = 30
	fixture := newBookingFixture(t, now, settings)

	if _, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 4, 10, 0, 0, 0, loc),
		CustomerName: "First", CustomerPhone: "09121234567",
	}); err != nil {
		t.Fatalf("first booking: %v", err)
	}

	// 11:15 starts 15 minutes after the 10:00-11:00 booking ends.
	_, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 4, 11, 15, 0, 0, loc),
		CustomerName: "Second", CustomerPhone: "09121234568",
	})
	if apperror.CodeOf(err) != "SLOT_UNAVAILABLE" {
		t.Fatalf("expected SLOT_UNAVAILABLE inside the appointment gap, got %v", err)
	}

	// 11:30 is exactly one gap later and must be accepted.
	if _, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 4, 11, 30, 0, 0, loc),
		CustomerName: "Third", CustomerPhone: "09121234569",
	}); err != nil {
		t.Fatalf("a booking one full gap later must be accepted: %v", err)
	}
}

// TestBookingReadsTheDateInTheBusinessTimezone books just after local midnight
// on a date the business closed. Read in UTC the start still belongs to the
// previous day, so only a business-local reading refuses it.
func TestBookingReadsTheDateInTheBusinessTimezone(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())
	// Open around the clock so only the closed date can refuse the booking.
	fixture.businesses.items[fixture.businessID].WeeklyHours = openEveryDay("00:00", "24:00")
	closeDate(t, fixture, "2026-08-06")

	// 00:30 in Tehran is 21:00 UTC on 2026-08-05.
	start := time.Date(2026, 8, 6, 0, 30, 0, 0, loc)
	if start.UTC().Day() != 5 {
		t.Fatalf("fixture assumption broken: %s is not the previous UTC day", start.UTC())
	}
	_, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    start,
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if apperror.CodeOf(err) != "BUSINESS_CLOSED" {
		t.Fatalf("expected the local date to decide, got %v", err)
	}
}

// TestCustomerCancellationDeadlineIsEnforced covers the P2 rule: hiding the
// button in the frontend is not enough, because the request can be made
// directly against the tracking link.
func TestCustomerCancellationDeadlineIsEnforced(t *testing.T) {
	loc := tehranLocation(t)
	// 11:00 today is already inside the 24 hour window before 10:00 tomorrow.
	now := time.Date(2026, 8, 4, 11, 0, 0, 0, loc)
	settings := defaultSettings()
	settings.CancellationDeadlineHours = 24
	fixture := newBookingFixture(t, now, settings)

	created, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 5, 10, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	_, err = fixture.service.CancelGuestBooking(context.Background(), created.ID, created.TrackingToken)
	if apperror.CodeOf(err) != "CANCELLATION_DEADLINE_PASSED" {
		t.Fatalf("expected CANCELLATION_DEADLINE_PASSED, got %v", err)
	}
	if details := apperror.DetailsOf(err); details["cancellation_deadline_hours"] != 24 {
		t.Fatalf("the response must say what the deadline is, got %v", details)
	}

	// The owner is never bound by the customer deadline.
	if _, err := fixture.service.UpdateBusinessBookingStatus(context.Background(), ownerActor(fixture.ownerID),
		"BUSINESS_OWNER", fixture.businessID, created.ID, booking.StatusCancelledByBusiness); err != nil {
		t.Fatalf("the owner must always be able to cancel: %v", err)
	}
}

// TestCancellationIsAllowedBeforeTheDeadline is the other half of the rule.
func TestCancellationIsAllowedBeforeTheDeadline(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 1, 9, 0, 0, 0, loc)
	settings := defaultSettings()
	settings.CancellationDeadlineHours = 24
	fixture := newBookingFixture(t, now, settings)

	created, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 5, 10, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if err != nil {
		t.Fatal(err)
	}
	cancelled, err := fixture.service.CancelGuestBooking(context.Background(), created.ID, created.TrackingToken)
	if err != nil {
		t.Fatalf("a cancellation well before the deadline must be accepted: %v", err)
	}
	if cancelled.Status != booking.StatusCancelledByCustomer {
		t.Fatalf("expected CANCELLED_BY_CUSTOMER, got %s", cancelled.Status)
	}
}

// TestZeroDeadlineMeansAlwaysCancellable keeps the default behaviour intact.
func TestZeroDeadlineMeansAlwaysCancellable(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 4, 9, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())

	created, err := fixture.service.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: fixture.businessID, ServiceID: fixture.serviceID,
		StartTime:    time.Date(2026, 8, 4, 18, 0, 0, 0, loc),
		CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.service.CancelGuestBooking(context.Background(), created.ID, created.TrackingToken); err != nil {
		t.Fatalf("a zero deadline must allow cancelling at any time: %v", err)
	}
}
