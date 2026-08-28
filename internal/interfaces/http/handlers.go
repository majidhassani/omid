package httpapi

import (
	"encoding/json"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/application"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/file"
	"github.com/majid/omid-booking/internal/domain/otp"
	"github.com/majid/omid-booking/internal/domain/review"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/config"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type handler struct {
	services application.Services
	files    file.Repository
	cfg      config.Config
}

func (h handler) health(c *gin.Context) {
	ok(c, "ok", gin.H{"status": "healthy", "time": time.Now().UTC()}, nil)
}

type registerRequest struct {
	Username string `json:"username" binding:"required,min=3,max=80"`
	Password string `json:"password" binding:"required,min=8,max=72"`
	FullName string `json:"full_name" binding:"max=120"`
	Role     string `json:"role" binding:"omitempty,oneof=CUSTOMER BUSINESS_OWNER STAFF"`
}

func (h handler) register(c *gin.Context) {
	var req registerRequest
	if !bind(c, &req) {
		return
	}
	role, err := user.ParseRole(req.Role)
	if err != nil {
		fail(c, err)
		return
	}
	result, err := h.services.Auth.Register(c.Request.Context(), application.RegisterInput{
		Username: req.Username,
		Password: req.Password,
		FullName: req.FullName,
		Role:     role,
	}, requestContext(c))
	if err != nil {
		fail(c, err)
		return
	}
	created(c, "registered", result)
}

type loginRequest struct {
	Username string `json:"username" binding:"required"`
	Password string `json:"password" binding:"required"`
}

func (h handler) login(c *gin.Context) {
	var req loginRequest
	if !bind(c, &req) {
		return
	}
	result, err := h.services.Auth.Login(c.Request.Context(), application.LoginInput{Username: req.Username, Password: req.Password}, requestContext(c))
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "logged in", result, nil)
}

// requestContext captures the caller details used for OTP rate limiting and
// for labelling refresh sessions.
func requestContext(c *gin.Context) application.RequestContext {
	return application.RequestContext{ClientIP: c.ClientIP(), UserAgent: c.GetHeader("User-Agent")}
}

type refreshRequest struct {
	RefreshToken string `json:"refresh_token" binding:"required"`
}

func (h handler) refreshSession(c *gin.Context) {
	var req refreshRequest
	if !bind(c, &req) {
		return
	}
	result, err := h.services.Auth.Refresh(c.Request.Context(), req.RefreshToken, requestContext(c))
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "session refreshed", result, nil)
}

type logoutRequest struct {
	RefreshToken string `json:"refresh_token"`
	AllSessions  bool   `json:"all_sessions"`
}

func (h handler) logout(c *gin.Context) {
	userID, _, okActor := actor(c)
	if !okActor {
		return
	}
	var req logoutRequest
	if !bind(c, &req) {
		return
	}
	revoked, err := h.services.Auth.Logout(c.Request.Context(), userID, req.RefreshToken, req.AllSessions)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "signed out", gin.H{"revoked_sessions": revoked}, nil)
}

type otpRequest struct {
	Phone   string      `json:"phone" binding:"required"`
	Purpose otp.Purpose `json:"purpose" binding:"required,oneof=REGISTER LOGIN"`
}

func (h handler) requestOTP(c *gin.Context) {
	var req otpRequest
	if !bind(c, &req) {
		return
	}
	result, err := h.services.Auth.RequestOTP(c.Request.Context(), req.Phone, req.Purpose, requestContext(c))
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "verification code sent", result, nil)
}

type otpVerifyRequest struct {
	Phone    string      `json:"phone" binding:"required"`
	Code     string      `json:"code" binding:"required"`
	Purpose  otp.Purpose `json:"purpose" binding:"omitempty,oneof=REGISTER LOGIN"`
	FullName string      `json:"full_name" binding:"max=120"`
	Role     user.Role   `json:"role" binding:"omitempty,oneof=BUSINESS_OWNER"`
}

func (h handler) verifyOTP(c *gin.Context) {
	var req otpVerifyRequest
	if !bind(c, &req) {
		return
	}
	result, err := h.services.Auth.VerifyOTP(c.Request.Context(), req.Phone, req.Code, req.FullName, req.Purpose, req.Role, requestContext(c))
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "phone verified", result, nil)
}

func (h handler) me(c *gin.Context) {
	id, _, okActor := actor(c)
	if !okActor {
		return
	}
	u, err := h.services.Auth.Me(c.Request.Context(), id)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "current user", u, nil)
}

