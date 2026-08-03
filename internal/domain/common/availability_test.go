package common

import (
	"testing"
	"time"

	"github.com/majid/omid-booking/internal/shared/apperror"
)

func tehran(t *testing.T) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Tehran")
	if err != nil {
		t.Fatal(err)
	}
	return loc
}

func sampleAvailability(t *testing.T) Availability {
	t.Helper()
	availability := Availability{
		Timezone: "Asia/Tehran",
		WeeklyHours: []WeeklyHours{
			{Weekday: 6, Periods: []Period{{Open: "09:00", Close: "13:00"}, {Open: "15:00", Close: "20:00"}}},
		},
		DateOverrides: []DateOverride{
			{Date: "2026-08-08", Mode: ModePeriods, Periods: []Period{{Open: "12:00", Close: "19:00"}}},
			{Date: "2026-08-09", Mode: ModeExplicitSlots, ExplicitSlots: []ExplicitSlot{
				{Start: "14:00"}, {Start: "09:00"}, {Start: "15:00"}, {Start: "10:00"},
			}},
			{Date: "2026-08-10", Closed: true},
		},
		BookingSettings: BookingSettings{BookingHorizonDays: 60},
	}
	normalized, err := availability.Normalize()
	if err != nil {
		t.Fatalf("normalize sample availability: %v", err)
	}
	return *normalized
}

func TestDateOverrideBeatsWeeklySchedule(t *testing.T) {
	loc := tehran(t)
	availability := sampleAvailability(t)
	// 2026-08-08 is a Saturday, so the weekly schedule would open at 09:00.
	plan := availability.ResolveDay(time.Date(2026, 8, 8, 12, 0, 0, 0, loc), loc)
	if plan.Closed || plan.Explicit || len(plan.Periods) != 1 {
		t.Fatalf("expected a single override period, got %+v", plan)
	}
	if plan.Periods[0].Start.Hour() != 12 || plan.Periods[0].End.Hour() != 19 {
		t.Fatalf("expected 12:00-19:00, got %s-%s", plan.Periods[0].Start, plan.Periods[0].End)
	}
}

func TestWeeklyScheduleSupportsMultiplePeriods(t *testing.T) {
	loc := tehran(t)
	availability := sampleAvailability(t)
	// 2026-08-15 is a Saturday without an override.
	plan := availability.ResolveDay(time.Date(2026, 8, 15, 12, 0, 0, 0, loc), loc)
	if len(plan.Periods) != 2 {
		t.Fatalf("expected two working periods, got %d", len(plan.Periods))
	}
	if plan.Periods[0].End.Hour() != 13 || plan.Periods[1].Start.Hour() != 15 {
		t.Fatalf("expected a 13:00-15:00 break, got %+v", plan.Periods)
	}
}

func TestClosedDateProducesNoSchedule(t *testing.T) {
	loc := tehran(t)
	availability := sampleAvailability(t)
	plan := availability.ResolveDay(time.Date(2026, 8, 10, 12, 0, 0, 0, loc), loc)
	if !plan.Closed {
		t.Fatalf("expected a closed day, got %+v", plan)
	}
}

func TestExplicitSlotsAreSortedAndDeduplicated(t *testing.T) {
	loc := tehran(t)
	availability := sampleAvailability(t)
	plan := availability.ResolveDay(time.Date(2026, 8, 9, 12, 0, 0, 0, loc), loc)
	if !plan.Explicit || len(plan.ExplicitStarts) != 4 {
		t.Fatalf("expected four explicit starts, got %+v", plan)
	}
	want := []int{9, 10, 14, 15}
	for index, hour := range want {
		if plan.ExplicitStarts[index].Hour() != hour {
			t.Fatalf("expected start %d at %02d:00, got %s", index, hour, plan.ExplicitStarts[index])
		}
	}
	// The gap between 10:00 and 14:00 is the three free hours after a one hour
	// appointment that starts at 10:00.
	gap := plan.ExplicitStarts[2].Sub(plan.ExplicitStarts[1])
	if gap != 4*time.Hour {
		t.Fatalf("expected a four hour distance between 10:00 and 14:00, got %s", gap)
	}
}

func TestPeriodsAndExplicitSlotsCannotShareADate(t *testing.T) {
	_, err := NormalizeDateOverride(DateOverride{
		Date:          "2026-08-08",
		Mode:          ModeExplicitSlots,
		Periods:       []Period{{Open: "09:00", Close: "12:00"}},
		ExplicitSlots: []ExplicitSlot{{Start: "09:00"}},
	}, "date_overrides[0]")
	if apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("expected a validation error, got %v", err)
	}
	if field := apperror.FieldOf(err); field != "date_overrides[0].periods" {
		t.Fatalf("unexpected field path: %s", field)
	}
}

func TestValidationReportsExactFieldPath(t *testing.T) {
	_, err := NormalizeDateOverrides([]DateOverride{
		{Date: "2026-08-08", Mode: ModePeriods, Periods: []Period{{Open: "12:00", Close: "19:00"}}},
		{Date: "2026-08-09", Closed: true},
		{Date: "2026-08-10", Mode: ModePeriods, Periods: []Period{{Open: "12:00", Close: "bad"}}},
	}, "date_overrides")
	if apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("expected a validation error, got %v", err)
	}
	if field := apperror.FieldOf(err); field != "date_overrides[2].periods[0].close" {
		t.Fatalf("unexpected field path: %s", field)
	}
}

