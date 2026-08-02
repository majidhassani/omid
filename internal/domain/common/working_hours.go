package common

import (
	"fmt"
	"regexp"
	"time"

	"github.com/majid/omid-booking/internal/shared/apperror"
)

type WorkingPeriod struct {
	Weekday int    `json:"weekday"`
	Open    string `json:"open"`
	Close   string `json:"close"`
	Closed  bool   `json:"closed"`
}

type AvailabilityOverride struct {
	Date   string `json:"date"`
	Open   string `json:"open"`
	Close  string `json:"close"`
	Closed bool   `json:"closed"`
}

type OnlineBookingHours struct {
	Enabled bool   `json:"enabled"`
	Open    string `json:"open"`
	Close   string `json:"close"`
}

var clockPattern = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9]$`)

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
	for index, period := range periods {
		if period.Weekday < 0 || period.Weekday > 6 || seen[period.Weekday] {
			return apperror.NewField(fmt.Sprintf("working_hours[%d].weekday", index), "weekday must be unique and between 0 and 6")
		}
		seen[period.Weekday] = true
		if period.Closed {
			continue
		}
		open, err := parseClock(period.Open)
		if err != nil {
			return apperror.NewField(fmt.Sprintf("working_hours[%d].open", index), "open must use HH:mm")
		}
		closeAt, err := parseClock(period.Close)
		if err != nil {
			return apperror.NewField(fmt.Sprintf("working_hours[%d].close", index), "close must use HH:mm")
		}
		if !closeAt.After(open) {
			return apperror.NewField(fmt.Sprintf("working_hours[%d].close", index), "close must be after open")
		}
	}
	return nil
}

func ValidateAvailabilityOverrides(overrides []AvailabilityOverride) error {
	seen := map[string]bool{}
	for index, override := range overrides {
		parsed, err := time.Parse("2006-01-02", override.Date)
		if err != nil || parsed.Format("2006-01-02") != override.Date {
			return apperror.NewField(fmt.Sprintf("availability_overrides[%d].date", index), "date must use YYYY-MM-DD")
		}
		if seen[override.Date] {
			return apperror.NewField(fmt.Sprintf("availability_overrides[%d].date", index), "date must be unique")
		}
		seen[override.Date] = true
		if override.Closed {
			continue
		}
		open, err := parseClock(override.Open)
		if err != nil {
			return apperror.NewField(fmt.Sprintf("availability_overrides[%d].open", index), "open must use HH:mm")
		}
		closeAt, err := parseClock(override.Close)
		if err != nil {
			return apperror.NewField(fmt.Sprintf("availability_overrides[%d].close", index), "close must use HH:mm")
		}
		if !closeAt.After(open) {
			return apperror.NewField(fmt.Sprintf("availability_overrides[%d].close", index), "close must be after open")
		}
	}
	return nil
}

func ValidateOnlineBookingHours(hours OnlineBookingHours) error {
	if !hours.Enabled {
		return nil
	}
	open, err := parseClock(hours.Open)
	if err != nil {
		return apperror.NewField("online_booking_hours.open", "open must use HH:mm")
	}
	closeAt, err := parseClock(hours.Close)
	if err != nil {
		return apperror.NewField("online_booking_hours.close", "close must use HH:mm")
	}
	if closeAt.Equal(open) {
		return apperror.NewField("online_booking_hours.close", "close must not equal open")
	}
	return nil
}

func parseClock(value string) (time.Time, error) {
	if !clockPattern.MatchString(value) {
		return time.Time{}, fmt.Errorf("invalid clock")
	}
	return time.Parse("15:04", value)
}

func BoundsForBusinessDate(periods []WorkingPeriod, overrides []AvailabilityOverride, date time.Time, loc *time.Location) (time.Time, time.Time, error) {
	if loc == nil {
		loc = time.UTC
	}
	localDate := date.In(loc).Format("2006-01-02")
	for _, override := range overrides {
		if override.Date == localDate {
			return boundsForClock(override.Open, override.Close, override.Closed, date, loc)
		}
	}
	return BoundsForDate(periods, date, loc)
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
		return boundsForClock(period.Open, period.Close, false, date, loc)
	}
	return time.Time{}, time.Time{}, apperror.New(apperror.Invalid, "working hours are not configured for this date")
}

func boundsForClock(openValue, closeValue string, closed bool, date time.Time, loc *time.Location) (time.Time, time.Time, error) {
	if closed {
		return time.Time{}, time.Time{}, apperror.New(apperror.Invalid, "business is closed on this date")
	}
	open, err := parseClock(openValue)
	if err != nil {
		return time.Time{}, time.Time{}, apperror.Wrap(apperror.Invalid, "invalid opening time", err)
	}
	closeAt, err := parseClock(closeValue)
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

func OnlineBookingReopensAt(hours OnlineBookingHours, now time.Time, loc *time.Location) (*time.Time, error) {
	if !hours.Enabled {
		return nil, nil
	}
	if loc == nil {
		loc = time.UTC
	}
	open, err := parseClock(hours.Open)
	if err != nil {
		return nil, err
	}
	closeAt, err := parseClock(hours.Close)
	if err != nil || closeAt.Equal(open) {
		return nil, fmt.Errorf("invalid online booking hours")
	}
	localNow := now.In(loc)
	y, m, d := localNow.Date()
	todayOpen := time.Date(y, m, d, open.Hour(), open.Minute(), 0, 0, loc)
	todayClose := time.Date(y, m, d, closeAt.Hour(), closeAt.Minute(), 0, 0, loc)
	if closeAt.After(open) {
		if !localNow.Before(todayOpen) && localNow.Before(todayClose) {
			return nil, nil
		}
		if localNow.Before(todayOpen) {
			return &todayOpen, nil
		}
		next := todayOpen.AddDate(0, 0, 1)
		return &next, nil
	}
	if !localNow.Before(todayOpen) || localNow.Before(todayClose) {
		return nil, nil
	}
	return &todayOpen, nil
}
