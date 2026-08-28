package application

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

type availabilityFixture struct {
	businesses *fakeBusinessRepo
	bookings   *fakeBookingRepo
	service    *AvailabilityService
	businessID uuid.UUID
	serviceID  uuid.UUID
	ownerID    uuid.UUID
	loc        *time.Location
}

// newAvailabilityFixture reuses the booking fixture, since both need the same
// business, service, and staff wiring.
func newAvailabilityFixture(t *testing.T, now time.Time, settings common.BookingSettings) *availabilityFixture {
	t.Helper()
	base := newBookingFixture(t, now, settings)
	availability := NewAvailabilityService(base.businesses, base.services, base.staff, base.bookings)
	availability.now = func() time.Time { return now }
	return &availabilityFixture{
		businesses: base.businesses, bookings: base.bookings, service: availability,
		businessID: base.businessID, serviceID: base.serviceID, ownerID: base.ownerID, loc: base.loc,
	}
}

func slotHours(slots []Slot, loc *time.Location) []string {
	out := make([]string, 0, len(slots))
	for _, slot := range slots {
		out = append(out, slot.StartTime.In(loc).Format("15:04"))
	}
	return out
}

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for index := range a {
		if a[index] != b[index] {
			return false
		}
	}
	return true
}

func setAvailability(t *testing.T, fixture *availabilityFixture, availability common.Availability) {
	t.Helper()
	normalized, err := availability.Normalize()
	if err != nil {
		t.Fatalf("normalize availability: %v", err)
	}
	if err := fixture.businesses.ReplaceAvailability(context.Background(), fixture.businessID, *normalized); err != nil {
		t.Fatalf("store availability: %v", err)
	}
}

func TestSlotsFollowWeeklyScheduleWithBreak(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 6, 0, 0, 0, loc)
	fixture := newAvailabilityFixture(t, now, defaultSettings())
	setAvailability(t, fixture, common.Availability{
		Timezone: "Asia/Tehran",
		// 2026-08-08 is a Saturday.
		WeeklyHours: []common.WeeklyHours{{Weekday: 6, Periods: []common.Period{
			{Open: "09:00", Close: "13:00"},
			{Open: "15:00", Close: "20:00"},
		}}},
		BookingSettings: defaultSettings(),
	})

	slots, err := fixture.service.Slots(context.Background(), fixture.businessID, fixture.serviceID, nil,
		"2026-08-08")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"09:00", "10:00", "11:00", "12:00", "15:00", "16:00", "17:00", "18:00", "19:00"}
	if got := slotHours(slots, loc); !equalStrings(got, want) {
		t.Fatalf("expected the break between 13:00 and 15:00 to be free\n got: %v\nwant: %v", got, want)
	}
}

func TestSlotsUseDateOverrideInsteadOfWeeklySchedule(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 6, 0, 0, 0, loc)
	fixture := newAvailabilityFixture(t, now, defaultSettings())
	setAvailability(t, fixture, common.Availability{
		Timezone:    "Asia/Tehran",
		WeeklyHours: []common.WeeklyHours{{Weekday: 6, Periods: []common.Period{{Open: "09:00", Close: "20:00"}}}},
		DateOverrides: []common.DateOverride{
			{Date: "2026-08-08", Mode: common.ModePeriods, Periods: []common.Period{{Open: "12:00", Close: "15:00"}}},
		},
		BookingSettings: defaultSettings(),
	})

	slots, err := fixture.service.Slots(context.Background(), fixture.businessID, fixture.serviceID, nil,
		"2026-08-08")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"12:00", "13:00", "14:00"}
	if got := slotHours(slots, loc); !equalStrings(got, want) {
		t.Fatalf("expected the override to win over the weekly schedule\n got: %v\nwant: %v", got, want)
	}
}