type createBusinessRequest struct {
	OwnerID          *uuid.UUID              `json:"owner_id"`
	Slug             string                  `json:"slug" binding:"required"`
	Name             string                  `json:"name" binding:"required,max=160"`
	Description      string                  `json:"description" binding:"max=2000"`
	Category         string                  `json:"category" binding:"required,max=80"`
	Address          string                  `json:"address" binding:"max=300"`
	Latitude         float64                 `json:"latitude" binding:"required,gte=-90,lte=90"`
	Longitude        float64                 `json:"longitude" binding:"required,gte=-180,lte=180"`
	Phone            string                  `json:"phone" binding:"max=40"`
	LogoFileID       *uuid.UUID              `json:"logo_file_id"`
	ThemeColors      *business.ThemeColors   `json:"theme_colors"`
	Branding         *business.Branding      `json:"branding"`
	CoverImageURL    string                  `json:"cover_image_url" binding:"omitempty,url"`
	GalleryImageURLs []string                `json:"gallery_image_urls"`
	WorkingHours     []common.WorkingPeriod  `json:"working_hours"`
	WeeklyHours      []common.WeeklyHours    `json:"weekly_hours"`
	Timezone         string                  `json:"timezone" binding:"omitempty,max=80"`
	BookingSettings  *common.BookingSettings `json:"booking_settings"`
	Status           business.Status         `json:"status"`
}

func (h handler) createBusiness(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	var req createBusinessRequest
	if !bind(c, &req) {
		return
	}
	b, err := h.services.Business.CreateBusiness(c.Request.Context(), actorID, role, application.CreateBusinessInput{
		OwnerID:          req.OwnerID,
		Slug:             req.Slug,
		Name:             req.Name,
		Description:      req.Description,
		Category:         req.Category,
		Address:          req.Address,
		Latitude:         req.Latitude,
		Longitude:        req.Longitude,
		Phone:            req.Phone,
		LogoFileID:       req.LogoFileID,
		ThemeColors:      req.ThemeColors,
		Branding:         req.Branding,
		CoverImageURL:    req.CoverImageURL,
		GalleryImageURLs: req.GalleryImageURLs,
		WorkingHours:     req.WorkingHours,
		WeeklyHours:      req.WeeklyHours,
		Timezone:         req.Timezone,
		BookingSettings:  req.BookingSettings,
		Status:           req.Status,
	})
	if err != nil {
		fail(c, err)
		return
	}
	created(c, "business created", b)
}

func (h handler) searchBusinesses(c *gin.Context) {
	filter := business.SearchFilter{
		Category:   c.Query("category"),
		Service:    c.Query("service_type"),
		Sort:       c.Query("sort"),
		Pagination: page(c),
	}
	var err error
	if filter.Latitude, err = optionalFloat(c, "lat"); err != nil {
		fail(c, err)
		return
	}
	if filter.Longitude, err = optionalFloat(c, "lng"); err != nil {
		fail(c, err)
		return
	}
	if filter.RadiusKM, err = optionalFloat(c, "radius_km"); err != nil {
		fail(c, err)
		return
	}
	if filter.MinRating, err = optionalFloat(c, "rating"); err != nil {
		fail(c, err)
		return
	}
	if raw := strings.TrimSpace(c.Query("open_now")); raw != "" {
		value, err := strconv.ParseBool(raw)
		if err != nil {
			fail(c, apperror.New(apperror.Invalid, "open_now must be a boolean"))
			return
		}
		filter.OpenNow = &value
	}
	items, total, err := h.services.Business.SearchBusinesses(c.Request.Context(), filter)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "businesses", gin.H{"items": items}, filter.Pagination.Meta(total))
}

func (h handler) getBusiness(c *gin.Context) {
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	b, err := h.services.Business.GetBusiness(c.Request.Context(), businessID)
	if err != nil {
		fail(c, err)
		return
	}
	services, _ := h.services.Business.ListServices(c.Request.Context(), businessID, true)
	staffMembers, _ := h.services.Business.ListStaff(c.Request.Context(), businessID, true)
	ok(c, "business details", gin.H{"business": b, "services": services, "staff": staffMembers}, nil)
}

// getPublicBusiness serves the customer-facing page. A preview_token stands in
// for publication so an owner can review the page before it goes live; the
// response marks that mode and reports booking as closed.
func (h handler) getPublicBusiness(c *gin.Context) {
	result, err := h.services.Business.GetPublicBusiness(c.Request.Context(),
		c.Param("slug"), c.Query("preview_token"))
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "public business", result, nil)
}

func (h handler) listMyBusinesses(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	items, err := h.services.Business.ListMyBusinesses(c.Request.Context(), actorID, role)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "my businesses", gin.H{"items": items}, nil)
}

// optionalUUID tells an omitted field apart from an explicit null, so
// "logo_file_id": null clears the logo while leaving it out changes nothing.
type optionalUUID struct {
	Set   bool
	Value *uuid.UUID
}

func (o *optionalUUID) UnmarshalJSON(data []byte) error {
	o.Set = true
	if string(data) == "null" {
		o.Value = nil
		return nil
	}
	var id uuid.UUID
	if err := json.Unmarshal(data, &id); err != nil {
		return err
	}
	o.Value = &id
	return nil
}

