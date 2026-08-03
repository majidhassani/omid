package common

import (
	"fmt"
	"regexp"

	"github.com/majid/omid-booking/internal/shared/apperror"
)

// WorkingPeriod is the legacy single-interval weekday schedule. It is still
// accepted on business create and update, and still returned alongside the
// richer weekly hours, so clients written against the previous contract keep
// working. New code should use WeeklyHours.
type WorkingPeriod struct {
	Weekday int    `json:"weekday"`
	Open    string `json:"open"`
	Close   string `json:"close"`
	Closed  bool   `json:"closed"`
}

var clockPattern = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9]$`)

func DefaultWorkingHours() []WorkingPeriod {
	return []WorkingPeriod{
		{Weekday: 0, Closed: true},
		{Weekday: 1, Open: "09:00", Close: "17:00"},
		{Weekday: 2, Open: "09:00", Close: "17:00"},
		{Weekday: 3, Open: "09:00", Close: "17:00"},
		{Weekday: 4, Open: "09:00", Close: "17:00"},
		{Weekday: 5, Open: "09:00", Close: "17:00"},
		{Weekday: 6, Open: "10:00", Close: "15:00"},
	}
}

func ValidateWorkingHours(periods []WorkingPeriod) error {
	seen := map[int]bool{}
	for index, period := range periods {
		path := fmt.Sprintf("working_hours[%d]", index)
		if period.Weekday < 0 || period.Weekday > 6 || seen[period.Weekday] {
			return apperror.NewField(path+".weekday", "weekday must be unique and between 0 and 6")
		}
		seen[period.Weekday] = true
		if period.Closed {
			continue
		}
		open, err := parseClockMinutes(period.Open, false)
		if err != nil {
			return apperror.NewField(path+".open", "open must use HH:mm")
		}
		closeAt, err := parseClockMinutes(period.Close, true)
		if err != nil {
			return apperror.NewField(path+".close", "close must use HH:mm or 24:00")
		}
		if closeAt <= open {
			return apperror.NewField(path+".close", "close must be after open")
		}
	}
	return nil
}