func TestOverlappingPeriodsAreRejected(t *testing.T) {
	_, err := NormalizeWeeklyHours([]WeeklyHours{
		{Weekday: 1, Periods: []Period{{Open: "09:00", Close: "13:00"}, {Open: "12:00", Close: "18:00"}}},
	}, "weekly_hours")
	if apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("expected a validation error, got %v", err)
	}
	if field := apperror.FieldOf(err); field != "weekly_hours[0].periods[1].open" {
		t.Fatalf("unexpected field path: %s", field)
	}
}

func TestBlockedTimeCoversItsRange(t *testing.T) {
	loc := tehran(t)
	blocked := []BlockedTime{{
		StartTime: time.Date(2026, 8, 10, 14, 0, 0, 0, loc),
		EndTime:   time.Date(2026, 8, 10, 15, 30, 0, 0, loc),
		Reason:    "personal meeting",
	}}
	normalized, err := NormalizeBlockedTimes(blocked, "blocked_times")
	if err != nil {
		t.Fatal(err)
	}
	availability := Availability{BlockedTimes: normalized}
	if !availability.IsBlocked(time.Date(2026, 8, 10, 14, 30, 0, 0, loc), time.Date(2026, 8, 10, 15, 0, 0, 0, loc)) {
		t.Fatal("expected the range inside the block to be blocked")
	}
	if availability.IsBlocked(time.Date(2026, 8, 10, 15, 30, 0, 0, loc), time.Date(2026, 8, 10, 16, 0, 0, 0, loc)) {
		t.Fatal("expected the range starting at the block end to be free")
	}
}

func TestOnlineBookingWindowCrossesMidnight(t *testing.T) {
	availability := Availability{BookingSettings: BookingSettings{
		BookingHorizonDays: 60,
		OnlineBookingHours: OnlineBookingHours{Enabled: true, Open: "23:00", Close: "07:00"},
	}}
	if reopen := availability.OnlineBookingReopensAt(time.Date(2026, 8, 8, 1, 0, 0, 0, time.UTC), time.UTC); reopen != nil {
		t.Fatalf("01:00 must be inside the overnight window, got %v", reopen)
	}
	reopen := availability.OnlineBookingReopensAt(time.Date(2026, 8, 8, 12, 0, 0, 0, time.UTC), time.UTC)
	if reopen == nil || reopen.Format(time.RFC3339) != "2026-08-08T23:00:00Z" {
		t.Fatalf("unexpected reopening time: %v", reopen)
	}
}

func TestOnlineBookingWindowReopensNextDay(t *testing.T) {
	availability := Availability{BookingSettings: BookingSettings{
		BookingHorizonDays: 60,
		OnlineBookingHours: OnlineBookingHours{Enabled: true, Open: "07:00", Close: "23:00"},
	}}
	reopen := availability.OnlineBookingReopensAt(time.Date(2026, 8, 2, 23, 30, 0, 0, time.UTC), time.UTC)
	if reopen == nil || reopen.Format(time.RFC3339) != "2026-08-03T07:00:00Z" {
		t.Fatalf("unexpected reopening time: %v", reopen)
	}
}

func TestEqualOnlineBookingHoursAcceptAlways(t *testing.T) {
	availability := Availability{BookingSettings: BookingSettings{
		BookingHorizonDays: 60,
		OnlineBookingHours: OnlineBookingHours{Enabled: true, Open: "08:00", Close: "08:00"},
	}}
	if reopen := availability.OnlineBookingReopensAt(time.Date(2026, 8, 8, 3, 0, 0, 0, time.UTC), time.UTC); reopen != nil {
		t.Fatalf("open equal to close must accept around the clock, got %v", reopen)
	}
}

func TestLegacyWorkingHoursMapToSinglePeriod(t *testing.T) {
	weekly := WeeklyFromLegacy([]WorkingPeriod{
		{Weekday: 6, Open: "09:00", Close: "20:00"},
		{Weekday: 0, Closed: true},
	})
	if len(weekly) != 2 || len(weekly[0].Periods) != 1 {
		t.Fatalf("unexpected weekly hours: %+v", weekly)
	}
	if weekly[0].Periods[0].Open != "09:00" || weekly[0].Periods[0].Close != "20:00" {
		t.Fatalf("unexpected period: %+v", weekly[0].Periods[0])
	}
	if !weekly[1].Closed {
		t.Fatal("expected the closed weekday to stay closed")
	}
	legacy := LegacyFromWeekly(weekly)
	if legacy[0].Open != "09:00" || legacy[0].Close != "20:00" || !legacy[1].Closed {
		t.Fatalf("unexpected legacy round trip: %+v", legacy)
	}
}

func TestTimezoneBoundaryUsesLocalDate(t *testing.T) {
	loc := tehran(t)
	availability := sampleAvailability(t)
	// 2026-08-09T20:30:00Z is already 2026-08-10 in Tehran, a closed date.
	instant := time.Date(2026, 8, 9, 20, 30, 0, 0, time.UTC)
	if plan := availability.ResolveDay(instant, loc); !plan.Closed {
		t.Fatalf("expected the local date to be the closed 2026-08-10, got %+v", plan)
	}
	if plan := availability.ResolveDay(instant, time.UTC); plan.Closed {
		t.Fatal("expected the UTC date 2026-08-09 to stay open")
	}
}