type updateBusinessRequest struct {
	Slug             *string                 `json:"slug"`
	Name             *string                 `json:"name"`
	Description      *string                 `json:"description"`
	Category         *string                 `json:"category"`
	Address          *string                 `json:"address"`
	Latitude         *float64                `json:"latitude"`
	Longitude        *float64                `json:"longitude"`
	Phone            *string                 `json:"phone"`
	LogoFileID       optionalUUID            `json:"logo_file_id"`
	ThemeColors      *business.ThemeColors   `json:"theme_colors"`
	Branding         *business.Branding      `json:"branding"`
	CoverImageURL    *string                 `json:"cover_image_url"`
	GalleryImageURLs []string                `json:"gallery_image_urls"`
	WorkingHours     []common.WorkingPeriod  `json:"working_hours"`
	WeeklyHours      []common.WeeklyHours    `json:"weekly_hours"`
	Timezone         *string                 `json:"timezone"`
	BookingSettings  *common.BookingSettings `json:"booking_settings"`
	Status           *business.Status        `json:"status"`
}

func (h handler) updateBusiness(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	var req updateBusinessRequest
	if !bind(c, &req) {
		return
	}
	b, err := h.services.Business.UpdateBusiness(c.Request.Context(), actorID, role, businessID, application.UpdateBusinessInput{
		Slug:             req.Slug,
		Name:             req.Name,
		Description:      req.Description,
		Category:         req.Category,
		Address:          req.Address,
		Latitude:         req.Latitude,
		Longitude:        req.Longitude,
		Phone:            req.Phone,
		LogoFileID:       application.OptionalUUID{Set: req.LogoFileID.Set, Value: req.LogoFileID.Value},
		ThemeColors:      req.ThemeColors,
		Branding:         req.Branding,
		CoverImageURL:    req.CoverImageURL,
		GalleryImageURLs: req.GalleryImageURLs,
		WorkingHours:     req.WorkingHours,
		WeeklyHours:      req.WeeklyHours,
		Timezone:         req.Timezone,
		BookingSettings:  req.BookingSettings,
		Status:           req.Status,
	})
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "business updated", b, nil)
}

func (h handler) checkSlugAvailability(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	slug := strings.TrimSpace(c.Query("slug"))
	if slug == "" {
		fail(c, apperror.NewField("slug", "slug query parameter is required"))
		return
	}
	result, err := h.services.Business.CheckSlug(c.Request.Context(), actorID, role, slug)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "slug availability", result, nil)
}

func (h handler) publishBusiness(c *gin.Context) {
	h.setPublished(c, true)
}

func (h handler) unpublishBusiness(c *gin.Context) {
	h.setPublished(c, false)
}

func (h handler) setPublished(c *gin.Context, published bool) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	b, err := h.services.Business.SetPublished(c.Request.Context(), actingUser, role, businessID, published)
	if err != nil {
		fail(c, err)
		return
	}
	message := "business unpublished"
	if published {
		message = "business published"
	}
	ok(c, message, b, nil)
}

type createServiceRequest struct {
	SortOrder       *int   `json:"sort_order" binding:"omitempty,min=0,max=10000"`
	Name            string `json:"name" binding:"required,max=160"`
	Description     string `json:"description" binding:"max=1000"`
	DurationMinutes int    `json:"duration_minutes" binding:"required,min=5,max=1440"`
	PriceRials      int64  `json:"price_rials" binding:"min=0"`
	Active          *bool  `json:"active"`
}

func (h handler) createService(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	var req createServiceRequest
	if !bind(c, &req) {
		return
	}
	svc, err := h.services.Business.CreateService(c.Request.Context(), actorID, role, businessID, application.CreateServiceInput{
		Name:            req.Name,
		Description:     req.Description,
		DurationMinutes: req.DurationMinutes,
		PriceRials:      req.PriceRials,
		Active:          req.Active,
		SortOrder:       req.SortOrder,
	})
	if err != nil {
		fail(c, err)
		return
	}
	created(c, "service created", svc)
}

type updateServiceRequest struct {
	SortOrder       *int    `json:"sort_order" binding:"omitempty,min=0,max=10000"`
	Name            *string `json:"name"`
	Description     *string `json:"description"`
	DurationMinutes *int    `json:"duration_minutes"`
	PriceRials      *int64  `json:"price_rials"`
	Active          *bool   `json:"active"`
}

func (h handler) updateService(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	serviceID, okParam := uuidParam(c, "service_id")
	if !okParam {
		return
	}
	var req updateServiceRequest
	if !bind(c, &req) {
		return
	}
	item, err := h.services.Business.UpdateService(c.Request.Context(), actorID, role, businessID, serviceID, application.UpdateServiceInput{
		Name: req.Name, Description: req.Description, DurationMinutes: req.DurationMinutes,
		PriceRials: req.PriceRials, Active: req.Active, SortOrder: req.SortOrder,
	})
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "service updated", item, nil)
}