func TestClosedDateProducesNoSlots(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 6, 0, 0, 0, loc)
	fixture := newAvailabilityFixture(t, now, defaultSettings())
	setAvailability(t, fixture, common.Availability{
		Timezone:        "Asia/Tehran",
		WeeklyHours:     openEveryDay("09:00", "20:00"),
		DateOverrides:   []common.DateOverride{{Date: "2026-08-10", Closed: true}},
		BookingSettings: defaultSettings(),
	})

	slots, err := fixture.service.Slots(context.Background(), fixture.businessID, fixture.serviceID, nil,
		"2026-08-10")
	if err != nil {
		t.Fatal(err)
	}
	if len(slots) != 0 {
		t.Fatalf("a closed date must produce no slots, got %v", slotHours(slots, loc))
	}
}

func TestBlockedTimeRemovesOnlyTheAffectedSlots(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 6, 0, 0, 0, loc)
	fixture := newAvailabilityFixture(t, now, defaultSettings())
	setAvailability(t, fixture, common.Availability{
		Timezone:    "Asia/Tehran",
		WeeklyHours: []common.WeeklyHours{{Weekday: 1, Periods: []common.Period{{Open: "09:00", Close: "13:00"}}}},
		BlockedTimes: []common.BlockedTime{{
			StartTime: time.Date(2026, 8, 10, 10, 0, 0, 0, loc),
			EndTime:   time.Date(2026, 8, 10, 11, 30, 0, 0, loc),
			Reason:    "جلسه شخصی",
		}},
		BookingSettings: defaultSettings(),
	})

	// 2026-08-10 is a Monday.
	slots, err := fixture.service.Slots(context.Background(), fixture.businessID, fixture.serviceID, nil,
		"2026-08-10")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"09:00", "12:00"}
	if got := slotHours(slots, loc); !equalStrings(got, want) {
		t.Fatalf("expected only the blocked range to disappear\n got: %v\nwant: %v", got, want)
	}
}

func TestAppointmentGapKeepsDistanceAndFitsInsideThePeriod(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 6, 0, 0, 0, loc)
	settings := defaultSettings()
	settings.AppointmentGapMinutes = 30
	fixture := newAvailabilityFixture(t, now, settings)
	setAvailability(t, fixture, common.Availability{
		Timezone:        "Asia/Tehran",
		WeeklyHours:     []common.WeeklyHours{{Weekday: 6, Periods: []common.Period{{Open: "09:00", Close: "13:00"}}}},
		BookingSettings: settings,
	})

	slots, err := fixture.service.Slots(context.Background(), fixture.businessID, fixture.serviceID, nil,
		"2026-08-08")
	if err != nil {
		t.Fatal(err)
	}
	// A 60 minute service plus a 30 minute gap steps every 90 minutes, and the
	// 12:00 slot is dropped because its gap would run past 13:00.
	want := []string{"09:00", "10:30"}
	if got := slotHours(slots, loc); !equalStrings(got, want) {
		t.Fatalf("unexpected slots with a 30 minute gap\n got: %v\nwant: %v", got, want)
	}
}

func TestZeroGapMeansBackToBackSlots(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 6, 0, 0, 0, loc)
	fixture := newAvailabilityFixture(t, now, defaultSettings())
	setAvailability(t, fixture, common.Availability{
		Timezone:        "Asia/Tehran",
		WeeklyHours:     []common.WeeklyHours{{Weekday: 6, Periods: []common.Period{{Open: "09:00", Close: "13:00"}}}},
		BookingSettings: defaultSettings(),
	})

	slots, err := fixture.service.Slots(context.Background(), fixture.businessID, fixture.serviceID, nil,
		"2026-08-08")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"09:00", "10:00", "11:00", "12:00"}
	if got := slotHours(slots, loc); !equalStrings(got, want) {
		t.Fatalf("a zero gap must allow back to back slots\n got: %v\nwant: %v", got, want)
	}
}

