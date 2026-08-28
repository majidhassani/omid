package common

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// DateLayout is the calendar date format used by every availability payload.
const DateLayout = "2006-01-02"

// OverrideMode decides which field of a date override produces bookable slots.
type OverrideMode string

const (
	// ModePeriods generates slots from working periods and the service duration.
	ModePeriods OverrideMode = "PERIODS"
	// ModeExplicitSlots uses the exact start times the owner listed for that date.
	ModeExplicitSlots OverrideMode = "EXPLICIT_SLOTS"
)

func (m OverrideMode) Valid() bool {
	return m == ModePeriods || m == ModeExplicitSlots
}

// Period is a single open interval inside one local day, such as 09:00-13:00.
type Period struct {
	Open  string `json:"open"`
	Close string `json:"close"`
}

// WeeklyHours is the repeating default schedule for one weekday, Sunday being 0.
type WeeklyHours struct {
	Weekday int      `json:"weekday"`
	Closed  bool     `json:"closed"`
	Periods []Period `json:"periods"`
}

// ExplicitSlot is one bookable start time the owner manages by hand.
type ExplicitSlot struct {
	Start string `json:"start"`
}

// DateOverride replaces the weekly schedule for a single local date.
type DateOverride struct {
	Date          string         `json:"date"`
	Closed        bool           `json:"closed"`
	Mode          OverrideMode   `json:"mode"`
	Periods       []Period       `json:"periods"`
	ExplicitSlots []ExplicitSlot `json:"explicit_slots"`
}

// BlockedTime closes an absolute time range without touching the schedule.
type BlockedTime struct {
	ID        uuid.UUID `json:"id"`
	StartTime time.Time `json:"start_time"`
	EndTime   time.Time `json:"end_time"`
	Reason    string    `json:"reason"`
}

// OnlineBookingHours limits when new online requests are accepted. It does not
// limit when appointments may take place.
type OnlineBookingHours struct {
	Enabled bool   `json:"enabled"`
	Open    string `json:"open"`
	Close   string `json:"close"`
}

// BookingSettings holds the booking policy shared by every schedule source.
type BookingSettings struct {
	MinNoticeMinutes      int `json:"min_notice_minutes"`
	BookingHorizonDays    int `json:"booking_horizon_days"`
	AppointmentGapMinutes int `json:"appointment_gap_minutes"`
	// ReminderMinutesBefore schedules a reminder that many minutes before the
	// appointment. Zero disables reminders.
	ReminderMinutesBefore int `json:"reminder_minutes_before"`
	// CancellationDeadlineHours is how long before an appointment a customer
	// may still cancel it themselves. Zero means they always can; the owner can
	// cancel at any time regardless.
	CancellationDeadlineHours int                `json:"cancellation_deadline_hours"`
	OnlineBookingHours        OnlineBookingHours `json:"online_booking_hours"`
}

// Availability is the single source of truth for when a business can be booked.
type Availability struct {
	Timezone        string          `json:"timezone"`
	WeeklyHours     []WeeklyHours   `json:"weekly_hours"`
	DateOverrides   []DateOverride  `json:"date_overrides"`
	BlockedTimes    []BlockedTime   `json:"blocked_times"`
	BookingSettings BookingSettings `json:"booking_settings"`
}

// TimeRange is an absolute interval resolved against the business timezone.
type TimeRange struct {
	Start time.Time
	End   time.Time
}

// DayPlan is the resolved schedule for one local date.
type DayPlan struct {
	Closed         bool
	Explicit       bool
	Periods        []TimeRange
	ExplicitStarts []time.Time
}

const (
	maxMinNoticeMinutes      = 60 * 24 * 30
	maxBookingHorizonDays    = 730
	maxAppointmentGapMinutes = 8 * 60
	// A deadline longer than a month would outlive most booking horizons.
	maxCancellationDeadlineHours = 24 * 30
	minutesPerDay                = 24 * 60
)

// DefaultBookingSettings matches the behaviour of a business that never
// configured a booking policy: no notice, no gap, two months of horizon.
func DefaultBookingSettings() BookingSettings {
	return BookingSettings{BookingHorizonDays: 60}
}

// DefaultWeeklyHours is the starting schedule for a newly created business.
func DefaultWeeklyHours() []WeeklyHours {
	return WeeklyFromLegacy(DefaultWorkingHours())
}