func (h handler) deleteService(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	serviceID, okParam := uuidParam(c, "service_id")
	if !okParam {
		return
	}
	if err := h.services.Business.DeleteService(c.Request.Context(), actorID, role, businessID, serviceID); err != nil {
		fail(c, err)
		return
	}
	noContent(c, "service deleted")
}

func (h handler) listServices(c *gin.Context) {
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	items, err := h.services.Business.ListServices(c.Request.Context(), businessID, true)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "services", gin.H{"items": items}, nil)
}

type createStaffRequest struct {
	UserID             *uuid.UUID             `json:"user_id"`
	Name               string                 `json:"name" binding:"required,max=160"`
	Bio                string                 `json:"bio" binding:"max=1000"`
	AssignedServiceIDs []uuid.UUID            `json:"assigned_service_ids"`
	WorkingHours       []common.WorkingPeriod `json:"working_hours"`
	WeeklyHours        []common.WeeklyHours   `json:"weekly_hours"`
}

func (h handler) createStaff(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	var req createStaffRequest
	if !bind(c, &req) {
		return
	}
	member, err := h.services.Business.CreateStaff(c.Request.Context(), actorID, role, businessID, application.CreateStaffInput{
		UserID:             req.UserID,
		Name:               req.Name,
		Bio:                req.Bio,
		AssignedServiceIDs: req.AssignedServiceIDs,
		WorkingHours:       req.WorkingHours,
		WeeklyHours:        req.WeeklyHours,
	})
	if err != nil {
		fail(c, err)
		return
	}
	created(c, "staff member created", member)
}

func (h handler) listStaff(c *gin.Context) {
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	items, err := h.services.Business.ListStaff(c.Request.Context(), businessID, true)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "staff", gin.H{"items": items}, nil)
}

func (h handler) availableSlots(c *gin.Context) {
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	serviceID, okID := uuidQuery(c, "service_id", true)
	if !okID {
		return
	}
	var staffID *uuid.UUID
	if raw := strings.TrimSpace(c.Query("staff_id")); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			fail(c, apperror.New(apperror.Invalid, "invalid staff_id"))
			return
		}
		staffID = &id
	}
	// The date is a calendar day read in the business timezone, so it is passed
	// through as text rather than as an instant.
	slots, err := h.services.Business.AvailableSlots(c.Request.Context(), businessID, serviceID, staffID, strings.TrimSpace(c.Query("date")))
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "available slots", gin.H{"items": slots}, nil)
}

type createBookingRequest struct {
	BusinessID uuid.UUID  `json:"business_id" binding:"required"`
	ServiceID  uuid.UUID  `json:"service_id" binding:"required"`
	StaffID    *uuid.UUID `json:"staff_id"`
	StartTime  time.Time  `json:"start_time" binding:"required"`
	Notes      string     `json:"notes" binding:"max=1000"`
}

type createGuestBookingRequest struct {
	BusinessID    uuid.UUID  `json:"business_id" binding:"required"`
	ServiceID     uuid.UUID  `json:"service_id" binding:"required"`
	StaffID       *uuid.UUID `json:"staff_id"`
	StartTime     time.Time  `json:"start_time" binding:"required"`
	CustomerName  string     `json:"customer_name" binding:"required,max=120"`
	CustomerPhone string     `json:"customer_phone" binding:"required,max=40"`
	Notes         string     `json:"notes" binding:"max=1000"`
}

func (h handler) createGuestBooking(c *gin.Context) {
	var req createGuestBookingRequest
	if !bind(c, &req) {
		return
	}
	bk, err := h.services.Booking.CreateGuestBooking(c.Request.Context(), application.CreateBookingInput{
		BusinessID: req.BusinessID, ServiceID: req.ServiceID, StaffID: req.StaffID, StartTime: req.StartTime,
		CustomerName: req.CustomerName, CustomerPhone: req.CustomerPhone, Notes: req.Notes,
	})
	if err != nil {
		fail(c, err)
		return
	}
	// The appointment is already final, so the customer gets its tracking
	// details straight away and the owner has nothing to approve.
	created(c, "booking confirmed", gin.H{
		"booking_id":     bk.ID,
		"status":         bk.Status,
		"tracking_token": bk.TrackingToken,
		"start_time":     bk.StartTime.Format(time.RFC3339),
		"end_time":       bk.EndTime.Format(time.RFC3339),
	})
}

type manualBookingRequest struct {
	ServiceID     uuid.UUID  `json:"service_id" binding:"required"`
	StaffID       *uuid.UUID `json:"staff_id"`
	StartTime     time.Time  `json:"start_time" binding:"required"`
	CustomerName  string     `json:"customer_name" binding:"required,max=120"`
	CustomerPhone string     `json:"customer_phone" binding:"required,max=40"`
	Notes         string     `json:"notes" binding:"max=1000"`
}

