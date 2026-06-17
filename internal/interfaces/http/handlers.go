package httpapi

import (
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/application"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/review"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

type handler struct {
	services application.Services
}

func (h handler) health(c *gin.Context) {
	ok(c, "ok", gin.H{"status": "healthy", "time": time.Now().UTC()}, nil)
}

type registerRequest struct {
	Username string `json:"username" binding:"required,min=3,max=80"`
	Password string `json:"password" binding:"required,min=8,max=128"`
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
	})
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
	result, err := h.services.Auth.Login(c.Request.Context(), application.LoginInput{Username: req.Username, Password: req.Password})
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "logged in", result, nil)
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
	OwnerID          *uuid.UUID             `json:"owner_id"`
	Name             string                 `json:"name" binding:"required,max=160"`
	Description      string                 `json:"description" binding:"max=2000"`
	Category         string                 `json:"category" binding:"required,max=80"`
	Address          string                 `json:"address" binding:"max=300"`
	Latitude         float64                `json:"latitude" binding:"required,gte=-90,lte=90"`
	Longitude        float64                `json:"longitude" binding:"required,gte=-180,lte=180"`
	Phone            string                 `json:"phone" binding:"max=40"`
	CoverImageURL    string                 `json:"cover_image_url" binding:"omitempty,url"`
	GalleryImageURLs []string               `json:"gallery_image_urls"`
	WorkingHours     []common.WorkingPeriod `json:"working_hours"`
	Status           business.Status        `json:"status"`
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
		Name:             req.Name,
		Description:      req.Description,
		Category:         req.Category,
		Address:          req.Address,
		Latitude:         req.Latitude,
		Longitude:        req.Longitude,
		Phone:            req.Phone,
		CoverImageURL:    req.CoverImageURL,
		GalleryImageURLs: req.GalleryImageURLs,
		WorkingHours:     req.WorkingHours,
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

type updateBusinessRequest struct {
	Name             *string                `json:"name"`
	Description      *string                `json:"description"`
	Category         *string                `json:"category"`
	Address          *string                `json:"address"`
	Latitude         *float64               `json:"latitude"`
	Longitude        *float64               `json:"longitude"`
	Phone            *string                `json:"phone"`
	CoverImageURL    *string                `json:"cover_image_url"`
	GalleryImageURLs []string               `json:"gallery_image_urls"`
	WorkingHours     []common.WorkingPeriod `json:"working_hours"`
	Status           *business.Status       `json:"status"`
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
		Name:             req.Name,
		Description:      req.Description,
		Category:         req.Category,
		Address:          req.Address,
		Latitude:         req.Latitude,
		Longitude:        req.Longitude,
		Phone:            req.Phone,
		CoverImageURL:    req.CoverImageURL,
		GalleryImageURLs: req.GalleryImageURLs,
		WorkingHours:     req.WorkingHours,
		Status:           req.Status,
	})
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "business updated", b, nil)
}

type createServiceRequest struct {
	Name            string `json:"name" binding:"required,max=160"`
	Description     string `json:"description" binding:"max=1000"`
	DurationMinutes int    `json:"duration_minutes" binding:"required,min=5,max=1440"`
	PriceCents      int64  `json:"price_cents" binding:"min=0"`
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
		PriceCents:      req.PriceCents,
		Active:          req.Active,
	})
	if err != nil {
		fail(c, err)
		return
	}
	created(c, "service created", svc)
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
	date := time.Now().UTC()
	if raw := strings.TrimSpace(c.Query("date")); raw != "" {
		parsed, err := time.Parse("2006-01-02", raw)
		if err != nil {
			fail(c, apperror.New(apperror.Invalid, "date must use YYYY-MM-DD"))
			return
		}
		date = parsed
	}
	slots, err := h.services.Business.AvailableSlots(c.Request.Context(), businessID, serviceID, staffID, date)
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

func (h handler) adminListUsers(c *gin.Context) {
	_, role, okActor := actor(c)
	if !okActor {
		return
	}
	p := page(c)
	var roleFilter *user.Role
	if raw := strings.TrimSpace(c.Query("role")); raw != "" {
		parsed, err := user.ParseRole(raw)
		if err != nil {
			fail(c, err)
			return
		}
		roleFilter = &parsed
	}
	items, total, err := h.services.Admin.ListUsers(c.Request.Context(), role, p, roleFilter)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "users", gin.H{"items": items}, p.Meta(total))
}

func (h handler) adminListBusinesses(c *gin.Context) {
	_, role, okActor := actor(c)
	if !okActor {
		return
	}
	p := page(c)
	items, total, err := h.services.Admin.ListBusinesses(c.Request.Context(), role, p)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "businesses", gin.H{"items": items}, p.Meta(total))
}

type setBusinessStatusRequest struct {
	Status business.Status `json:"status" binding:"required,oneof=PENDING ACTIVE INACTIVE"`
}

func (h handler) adminSetBusinessStatus(c *gin.Context) {
	_, role, okActor := actor(c)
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
	if err := h.services.Admin.SetBusinessStatus(c.Request.Context(), role, businessID, req.Status); err != nil {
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
	p := page(c)
	items, total, err := h.services.Admin.ListBookings(c.Request.Context(), role, from, to, p)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "bookings", gin.H{"items": items}, p.Meta(total))
}

func (h handler) adminListReviews(c *gin.Context) {
	_, role, okActor := actor(c)
	if !okActor {
		return
	}
	p := page(c)
	items, total, err := h.services.Admin.ListReviews(c.Request.Context(), role, p)
	if err != nil {
		fail(c, err)
		return
	}
	ok(c, "reviews", gin.H{"items": items}, p.Meta(total))
}

type setReviewStatusRequest struct {
	Status review.Status `json:"status" binding:"required,oneof=VISIBLE HIDDEN"`
}

func (h handler) adminSetReviewStatus(c *gin.Context) {
	_, role, okActor := actor(c)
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
	if err := h.services.Admin.SetReviewStatus(c.Request.Context(), role, reviewID, req.Status); err != nil {
		fail(c, err)
		return
	}
	noContent(c, "review status updated")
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