// WeeklyFromLegacy maps the old single-interval schedule onto one period a day,
// keeping requests written against the previous contract working.
func WeeklyFromLegacy(periods []WorkingPeriod) []WeeklyHours {
	weekly := make([]WeeklyHours, 0, len(periods))
	for _, period := range periods {
		item := WeeklyHours{Weekday: period.Weekday, Closed: period.Closed, Periods: []Period{}}
		if !period.Closed && period.Open != "" && period.Close != "" {
			item.Periods = append(item.Periods, Period{Open: period.Open, Close: period.Close})
		}
		if len(item.Periods) == 0 {
			item.Closed = true
		}
		weekly = append(weekly, item)
	}
	return weekly
}

// LegacyFromWeekly renders the new schedule in the old shape so existing
// clients keep receiving a working_hours array they understand.
func LegacyFromWeekly(weekly []WeeklyHours) []WorkingPeriod {
	legacy := make([]WorkingPeriod, 0, len(weekly))
	for _, day := range weekly {
		item := WorkingPeriod{Weekday: day.Weekday, Closed: day.Closed || len(day.Periods) == 0}
		if !item.Closed {
			item.Open = day.Periods[0].Open
			item.Close = day.Periods[len(day.Periods)-1].Close
		}
		legacy = append(legacy, item)
	}
	return legacy
}

// NormalizeWeeklyHours validates the weekly schedule and returns it with the
// periods of each day sorted and the clock values in a single format.
func NormalizeWeeklyHours(weekly []WeeklyHours, prefix string) ([]WeeklyHours, error) {
	seen := map[int]bool{}
	normalized := make([]WeeklyHours, 0, len(weekly))
	for index, day := range weekly {
		path := fmt.Sprintf("%s[%d]", prefix, index)
		if day.Weekday < 0 || day.Weekday > 6 {
			return nil, apperror.NewField(path+".weekday", "weekday must be between 0 and 6")
		}
		if seen[day.Weekday] {
			return nil, apperror.NewField(path+".weekday", "weekday must be unique")
		}
		seen[day.Weekday] = true
		item := WeeklyHours{Weekday: day.Weekday, Closed: day.Closed, Periods: []Period{}}
		if day.Closed {
			normalized = append(normalized, item)
			continue
		}
		periods, err := normalizePeriods(day.Periods, path+".periods")
		if err != nil {
			return nil, err
		}
		item.Periods = periods
		if len(periods) == 0 {
			item.Closed = true
		}
		normalized = append(normalized, item)
	}
	sort.SliceStable(normalized, func(i, j int) bool { return normalized[i].Weekday < normalized[j].Weekday })
	return normalized, nil
}

// NormalizeDateOverrides validates the per-date exceptions and returns them
// sorted by date with unique, ordered slot times.
func NormalizeDateOverrides(overrides []DateOverride, prefix string) ([]DateOverride, error) {
	seen := map[string]bool{}
	normalized := make([]DateOverride, 0, len(overrides))
	for index, override := range overrides {
		path := fmt.Sprintf("%s[%d]", prefix, index)
		item, err := NormalizeDateOverride(override, path)
		if err != nil {
			return nil, err
		}
		if seen[item.Date] {
			return nil, apperror.NewField(path+".date", "date must be unique")
		}
		seen[item.Date] = true
		normalized = append(normalized, *item)
	}
	sort.SliceStable(normalized, func(i, j int) bool { return normalized[i].Date < normalized[j].Date })
	return normalized, nil
}

// NormalizeDateOverride validates a single date exception. Only the field named
// by mode may carry slot sources, so periods and explicit slots never compete.
func NormalizeDateOverride(override DateOverride, path string) (*DateOverride, error) {
	date, err := ParseDate(override.Date)
	if err != nil {
		return nil, apperror.NewField(path+".date", "date must use YYYY-MM-DD")
	}
	mode := override.Mode
	if mode == "" {
		mode = ModePeriods
	}
	if !mode.Valid() {
		return nil, apperror.NewField(path+".mode", "mode must be PERIODS or EXPLICIT_SLOTS")
	}
	item := DateOverride{
		Date:          date.Format(DateLayout),
		Closed:        override.Closed,
		Mode:          mode,
		Periods:       []Period{},
		ExplicitSlots: []ExplicitSlot{},
	}
	if override.Closed {
		return &item, nil
	}
	switch mode {
	case ModePeriods:
		if len(override.ExplicitSlots) > 0 {
			return nil, apperror.NewField(path+".explicit_slots", "explicit_slots must be empty in PERIODS mode")
		}
		periods, err := normalizePeriods(override.Periods, path+".periods")
		if err != nil {
			return nil, err
		}
		if len(periods) == 0 {
			return nil, apperror.NewField(path+".periods", "an open date must define at least one period")
		}
		item.Periods = periods
	case ModeExplicitSlots:
		if len(override.Periods) > 0 {
			return nil, apperror.NewField(path+".periods", "periods must be empty in EXPLICIT_SLOTS mode")
		}
		slots, err := normalizeExplicitSlots(override.ExplicitSlots, path+".explicit_slots")
		if err != nil {
			return nil, err
		}
		if len(slots) == 0 {
			return nil, apperror.NewField(path+".explicit_slots", "an open date must define at least one slot")
		}
		item.ExplicitSlots = slots
	}
	return &item, nil
}