// createManualBooking records an appointment the owner took by phone or in
// person. Repeating the request with the same Idempotency-Key returns the
// booking that was already created instead of making a second one.
func (h handler) createManualBooking(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	var req manualBookingRequest
	if !bind(c, &req) {
		return
	}
	bk, replayed, err := h.services.Booking.CreateManualBooking(c.Request.Context(), actingUser, role, businessID, application.CreateBookingInput{
		BusinessID:     businessID,
		ServiceID:      req.ServiceID,
		StaffID:        req.StaffID,
		StartTime:      req.StartTime,
		CustomerName:   req.CustomerName,
		CustomerPhone:  req.CustomerPhone,
		Notes:          req.Notes,
		IdempotencyKey: strings.TrimSpace(c.GetHeader("Idempotency-Key")),
	})
	if err != nil {
		fail(c, err)
		return
	}
	if replayed {
		ok(c, "booking already recorded for this idempotency key", bk, nil)
		return
	}
	created(c, "booking created", bk)
}

func (h handler) getGuestBooking(c *gin.Context) {
	bookingID, okParam := uuidParam(c, "booking_id")
	if !okParam {
		return
	}
	bk, err := h.services.Booking.GetGuestBooking(c.Request.Context(), bookingID, trackingToken(c))
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "booking", bk, nil)
}

func (h handler) cancelGuestBooking(c *gin.Context) {
	bookingID, okParam := uuidParam(c, "booking_id")
	if !okParam {
		return
	}
	bk, err := h.services.Booking.CancelGuestBooking(c.Request.Context(), bookingID, trackingToken(c))
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "booking cancelled", bk, nil)
}

func trackingToken(c *gin.Context) string {
	if token := strings.TrimSpace(c.Query("token")); token != "" {
		return token
	}
	return strings.TrimSpace(c.GetHeader("X-Tracking-Token"))
}

func (h handler) createBooking(c *gin.Context) {
	customerID, _, okActor := actor(c)
	if !okActor {
		return
	}
	var req createBookingRequest
	if !bind(c, &req) {
		return
	}
	bk, err := h.services.Booking.CreateBooking(c.Request.Context(), customerID, application.CreateBookingInput{
		BusinessID: req.BusinessID,
		ServiceID:  req.ServiceID,
		StaffID:    req.StaffID,
		StartTime:  req.StartTime,
		Notes:      req.Notes,
	})
	if err != nil {
		fail(c, err)
		return
	}
	created(c, "booking created", bk)
}

func (h handler) listMyBookings(c *gin.Context) {
	customerID, _, okActor := actor(c)
	if !okActor {
		return
	}
	p := page(c)
	items, total, err := h.services.Booking.ListCustomerBookings(c.Request.Context(), customerID, p)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "bookings", gin.H{"items": items}, p.Meta(total))
}

func (h handler) cancelBooking(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	bookingID, okParam := uuidParam(c, "booking_id")
	if !okParam {
		return
	}
	bk, err := h.services.Booking.CancelBooking(c.Request.Context(), actorID, role, bookingID)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "booking cancelled", bk, nil)
}

func (h handler) listBusinessBookings(c *gin.Context) {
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
	p := page(c)
	items, total, err := h.services.Booking.ListBusinessBookings(c.Request.Context(), actorID, role, businessID, from, to, p)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "business bookings", gin.H{"items": items}, p.Meta(total))
}

type updateBookingStatusRequest struct {
	Status booking.Status `json:"status" binding:"required"`
}

func (h handler) updateBusinessBookingStatus(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	bookingID, okParam := uuidParam(c, "booking_id")
	if !okParam {
		return
	}
	var req updateBookingStatusRequest
	if !bind(c, &req) {
		return
	}
	bk, err := h.services.Booking.UpdateBusinessBookingStatus(c.Request.Context(), actingUser, role, businessID, bookingID, req.Status)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "booking status updated", bk, nil)
}

func (h handler) listStaffBookings(c *gin.Context) {
	actorID, role, okActor := actor(c)
	if !okActor {
		return
	}
	staffID, okParam := uuidParam(c, "staff_id")
	if !okParam {
		return
	}
	from, to, okRange := dateRange(c)
	if !okRange {
		return
	}
	p := page(c)
	items, total, err := h.services.Booking.ListStaffBookings(c.Request.Context(), actorID, role, staffID, from, to, p)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "staff bookings", gin.H{"items": items}, p.Meta(total))
}

type createReviewRequest struct {
	BookingID uuid.UUID `json:"booking_id" binding:"required"`
	Rating    int       `json:"rating" binding:"required,min=1,max=5"`
	Comment   string    `json:"comment" binding:"max=2000"`
	ImageURLs []string  `json:"image_urls"`
}

