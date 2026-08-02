package common

import (
	"testing"
	"time"

	"github.com/majid/omid-booking/internal/shared/apperror"
)

func TestBoundsForBusinessDatePrefersOverride(t *testing.T) {
	loc, err := time.LoadLocation("Asia/Tehran")
	if err != nil {
		t.Fatal(err)
	}
	date := time.Date(2026, 8, 8, 12, 0, 0, 0, loc)
	open, closeAt, err := BoundsForBusinessDate(
		[]WorkingPeriod{{Weekday: int(date.Weekday()), Open: "09:00", Close: "20:00"}},
		[]AvailabilityOverride{{Date: "2026-08-08", Open: "12:00", Close: "19:00"}},
		date,
		loc,
	)
	if err != nil {
		t.Fatal(err)
	}
	if open.Hour() != 12 || closeAt.Hour() != 19 {
		t.Fatalf("expected override bounds 12:00-19:00, got %s-%s", open, closeAt)
	}
}

func TestClosedOverrideIsAuthoritative(t *testing.T) {
	loc := time.UTC
	date := time.Date(2026, 8, 9, 12, 0, 0, 0, loc)
	_, _, err := BoundsForBusinessDate(
		[]WorkingPeriod{{Weekday: int(date.Weekday()), Open: "09:00", Close: "20:00"}},
		[]AvailabilityOverride{{Date: "2026-08-09", Closed: true}},
		date,
		loc,
	)
	if apperror.KindOf(err) != apperror.Invalid {
		t.Fatalf("expected closed-date error, got %v", err)
	}
}

func TestAvailabilityValidationIncludesIndexedField(t *testing.T) {
	err := ValidateAvailabilityOverrides([]AvailabilityOverride{
		{Date: "2026-08-08", Open: "12:00", Close: "19:00"},
		{Date: "2026-08-09", Closed: true},
		{Date: "2026-08-10", Open: "12:00", Close: "bad"},
	})
	if apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("expected validation error, got %v", err)
	}
	if field := apperror.FieldOf(err); field != "availability_overrides[2].close" {
		t.Fatalf("unexpected field path: %s", field)
	}
}

func TestOnlineBookingHoursOvernight(t *testing.T) {
	hours := OnlineBookingHours{Enabled: true, Open: "23:00", Close: "07:00"}
	if reopen, err := OnlineBookingReopensAt(hours, time.Date(2026, 8, 8, 1, 0, 0, 0, time.UTC), time.UTC); err != nil || reopen != nil {
		t.Fatalf("01:00 must be inside overnight window: reopen=%v err=%v", reopen, err)
	}
	reopen, err := OnlineBookingReopensAt(hours, time.Date(2026, 8, 8, 12, 0, 0, 0, time.UTC), time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	if reopen == nil || reopen.Format(time.RFC3339) != "2026-08-08T23:00:00Z" {
		t.Fatalf("unexpected reopening time: %v", reopen)
	}
}

func TestOnlineBookingHoursRejectEqualTimes(t *testing.T) {
	err := ValidateOnlineBookingHours(OnlineBookingHours{Enabled: true, Open: "08:00", Close: "08:00"})
	if apperror.KindOf(err) != apperror.Validation || apperror.FieldOf(err) != "online_booking_hours.close" {
		t.Fatalf("expected field validation error, got %v", err)
	}
}