// NormalizeBlockedTimes validates temporary closures and returns them ordered
// by start time with a generated id where the caller did not supply one.
func NormalizeBlockedTimes(blocked []BlockedTime, prefix string) ([]BlockedTime, error) {
	normalized := make([]BlockedTime, 0, len(blocked))
	for index, item := range blocked {
		path := fmt.Sprintf("%s[%d]", prefix, index)
		if item.StartTime.IsZero() {
			return nil, apperror.NewField(path+".start_time", "start_time is required")
		}
		if !item.EndTime.After(item.StartTime) {
			return nil, apperror.NewField(path+".end_time", "end_time must be after start_time")
		}
		if item.ID == uuid.Nil {
			item.ID = uuid.New()
		}
		item.Reason = strings.TrimSpace(item.Reason)
		if len(item.Reason) > 300 {
			return nil, apperror.NewField(path+".reason", "reason must be at most 300 characters")
		}
		normalized = append(normalized, item)
	}
	sort.SliceStable(normalized, func(i, j int) bool { return normalized[i].StartTime.Before(normalized[j].StartTime) })
	return normalized, nil
}

// NormalizeBookingSettings validates the booking policy and its online
// acceptance window.
func NormalizeBookingSettings(settings BookingSettings, prefix string) (BookingSettings, error) {
	if settings.MinNoticeMinutes < 0 || settings.MinNoticeMinutes > maxMinNoticeMinutes {
		return settings, apperror.NewField(prefix+".min_notice_minutes",
			fmt.Sprintf("min_notice_minutes must be between 0 and %d", maxMinNoticeMinutes))
	}
	if settings.BookingHorizonDays <= 0 || settings.BookingHorizonDays > maxBookingHorizonDays {
		return settings, apperror.NewField(prefix+".booking_horizon_days",
			fmt.Sprintf("booking_horizon_days must be between 1 and %d", maxBookingHorizonDays))
	}
	if settings.AppointmentGapMinutes < 0 || settings.AppointmentGapMinutes > maxAppointmentGapMinutes {
		return settings, apperror.NewField(prefix+".appointment_gap_minutes",
			fmt.Sprintf("appointment_gap_minutes must be between 0 and %d", maxAppointmentGapMinutes))
	}
	if settings.ReminderMinutesBefore < 0 || settings.ReminderMinutesBefore > maxMinNoticeMinutes {
		return settings, apperror.NewField(prefix+".reminder_minutes_before",
			fmt.Sprintf("reminder_minutes_before must be between 0 and %d", maxMinNoticeMinutes))
	}
	if settings.CancellationDeadlineHours < 0 || settings.CancellationDeadlineHours > maxCancellationDeadlineHours {
		return settings, apperror.NewField(prefix+".cancellation_deadline_hours",
			fmt.Sprintf("cancellation_deadline_hours must be between 0 and %d", maxCancellationDeadlineHours))
	}
	hours, err := NormalizeOnlineBookingHours(settings.OnlineBookingHours, prefix+".online_booking_hours")
	if err != nil {
		return settings, err
	}
	settings.OnlineBookingHours = hours
	return settings, nil
}

// NormalizeOnlineBookingHours validates the acceptance window. An open value
// equal to close means requests are accepted around the clock.
func NormalizeOnlineBookingHours(hours OnlineBookingHours, prefix string) (OnlineBookingHours, error) {
	if !hours.Enabled {
		return OnlineBookingHours{}, nil
	}
	open, err := parseClockMinutes(hours.Open, false)
	if err != nil {
		return hours, apperror.NewField(prefix+".open", "open must use HH:mm")
	}
	closeAt, err := parseClockMinutes(hours.Close, false)
	if err != nil {
		return hours, apperror.NewField(prefix+".close", "close must use HH:mm")
	}
	hours.Open = formatClockMinutes(open)
	hours.Close = formatClockMinutes(closeAt)
	return hours, nil
}