func (h handler) createReview(c *gin.Context) {
	customerID, _, okActor := actor(c)
	if !okActor {
		return
	}
	var req createReviewRequest
	if !bind(c, &req) {
		return
	}
	rv, err := h.services.Review.CreateReview(c.Request.Context(), customerID, application.CreateReviewInput{
		BookingID: req.BookingID,
		Rating:    req.Rating,
		Comment:   req.Comment,
		ImageURLs: req.ImageURLs,
	})
	if err != nil {
		fail(c, err)
		return
	}
	created(c, "review created", rv)
}

func (h handler) listReviews(c *gin.Context) {
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	p := page(c)
	items, total, err := h.services.Review.ListBusinessReviews(c.Request.Context(), businessID, p)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "reviews", gin.H{"items": items}, p.Meta(total))
}

func (h handler) addFavorite(c *gin.Context) {
	userID, _, okActor := actor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	if err := h.services.Favorite.Add(c.Request.Context(), userID, businessID); err != nil {
		fail(c, err)
		return
	}
	noContent(c, "favorite added")
}

func (h handler) removeFavorite(c *gin.Context) {
	userID, _, okActor := actor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	if err := h.services.Favorite.Remove(c.Request.Context(), userID, businessID); err != nil {
		fail(c, err)
		return
	}
	noContent(c, "favorite removed")
}

func (h handler) listFavorites(c *gin.Context) {
	userID, _, okActor := actor(c)
	if !okActor {
		return
	}
	p := page(c)
	items, total, err := h.services.Favorite.List(c.Request.Context(), userID, p)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "favorites", gin.H{"items": items}, p.Meta(total))
}

type createReferralRequest struct {
	BusinessID      uuid.UUID `json:"business_id" binding:"required"`
	ReceiverName    string    `json:"receiver_name" binding:"max=120"`
	ReceiverContact string    `json:"receiver_contact" binding:"max=160"`
	Message         string    `json:"message" binding:"max=1000"`
}

func (h handler) createReferral(c *gin.Context) {
	userID, _, okActor := actor(c)
	if !okActor {
		return
	}
	var req createReferralRequest
	if !bind(c, &req) {
		return
	}
	ref, err := h.services.Referral.Create(c.Request.Context(), userID, application.CreateReferralInput{
		BusinessID:      req.BusinessID,
		ReceiverName:    req.ReceiverName,
		ReceiverContact: req.ReceiverContact,
		Message:         req.Message,
	})
	if err != nil {
		fail(c, err)
		return
	}
	created(c, "referral created", ref)
}

// Every admin listing takes the same shape: q for free text, typed filters,
// sort as "column:direction", and page/per_page. One frontend table component
// can drive all of them.

func (h handler) adminListUsers(c *gin.Context) {
	_, role, okActor := actor(c)
	if !okActor {
		return
	}
	filter := user.ListFilter{
		Search:     c.Query("q"),
		Sort:       c.Query("sort"),
		Pagination: page(c),
	}
	if raw := strings.TrimSpace(c.Query("role")); raw != "" {
		parsed, err := user.ParseRole(raw)
		if err != nil {
			fail(c, err)
			return
		}
		filter.Role = &parsed
	}
	items, total, err := h.services.Admin.ListUsers(c.Request.Context(), role, filter)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "users", gin.H{"items": items}, filter.Pagination.Meta(total))
}

func (h handler) adminListBusinesses(c *gin.Context) {
	_, role, okActor := actor(c)
	if !okActor {
		return
	}
	filter := business.AdminFilter{
		Search:     c.Query("q"),
		Category:   c.Query("category"),
		Sort:       c.Query("sort"),
		Pagination: page(c),
	}
	if raw := strings.ToUpper(strings.TrimSpace(c.Query("status"))); raw != "" {
		status := business.Status(raw)
		if !status.Valid() {
			fail(c, apperror.NewField("status", "status must be PENDING, ACTIVE, or INACTIVE"))
			return
		}
		filter.Status = &status
	}
	published, okPublished := optionalBool(c, "published")
	if !okPublished {
		return
	}
	filter.Published = published

	items, total, err := h.services.Admin.ListBusinesses(c.Request.Context(), role, filter)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "businesses", gin.H{"items": items}, filter.Pagination.Meta(total))
}

type setBusinessStatusRequest struct {
	Status business.Status `json:"status" binding:"required,oneof=PENDING ACTIVE INACTIVE"`
}

func (h handler) adminSetBusinessStatus(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	businessID, okParam := uuidParam(c, "business_id")
	if !okParam {
		return
	}
	var req setBusinessStatusRequest
	if !bind(c, &req) {
		return
	}
	if err := h.services.Admin.SetBusinessStatus(c.Request.Context(), actingUser, role, businessID, req.Status); err != nil {
		fail(c, err)
		return
	}
	noContent(c, "business status updated")
}