func TestExplicitSlotsProduceExactlyTheListedHours(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 6, 0, 0, 0, loc)
	fixture := newAvailabilityFixture(t, now, defaultSettings())
	setAvailability(t, fixture, common.Availability{
		Timezone:    "Asia/Tehran",
		WeeklyHours: openEveryDay("09:00", "20:00"),
		DateOverrides: []common.DateOverride{{
			Date: "2026-08-09", Mode: common.ModeExplicitSlots,
			ExplicitSlots: []common.ExplicitSlot{{Start: "09:00"}, {Start: "10:00"}, {Start: "14:00"}, {Start: "15:00"}},
		}},
		BookingSettings: defaultSettings(),
	})

	slots, err := fixture.service.Slots(context.Background(), fixture.businessID, fixture.serviceID, nil,
		"2026-08-09")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"09:00", "10:00", "14:00", "15:00"}
	got := slotHours(slots, loc)
	if !equalStrings(got, want) {
		t.Fatalf("explicit slots must be offered exactly as listed\n got: %v\nwant: %v", got, want)
	}
	// The one hour appointment at 10:00 ends at 11:00, leaving the three free
	// hours before the 14:00 slot that the missing entries are meant to create.
	free := slots[2].StartTime.Sub(slots[1].EndTime)
	if free != 3*time.Hour {
		t.Fatalf("expected three free hours after the 10:00 appointment, got %s", free)
	}
}

func TestGapAppliesToExplicitSlotsToo(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 6, 0, 0, 0, loc)
	settings := defaultSettings()
	settings.AppointmentGapMinutes = 30
	fixture := newAvailabilityFixture(t, now, settings)
	setAvailability(t, fixture, common.Availability{
		Timezone:    "Asia/Tehran",
		WeeklyHours: openEveryDay("09:00", "20:00"),
		DateOverrides: []common.DateOverride{{
			Date: "2026-08-09", Mode: common.ModeExplicitSlots,
			ExplicitSlots: []common.ExplicitSlot{{Start: "09:00"}, {Start: "10:00"}, {Start: "14:00"}},
		}},
		BookingSettings: settings,
	})
	// An existing 10:00 appointment must also push the 09:00 slot out, because
	// the 30 minute gap is enforced on both sides.
	fixture.bookings.active = []booking.Booking{{
		ID: uuid.New(), BusinessID: fixture.businessID, Status: booking.StatusConfirmed,
		StartTime: time.Date(2026, 8, 9, 10, 0, 0, 0, loc).UTC(),
		EndTime:   time.Date(2026, 8, 9, 11, 0, 0, 0, loc).UTC(),
	}}

	slots, err := fixture.service.Slots(context.Background(), fixture.businessID, fixture.serviceID, nil,
		"2026-08-09")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"14:00"}
	if got := slotHours(slots, loc); !equalStrings(got, want) {
		t.Fatalf("the gap must clear neighbouring explicit slots\n got: %v\nwant: %v", got, want)
	}
}

func TestSlotsHonourMinimumNoticeAndHorizon(t *testing.T) {
	loc := tehranLocation(t)
	// 09:20 local, so a 60 minute notice rules out the 10:00 slot.
	now := time.Date(2026, 8, 8, 9, 20, 0, 0, loc)
	settings := defaultSettings()
	settings.MinNoticeMinutes = 60
	fixture := newAvailabilityFixture(t, now, settings)
	setAvailability(t, fixture, common.Availability{
		Timezone:        "Asia/Tehran",
		WeeklyHours:     []common.WeeklyHours{{Weekday: 6, Periods: []common.Period{{Open: "09:00", Close: "14:00"}}}},
		BookingSettings: settings,
	})

	slots, err := fixture.service.Slots(context.Background(), fixture.businessID, fixture.serviceID, nil,
		"2026-08-08")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"11:00", "12:00", "13:00"}
	if got := slotHours(slots, loc); !equalStrings(got, want) {
		t.Fatalf("minimum notice must hide slots that are too soon\n got: %v\nwant: %v", got, want)
	}
}

