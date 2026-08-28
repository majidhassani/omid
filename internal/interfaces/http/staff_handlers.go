package httpapi

import (
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/application"
	"github.com/majid/omid-booking/internal/domain/common"
)

// updateStaffRequest is a partial edit. An omitted field is left alone; an
// explicitly empty assigned_service_ids means the member can perform every
// service.
type updateStaffRequest struct {
	Name               *string                `json:"name" binding:"omitempty,max=160"`
	Bio                *string                `json:"bio" binding:"omitempty,max=1000"`
	Active             *bool                  `json:"active"`
	UserID             optionalUUID           `json:"user_id"`
	AssignedServiceIDs []uuid.UUID            `json:"assigned_service_ids"`
	WeeklyHours        []common.WeeklyHours   `json:"weekly_hours"`
	WorkingHours       []common.WorkingPeriod `json:"working_hours"`
}

func (h handler) updateStaff(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	staffID, okParam := uuidParam(c, "staff_id")
	if !okParam {
		return
	}
	var req updateStaffRequest
	if !bind(c, &req) {
		return
	}
	member, err := h.services.Business.UpdateStaff(c.Request.Context(), actingUser, role, businessID, staffID,
		application.UpdateStaffInput{
			Name:               req.Name,
			Bio:                req.Bio,
			Active:             req.Active,
			UserID:             application.OptionalUUID{Set: req.UserID.Set, Value: req.UserID.Value},
			AssignedServiceIDs: req.AssignedServiceIDs,
			WeeklyHours:        req.WeeklyHours,
			WorkingHours:       req.WorkingHours,
		})
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "staff member updated", member, nil)
}

// archiveStaff takes a member off the roster. It is deliberately not a hard
// delete: their past bookings stay exactly as they were.
func (h handler) archiveStaff(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	staffID, okParam := uuidParam(c, "staff_id")
	if !okParam {
		return
	}
	result, err := h.services.Business.ArchiveStaff(c.Request.Context(), actingUser, role, businessID, staffID)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "staff member archived", result, nil)
}

// businessStats is the owner dashboard summary.
func (h handler) businessStats(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	from, to, okRange := dateRange(c)
	if !okRange {
		return
	}
	summary, err := h.services.Stats.ForBusiness(c.Request.Context(), actorID, role, businessID, from, to)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "business statistics", summary, nil)
}

// adminStats is the superadmin dashboard summary across every business.
func (h handler) adminStats(c *gin.Context) {
	_, role, okActor := actor(c)
	if !okActor {
		return
	}
	from, to, okRange := dateRange(c)
	if !okRange {
		return
	}
	summary, err := h.services.Stats.ForPlatform(c.Request.Context(), role, from, to)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "platform statistics", summary, nil)
}

// createPreviewToken mints a short-lived link that shows an unpublished page
// exactly as a customer would see it. The link only reads: booking stays closed.
func (h handler) createPreviewToken(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	token, err := h.services.Business.IssuePreviewToken(c.Request.Context(), actorID, role, businessID)
	if err != nil {
		fail(c, err)
		return
	}
	created(c, "preview link issued", token)
}