func (h handler) adminListBookings(c *gin.Context) {
	_, role, okActor := actor(c)
	if !okActor {
		return
	}
	from, to, okRange := dateRange(c)
	if !okRange {
		return
	}
	filter := booking.ListFilter{
		From: from, To: to,
		Search:     c.Query("q"),
		Sort:       c.Query("sort"),
		Pagination: page(c),
	}
	if raw := strings.ToUpper(strings.TrimSpace(c.Query("status"))); raw != "" {
		status := booking.Status(raw)
		if !status.Valid() {
			fail(c, apperror.NewField("status", "unknown booking status"))
			return
		}
		filter.Status = &status
	}
	if raw := strings.ToUpper(strings.TrimSpace(c.Query("source"))); raw != "" {
		source := booking.Source(raw)
		filter.Source = &source
	}
	if raw := strings.TrimSpace(c.Query("business_id")); raw != "" {
		businessID, okQuery := uuidQuery(c, "business_id", true)
		if !okQuery {
			return
		}
		filter.BusinessID = &businessID
	}
	items, total, err := h.services.Admin.ListBookings(c.Request.Context(), role, filter)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "bookings", gin.H{"items": items}, filter.Pagination.Meta(total))
}

func (h handler) adminListReviews(c *gin.Context) {
	_, role, okActor := actor(c)
	if !okActor {
		return
	}
	filter := review.ListFilter{
		Search:     c.Query("q"),
		Sort:       c.Query("sort"),
		Pagination: page(c),
	}
	if raw := strings.ToUpper(strings.TrimSpace(c.Query("status"))); raw != "" {
		status := review.Status(raw)
		if status != review.StatusVisible && status != review.StatusHidden {
			fail(c, apperror.NewField("status", "status must be VISIBLE or HIDDEN"))
			return
		}
		filter.Status = &status
	}
	if raw := strings.TrimSpace(c.Query("min_rating")); raw != "" {
		value, err := strconv.Atoi(raw)
		if err != nil || value < 1 || value > 5 {
			fail(c, apperror.NewField("min_rating", "min_rating must be between 1 and 5"))
			return
		}
		filter.MinRating = &value
	}
	if raw := strings.TrimSpace(c.Query("business_id")); raw != "" {
		businessID, okQuery := uuidQuery(c, "business_id", true)
		if !okQuery {
			return
		}
		filter.BusinessID = &businessID
	}
	items, total, err := h.services.Admin.ListReviews(c.Request.Context(), role, filter)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "reviews", gin.H{"items": items}, filter.Pagination.Meta(total))
}

type setReviewStatusRequest struct {
	Status review.Status `json:"status" binding:"required,oneof=VISIBLE HIDDEN"`
}

func (h handler) adminSetReviewStatus(c *gin.Context) {
	actingUser, role, okActor := auditActor(c)
	if !okActor {
		return
	}
	reviewID, okParam := uuidParam(c, "review_id")
	if !okParam {
		return
	}
	var req setReviewStatusRequest
	if !bind(c, &req) {
		return
	}
	if err := h.services.Admin.SetReviewStatus(c.Request.Context(), actingUser, role, reviewID, req.Status); err != nil {
		fail(c, err)
		return
	}
	noContent(c, "review status updated")
}

// optionalBool reads a tri-state query flag: absent, true, or false.
func optionalBool(c *gin.Context, name string) (*bool, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		fail(c, apperror.NewField(name, name+" must be true or false"))
		return nil, false
	}
	return &value, true
}

func (h handler) listNotifications(c *gin.Context) {
	userID, _, okActor := actor(c)
	if !okActor {
		return
	}
	items, err := h.services.Notification.List(c.Request.Context(), userID)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "notifications", gin.H{"items": items}, nil)
}

func (h handler) markNotificationRead(c *gin.Context) {
	userID, _, okActor := actor(c)
	if !okActor {
		return
	}
	notificationID, okParam := uuidParam(c, "notification_id")
	if !okParam {
		return
	}
	if err := h.services.Notification.MarkRead(c.Request.Context(), userID, notificationID); err != nil {
		fail(c, err)
		return
	}
	noContent(c, "notification marked as read")
}

const (
	maxImageBytes     = 5 << 20
	minImageDimension = 64
)

