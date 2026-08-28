package httpapi

import (
	"time"

	"github.com/gin-gonic/gin"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// availabilityRequest is the whole schedule. Sending it replaces everything
// atomically: if any part is invalid, nothing is stored.
type availabilityRequest struct {
	Timezone      string                 `json:"timezone"`
	WeeklyHours   []common.WeeklyHours   `json:"weekly_hours"`
	WorkingHours  []common.WorkingPeriod `json:"working_hours"`
	DateOverrides []common.DateOverride  `json:"date_overrides"`
	BlockedTimes  []common.BlockedTime   `json:"blocked_times"`
	// A nil booking_settings keeps the stored policy rather than resetting it.
	BookingSettings *common.BookingSettings `json:"booking_settings"`
}

func (h handler) getAvailability(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	from, okFrom := optionalDate(c, "from")
	if !okFrom {
		return
	}
	to, okTo := optionalDate(c, "to")
	if !okTo {
		return
	}
	if from != nil && to != nil && to.Before(*from) {
		fail(c, apperror.NewField("to", "to must not be before from"))
		return
	}
	availability, err := h.services.Availability.Get(c.Request.Context(), actorID, role, businessID, from, to)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "availability", availability, nil)
}

func (h handler) replaceAvailability(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	var req availabilityRequest
	if !bind(c, &req) {
		return
	}
	// The legacy working_hours array is still accepted and each weekday maps
	// onto a single period.
	weekly := req.WeeklyHours
	if len(weekly) == 0 && len(req.WorkingHours) > 0 {
		if err := common.ValidateWorkingHours(req.WorkingHours); err != nil {
			fail(c, err)
			return
		}
		weekly = common.WeeklyFromLegacy(req.WorkingHours)
	}
	input := common.Availability{
		Timezone:      req.Timezone,
		WeeklyHours:   weekly,
		DateOverrides: req.DateOverrides,
		BlockedTimes:  req.BlockedTimes,
	}
	if req.BookingSettings != nil {
		input.BookingSettings = *req.BookingSettings
	} else {
		current, err := h.services.Availability.Get(c.Request.Context(), *actingUser.ID, role, businessID, nil, nil)
		if err != nil {
			fail(c, err)
			return
		}
		input.BookingSettings = current.BookingSettings
	}
	availability, err := h.services.Availability.Replace(c.Request.Context(), actingUser, role, businessID, input)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "availability updated", availability, nil)
}

// dateOverrideRequest replaces one date, including its entire explicit slot
// list, so the frontend can add and remove single hours and save them.
type dateOverrideRequest struct {
	Closed        bool                  `json:"closed"`
	Mode          common.OverrideMode   `json:"mode"`
	Periods       []common.Period       `json:"periods"`
	ExplicitSlots []common.ExplicitSlot `json:"explicit_slots"`
}

func (h handler) setAvailabilityDate(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	var req dateOverrideRequest
	if !bind(c, &req) {
		return
	}
	override, err := h.services.Availability.SetDate(c.Request.Context(), actingUser, role, businessID, c.Param("date"), common.DateOverride{
		Closed:        req.Closed,
		Mode:          req.Mode,
		Periods:       req.Periods,
		ExplicitSlots: req.ExplicitSlots,
	})
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "availability date updated", override, nil)
}

func (h handler) deleteAvailabilityDate(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	if err := h.services.Availability.DeleteDate(c.Request.Context(), actingUser, role, businessID, c.Param("date")); err != nil {
		fail(c, err)
		return
	}
	noContent(c, "availability date removed; the date follows the weekly schedule again")
}

func optionalDate(c *gin.Context, name string) (*time.Time, bool) {
	raw := c.Query(name)
	if raw == "" {
		return nil, true
	}
	parsed, err := common.ParseDate(raw)
	if err != nil {
		fail(c, apperror.NewField(name, name+" must use YYYY-MM-DD"))
		return nil, false
	}
	return &parsed, true
}
