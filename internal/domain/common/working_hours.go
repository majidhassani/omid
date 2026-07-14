package common

import (
	"time"

	"github.com/majid/omid-booking/internal/shared/apperror"
)

type WorkingPeriod struct {
	Weekday int    `json:"weekday"`
	Open    string `json:"open"`
	Close   string `json:"close"`
	Closed  bool   `json:"closed"`
}

func DefaultWorkingHours() []WorkingPeriod {
	return []WorkingPeriod{
		{Weekday: 1, Open: "09:00", Close: "17:00"},
		{Weekday: 2, Open: "09:00", Close: "17:00"},
		{Weekday: 3, Open: "09:00", Close: "17:00"},
		{Weekday: 4, Open: "09:00", Close: "17:00"},
		{Weekday: 5, Open: "09:00", Close: "17:00"},
		{Weekday: 6, Open: "10:00", Close: "15:00"},
		{Weekday: 0, Closed: true},
	}
}

func ValidateWorkingHours(periods []WorkingPeriod) error {
	if len(periods) == 0 {
		return nil
	}
	seen := map[int]bool{}
	for _, period := range periods {
		if period.Weekday < 0 || period.Weekday > 6 || seen[period.Weekday] {
			return apperror.New(apperror.Invalid, "working hours must contain unique weekdays from 0 to 6")
		}
		seen[period.Weekday] = true
		if period.Closed {
			continue
		}
		open, err := time.Parse("15:04", period.Open)
		if err != nil {
			return apperror.New(apperror.Invalid, "working hours open must use HH:MM")
		}
		closeAt, err := time.Parse("15:04", period.Close)
		if err != nil {
			return apperror.New(apperror.Invalid, "working hours close must use HH:MM")
		}
		if !closeAt.After(open) {
			return apperror.New(apperror.Invalid, "working hours close must be after open")
		}
	}
	return nil
}

func BoundsForDate(periods []WorkingPeriod, date time.Time, loc *time.Location) (time.Time, time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	if len(periods) == 0 {
		periods = DefaultWorkingHours()
	}
	weekday := int(date.In(loc).Weekday())
	for _, period := range periods {
		if period.Weekday != weekday {
			continue
		}
		if period.Closed {
			return time.Time{}, time.Time{}, apperror.New(apperror.Invalid, "business is closed on this date")
		}
		open, err := time.Parse("15:04", period.Open)
		if err != nil {
			return time.Time{}, time.Time{}, apperror.Wrap(apperror.Invalid, "invalid opening time", err)
		}
		closeAt, err := time.Parse("15:04", period.Close)
		if err != nil {
			return time.Time{}, time.Time{}, apperror.Wrap(apperror.Invalid, "invalid closing time", err)
		}
		y, m, d := date.In(loc).Date()
		start := time.Date(y, m, d, open.Hour(), open.Minute(), 0, 0, loc)
		end := time.Date(y, m, d, closeAt.Hour(), closeAt.Minute(), 0, 0, loc)
		if !end.After(start) {
			return time.Time{}, time.Time{}, apperror.New(apperror.Invalid, "closing time must be after opening time")
		}
		return start, end, nil
	}
	return time.Time{}, time.Time{}, apperror.New(apperror.Invalid, "working hours are not configured for this date")
}