// Normalize validates the whole availability document. It is all-or-nothing so
// a caller can persist the result without partially applying an invalid change.
func (a Availability) Normalize() (*Availability, error) {
	loc, err := LoadLocation(a.Timezone)
	if err != nil {
		return nil, err
	}
	weekly, err := NormalizeWeeklyHours(a.WeeklyHours, "weekly_hours")
	if err != nil {
		return nil, err
	}
	overrides, err := NormalizeDateOverrides(a.DateOverrides, "date_overrides")
	if err != nil {
		return nil, err
	}
	blocked, err := NormalizeBlockedTimes(a.BlockedTimes, "blocked_times")
	if err != nil {
		return nil, err
	}
	settings, err := NormalizeBookingSettings(a.BookingSettings, "booking_settings")
	if err != nil {
		return nil, err
	}
	return &Availability{
		Timezone:        loc.String(),
		WeeklyHours:     weekly,
		DateOverrides:   overrides,
		BlockedTimes:    blocked,
		BookingSettings: settings,
	}, nil
}

// ResolveDay returns the schedule that applies to one local date. A date
// override always wins over the weekly schedule for the same date.
func (a Availability) ResolveDay(date time.Time, loc *time.Location) DayPlan {
	if loc == nil {
		loc = time.UTC
	}
	local := date.In(loc)
	key := local.Format(DateLayout)
	for _, override := range a.DateOverrides {
		if override.Date != key {
			continue
		}
		if override.Closed {
			return DayPlan{Closed: true}
		}
		if override.Mode == ModeExplicitSlots {
			starts := make([]time.Time, 0, len(override.ExplicitSlots))
			for _, slot := range override.ExplicitSlots {
				minutes, err := parseClockMinutes(slot.Start, false)
				if err != nil {
					continue
				}
				starts = append(starts, atLocalMinutes(local, minutes, loc))
			}
			if len(starts) == 0 {
				return DayPlan{Closed: true}
			}
			return DayPlan{Explicit: true, ExplicitStarts: starts}
		}
		return dayPlanFromPeriods(override.Periods, local, loc)
	}
	weekday := int(local.Weekday())
	for _, day := range a.WeeklyHours {
		if day.Weekday != weekday {
			continue
		}
		if day.Closed {
			return DayPlan{Closed: true}
		}
		return dayPlanFromPeriods(day.Periods, local, loc)
	}
	return DayPlan{Closed: true}
}

// IsBlocked reports whether a temporary closure overlaps the given range.
func (a Availability) IsBlocked(start, end time.Time) bool {
	for _, blocked := range a.BlockedTimes {
		if blocked.StartTime.Before(end) && blocked.EndTime.After(start) {
			return true
		}
	}
	return false
}

// OnlineBookingReopensAt reports when online requests reopen. A nil result
// means requests are being accepted right now.
func (a Availability) OnlineBookingReopensAt(now time.Time, loc *time.Location) *time.Time {
	hours := a.BookingSettings.OnlineBookingHours
	if !hours.Enabled {
		return nil
	}
	if loc == nil {
		loc = time.UTC
	}
	open, err := parseClockMinutes(hours.Open, false)
	if err != nil {
		return nil
	}
	closeAt, err := parseClockMinutes(hours.Close, false)
	if err != nil {
		return nil
	}
	if open == closeAt {
		return nil
	}
	local := now.In(loc)
	current := local.Hour()*60 + local.Minute()
	todayOpen := atLocalMinutes(local, open, loc)
	if closeAt > open {
		if current >= open && current < closeAt {
			return nil
		}
		if current < open {
			return &todayOpen
		}
		next := todayOpen.AddDate(0, 0, 1)
		return &next
	}
	// The window crosses midnight, so it is closed only between close and open.
	if current >= open || current < closeAt {
		return nil
	}
	return &todayOpen
}

// ParseDate reads a calendar date and rejects values such as 2026-02-31 that
// time.Parse would otherwise normalize into a different day.
func ParseDate(raw string) (time.Time, error) {
	value := strings.TrimSpace(raw)
	parsed, err := time.Parse(DateLayout, value)
	if err != nil || parsed.Format(DateLayout) != value {
		return time.Time{}, apperror.New(apperror.Invalid, "date must use YYYY-MM-DD")
	}
	return parsed, nil
}