// uploadImage stores an image and records it, so other resources can reference
// it by file_id instead of carrying a bare URL.
func (h handler) uploadImage(c *gin.Context) {
	ownerID, _, okActor := actor(c)
	if !okActor {
		return
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, maxImageBytes+1024)
	upload, err := c.FormFile("image")
	if err != nil {
		fail(c, apperror.NewField("image", "image multipart field is required (maximum 5MB)"))
		return
	}
	if upload.Size <= 0 || upload.Size > maxImageBytes {
		fail(c, apperror.NewField("image", "image must be between 1 byte and 5MB"))
		return
	}
	source, err := upload.Open()
	if err != nil {
		fail(c, apperror.NewField("image", "could not read uploaded image"))
		return
	}
	defer source.Close()

	header := make([]byte, 512)
	read, _ := source.Read(header)
	if read == 0 {
		fail(c, apperror.NewField("image", "uploaded image is empty"))
		return
	}
	contentType := strings.ToLower(http.DetectContentType(header[:read]))
	extensions := map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp"}
	ext, allowed := extensions[contentType]
	if !allowed {
		fail(c, apperror.NewField("image", "image type must be JPEG, PNG, or WebP"))
		return
	}

	// Dimensions come from the decoded header. WebP is not decoded here, so its
	// size is recorded as unknown rather than guessed.
	var width, height *int
	if _, err := source.Seek(0, io.SeekStart); err == nil {
		if config, _, decodeErr := image.DecodeConfig(source); decodeErr == nil {
			if config.Width < minImageDimension || config.Height < minImageDimension {
				fail(c, apperror.NewField("image",
					fmt.Sprintf("image must be at least %dx%d pixels", minImageDimension, minImageDimension)))
				return
			}
			w, hgt := config.Width, config.Height
			width, height = &w, &hgt
		}
	}

	if err := os.MkdirAll(h.cfg.UploadDir, 0o755); err != nil {
		fail(c, apperror.Wrap(apperror.Internal, "could not prepare upload storage", err))
		return
	}
	name := uuid.NewString() + ext
	destination := filepath.Join(h.cfg.UploadDir, name)
	if err := c.SaveUploadedFile(upload, destination); err != nil {
		fail(c, apperror.Wrap(apperror.Internal, "could not save image", err))
		return
	}

	baseURL := h.cfg.PublicBaseURL
	if baseURL == "" {
		scheme := strings.TrimSpace(c.GetHeader("X-Forwarded-Proto"))
		if scheme == "" {
			scheme = "http"
		}
		baseURL = scheme + "://" + c.Request.Host
	}
	record := &file.File{
		ID:          uuid.New(),
		OwnerID:     ownerID,
		StorageName: name,
		URL:         baseURL + "/uploads/" + name,
		MimeType:    contentType,
		Width:       width,
		Height:      height,
		SizeBytes:   upload.Size,
		CreatedAt:   time.Now().UTC(),
	}
	if h.files != nil {
		if err := h.files.Create(c.Request.Context(), record); err != nil {
			fail(c, err)
			return
		}
	}
	created(c, "image uploaded", record)
}

func bind(c *gin.Context, dst any) bool {
	if err := c.ShouldBindJSON(dst); err != nil {
		fail(c, apperror.New(apperror.Invalid, err.Error()))
		return false
	}
	return true
}

func actor(c *gin.Context) (uuid.UUID, user.Role, bool) {
	id, okID := currentUserID(c)
	role, okRole := currentRole(c)
	if !okID || !okRole {
		fail(c, apperror.New(apperror.Unauthenticated, "authentication required"))
		return uuid.Nil, "", false
	}
	return id, role, true
}

// auditActor labels a change with the signed-in account and the address it came
// from, which is what the audit trail records alongside the change itself.
func auditActor(c *gin.Context) (application.Actor, user.Role, bool) {
	id, role, okActor := actor(c)
	if !okActor {
		return application.Actor{}, "", false
	}
	return application.UserActor(id, role, c.ClientIP()), role, true
}

func uuidParam(c *gin.Context, name string) (uuid.UUID, bool) {
	id, err := uuid.Parse(c.Param(name))
	if err != nil {
		fail(c, apperror.New(apperror.Invalid, "invalid "+name))
		return uuid.Nil, false
	}
	return id, true
}

func uuidQuery(c *gin.Context, name string, required bool) (uuid.UUID, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		if required {
			fail(c, apperror.New(apperror.Invalid, name+" is required"))
			return uuid.Nil, false
		}
		return uuid.Nil, true
	}
	id, err := uuid.Parse(raw)
	if err != nil {
		fail(c, apperror.New(apperror.Invalid, "invalid "+name))
		return uuid.Nil, false
	}
	return id, true
}

func page(c *gin.Context) pagination.Page {
	return pagination.FromStrings(c.Query("page"), c.Query("per_page"))
}

func optionalFloat(c *gin.Context, name string) (*float64, error) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, nil
	}
	value, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return nil, apperror.New(apperror.Invalid, name+" must be a number")
	}
	return &value, nil
}

func dateRange(c *gin.Context) (*time.Time, *time.Time, bool) {
	from, ok := optionalTime(c, "from")
	if !ok {
		return nil, nil, false
	}
	to, ok := optionalTime(c, "to")
	if !ok {
		return nil, nil, false
	}
	return from, to, true
}

func optionalTime(c *gin.Context, name string) (*time.Time, bool) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, true
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		parsed = parsed.UTC()
		return &parsed, true
	}
	if parsed, err := time.Parse("2006-01-02", raw); err == nil {
		parsed = parsed.UTC()
		return &parsed, true
	}
	fail(c, apperror.New(apperror.Invalid, name+" must be RFC3339 or YYYY-MM-DD"))
	return nil, false
}