// TestSlotsDefaultToTheBusinessLocalDay pins the behaviour at the day boundary:
// an omitted date means today where the business is, not today in UTC.
func TestSlotsDefaultToTheBusinessLocalDay(t *testing.T) {
	loc := tehranLocation(t)
	// 2026-08-09T20:30:00Z is already 2026-08-10 in Tehran, a closed date.
	now := time.Date(2026, 8, 9, 20, 30, 0, 0, time.UTC)
	fixture := newAvailabilityFixture(t, now, defaultSettings())
	setAvailability(t, fixture, common.Availability{
		Timezone:    "Asia/Tehran",
		WeeklyHours: openEveryDay("00:00", "23:00"),
		DateOverrides: []common.DateOverride{
			{Date: "2026-08-10", Closed: true},
			{Date: "2026-08-11", Mode: common.ModePeriods, Periods: []common.Period{{Open: "09:00", Close: "11:00"}}},
		},
		BookingSettings: defaultSettings(),
	})

	// The UTC calendar day is still 2026-08-09, but the business is already on
	// 2026-08-10, which is closed.
	today, err := fixture.service.Slots(context.Background(), fixture.businessID, fixture.serviceID, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(today) != 0 {
		t.Fatalf("expected today in Tehran to be the closed 2026-08-10, got %v", slotHours(today, loc))
	}

	// An explicit date is read on the Tehran clock and returned as an instant.
	next, err := fixture.service.Slots(context.Background(), fixture.businessID, fixture.serviceID, nil, "2026-08-11")
	if err != nil {
		t.Fatal(err)
	}
	if got := slotHours(next, loc); !equalStrings(got, []string{"09:00", "10:00"}) {
		t.Fatalf("expected the 2026-08-11 override, got %v", got)
	}
	if got := next[0].StartTime.UTC().Format(time.RFC3339); got != "2026-08-11T05:30:00Z" {
		t.Fatalf("expected 09:00 Tehran to be 05:30Z, got %s", got)
	}
}

func TestAvailabilityRoundTripsThroughTheRepository(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 6, 0, 0, 0, loc)
	fixture := newAvailabilityFixture(t, now, defaultSettings())

	input := common.Availability{
		Timezone: "Asia/Tehran",
		WeeklyHours: []common.WeeklyHours{
			{Weekday: 6, Periods: []common.Period{{Open: "09:00", Close: "13:00"}, {Open: "15:00", Close: "20:00"}}},
		},
		DateOverrides: []common.DateOverride{
			{Date: "2026-08-10", Closed: true},
			{Date: "2026-08-08", Mode: common.ModePeriods, Periods: []common.Period{{Open: "12:00", Close: "19:00"}}},
			{Date: "2026-08-09", Mode: common.ModeExplicitSlots, ExplicitSlots: []common.ExplicitSlot{{Start: "15:00"}, {Start: "09:00"}}},
		},
		BookingSettings: common.BookingSettings{
			MinNoticeMinutes: 60, BookingHorizonDays: 60, AppointmentGapMinutes: 30,
			OnlineBookingHours: common.OnlineBookingHours{Enabled: true, Open: "07:00", Close: "23:00"},
		},
	}
	stored, err := fixture.service.Replace(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, input)
	if err != nil {
		t.Fatalf("replace availability: %v", err)
	}
	if len(stored.DateOverrides) != 3 || stored.DateOverrides[0].Date != "2026-08-08" {
		t.Fatalf("expected overrides sorted by date, got %+v", stored.DateOverrides)
	}
	if stored.DateOverrides[2].Closed != true {
		t.Fatalf("expected 2026-08-10 to stay closed, got %+v", stored.DateOverrides[2])
	}
	if got := stored.DateOverrides[1].ExplicitSlots; len(got) != 2 || got[0].Start != "09:00" {
		t.Fatalf("expected explicit slots to be sorted, got %+v", got)
	}
	if stored.BookingSettings.AppointmentGapMinutes != 30 {
		t.Fatalf("expected the booking settings to round trip, got %+v", stored.BookingSettings)
	}
}