// LoadLocation resolves a business timezone, defaulting to Tehran when unset.
func LoadLocation(zone string) (*time.Location, error) {
	value := strings.TrimSpace(zone)
	if value == "" {
		value = "Asia/Tehran"
	}
	loc, err := time.LoadLocation(value)
	if err != nil {
		return nil, apperror.NewField("timezone", "timezone must be a valid IANA timezone")
	}
	return loc, nil
}

func dayPlanFromPeriods(periods []Period, local time.Time, loc *time.Location) DayPlan {
	ranges := make([]TimeRange, 0, len(periods))
	for _, period := range periods {
		open, err := parseClockMinutes(period.Open, false)
		if err != nil {
			continue
		}
		closeAt, err := parseClockMinutes(period.Close, true)
		if err != nil {
			continue
		}
		ranges = append(ranges, TimeRange{
			Start: atLocalMinutes(local, open, loc),
			End:   atLocalMinutes(local, closeAt, loc),
		})
	}
	if len(ranges) == 0 {
		return DayPlan{Closed: true}
	}
	return DayPlan{Periods: ranges}
}

func atLocalMinutes(local time.Time, minutes int, loc *time.Location) time.Time {
	y, m, d := local.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, loc).Add(time.Duration(minutes) * time.Minute)
}

func normalizePeriods(periods []Period, path string) ([]Period, error) {
	type bounds struct {
		open  int
		close int
	}
	parsed := make([]bounds, 0, len(periods))
	for index, period := range periods {
		itemPath := fmt.Sprintf("%s[%d]", path, index)
		open, err := parseClockMinutes(period.Open, false)
		if err != nil {
			return nil, apperror.NewField(itemPath+".open", "open must use HH:mm")
		}
		closeAt, err := parseClockMinutes(period.Close, true)
		if err != nil {
			return nil, apperror.NewField(itemPath+".close", "close must use HH:mm or 24:00")
		}
		if closeAt <= open {
			return nil, apperror.NewField(itemPath+".close", "close must be after open")
		}
		parsed = append(parsed, bounds{open: open, close: closeAt})
	}
	sort.SliceStable(parsed, func(i, j int) bool { return parsed[i].open < parsed[j].open })
	normalized := make([]Period, 0, len(parsed))
	for index, item := range parsed {
		if index > 0 && item.open < parsed[index-1].close {
			return nil, apperror.NewField(fmt.Sprintf("%s[%d].open", path, index), "periods must not overlap")
		}
		normalized = append(normalized, Period{Open: formatClockMinutes(item.open), Close: formatClockMinutes(item.close)})
	}
	return normalized, nil
}

func normalizeExplicitSlots(slots []ExplicitSlot, path string) ([]ExplicitSlot, error) {
	minutes := make([]int, 0, len(slots))
	seen := map[int]bool{}
	for index, slot := range slots {
		itemPath := fmt.Sprintf("%s[%d].start", path, index)
		value, err := parseClockMinutes(slot.Start, false)
		if err != nil {
			return nil, apperror.NewField(itemPath, "start must use HH:mm")
		}
		if seen[value] {
			return nil, apperror.NewField(itemPath, "start must be unique")
		}
		seen[value] = true
		minutes = append(minutes, value)
	}
	sort.Ints(minutes)
	normalized := make([]ExplicitSlot, 0, len(minutes))
	for _, value := range minutes {
		normalized = append(normalized, ExplicitSlot{Start: formatClockMinutes(value)})
	}
	return normalized, nil
}

// parseClockMinutes reads HH:mm as minutes after local midnight. End-of-day
// values accept 24:00 so a shift can run until midnight.
func parseClockMinutes(raw string, allowEndOfDay bool) (int, error) {
	value := strings.TrimSpace(raw)
	if allowEndOfDay && (value == "24:00" || value == "23:59:59") {
		return minutesPerDay, nil
	}
	if !clockPattern.MatchString(value) {
		return 0, fmt.Errorf("invalid clock value %q", raw)
	}
	hours := int(value[0]-'0')*10 + int(value[1]-'0')
	mins := int(value[3]-'0')*10 + int(value[4]-'0')
	return hours*60 + mins, nil
}

func formatClockMinutes(minutes int) string {
	if minutes >= minutesPerDay {
		return "24:00"
	}
	return fmt.Sprintf("%02d:%02d", minutes/60, minutes%60)
}