func TestInvalidAvailabilityStoresNothing(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 6, 0, 0, 0, loc)
	fixture := newAvailabilityFixture(t, now, defaultSettings())

	good := common.Availability{
		Timezone:        "Asia/Tehran",
		WeeklyHours:     []common.WeeklyHours{{Weekday: 6, Periods: []common.Period{{Open: "09:00", Close: "13:00"}}}},
		BookingSettings: defaultSettings(),
	}
	if _, err := fixture.service.Replace(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, good); err != nil {
		t.Fatal(err)
	}

	bad := good
	bad.DateOverrides = []common.DateOverride{
		{Date: "2026-08-08", Mode: common.ModePeriods, Periods: []common.Period{{Open: "12:00", Close: "19:00"}}},
		{Date: "2026-08-09", Closed: true},
		{Date: "2026-08-10", Mode: common.ModePeriods, Periods: []common.Period{{Open: "12:00", Close: "bad"}}},
	}
	_, err := fixture.service.Replace(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, bad)
	if apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("expected a validation error, got %v", err)
	}
	if field := apperror.FieldOf(err); field != "date_overrides[2].periods[0].close" {
		t.Fatalf("expected the exact field path, got %s", field)
	}

	// The valid part of the rejected request must not have been stored.
	current, err := fixture.service.Get(context.Background(), fixture.ownerID, "BUSINESS_OWNER", fixture.businessID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(current.DateOverrides) != 0 {
		t.Fatalf("a rejected request must store nothing, found %+v", current.DateOverrides)
	}
}

func TestSetAndDeleteSingleDate(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 6, 0, 0, 0, loc)
	fixture := newAvailabilityFixture(t, now, defaultSettings())

	override, err := fixture.service.SetDate(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, "2026-08-09", common.DateOverride{
		Mode:          common.ModeExplicitSlots,
		ExplicitSlots: []common.ExplicitSlot{{Start: "14:00"}, {Start: "09:00"}},
	})
	if err != nil {
		t.Fatalf("set date: %v", err)
	}
	if len(override.ExplicitSlots) != 2 || override.ExplicitSlots[0].Start != "09:00" {
		t.Fatalf("expected sorted explicit slots, got %+v", override.ExplicitSlots)
	}

	// Sending the date again replaces the whole slot list rather than merging.
	override, err = fixture.service.SetDate(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, "2026-08-09", common.DateOverride{
		Mode:          common.ModeExplicitSlots,
		ExplicitSlots: []common.ExplicitSlot{{Start: "11:00"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(override.ExplicitSlots) != 1 || override.ExplicitSlots[0].Start != "11:00" {
		t.Fatalf("expected the slot list to be replaced, got %+v", override.ExplicitSlots)
	}

	if err := fixture.service.DeleteDate(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, "2026-08-09"); err != nil {
		t.Fatalf("delete date: %v", err)
	}
	if err := fixture.service.DeleteDate(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", fixture.businessID, "2026-08-09"); apperror.KindOf(err) != apperror.NotFound {
		t.Fatalf("expected a second delete to report not found, got %v", err)
	}
}

func TestAvailabilityRejectsAnotherOwner(t *testing.T) {
	loc := tehranLocation(t)
	fixture := newAvailabilityFixture(t, time.Date(2026, 8, 3, 6, 0, 0, 0, loc), defaultSettings())
	intruder := uuid.New()

	if _, err := fixture.service.Get(context.Background(), intruder, "BUSINESS_OWNER", fixture.businessID, nil, nil); apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected reading another owner's availability to be refused, got %v", err)
	}
	_, err := fixture.service.Replace(context.Background(), ownerActor(intruder), "BUSINESS_OWNER", fixture.businessID, common.Availability{
		Timezone: "Asia/Tehran", WeeklyHours: openEveryDay("09:00", "20:00"), BookingSettings: defaultSettings(),
	})
	if apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected writing another owner's availability to be refused, got %v", err)
	}
	if err := fixture.service.DeleteDate(context.Background(), ownerActor(intruder), "BUSINESS_OWNER", fixture.businessID, "2026-08-09"); apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected deleting another owner's exception to be refused, got %v", err)
	}
}
