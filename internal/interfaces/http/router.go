package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/majid/omid-booking/internal/application"
	"github.com/majid/omid-booking/internal/domain/auth"
	"github.com/majid/omid-booking/internal/domain/file"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/config"
	"go.uber.org/zap"
)

func NewRouter(services application.Services, files file.Repository, issuer auth.TokenIssuer, cfg config.Config, log *zap.Logger) *gin.Engine {
	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.Use(gin.Recovery(), requestIDMiddleware(), loggerMiddleware(log))
	corsConfig := cors.Config{
		AllowOrigins:     cfg.CORSAllowedOrigins,
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Authorization", "Content-Type", "Accept", "Origin", "X-Requested-With", "X-Request-ID", "X-Tracking-Token", "Idempotency-Key"},
		ExposeHeaders:    []string{"X-Request-ID", "Retry-After"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}
	if cfg.CORSAllowAll {
		corsConfig.AllowAllOrigins = true
		corsConfig.AllowCredentials = false
		corsConfig.AllowOrigins = nil
	}
	for _, origin := range cfg.CORSAllowedOrigins {
		if origin == "*" {
			corsConfig.AllowAllOrigins = true
			corsConfig.AllowCredentials = false
			corsConfig.AllowOrigins = nil
			break
		}
	}
	r.Use(cors.New(corsConfig))

	h := handler{services: services, files: files, cfg: cfg}
	r.GET("/health", h.health)
	r.StaticFile("/docs/openapi.yaml", "docs/openapi.yaml")
	r.Static("/uploads", cfg.UploadDir)
	r.GET("/swagger/index.html", swaggerIndex)

	api := r.Group("/api/v1")
	api.POST("/auth/register", h.register)
	api.POST("/auth/login", h.login)
	api.POST("/auth/otp/request", rateLimitMiddleware(10, time.Minute), h.requestOTP)
	api.POST("/auth/otp/verify", rateLimitMiddleware(20, time.Minute), h.verifyOTP)
	api.POST("/auth/refresh", rateLimitMiddleware(30, time.Minute), h.refreshSession)
	api.GET("/public/businesses/:slug", h.getPublicBusiness)
	api.POST("/public/bookings", rateLimitMiddleware(10, time.Minute), h.createGuestBooking)
	api.GET("/public/bookings/:booking_id", h.getGuestBooking)
	// The SMS provider calls this itself, so the handler authenticates the
	// request rather than relying on a bearer token.
	api.POST("/sms/webhook", rateLimitMiddleware(120, time.Minute), h.smsDeliveryWebhook)
	// The price list is public so the wizard can show it before sign-up.
	api.GET("/plans", h.listPlans)
	// The payment gateway calls this itself; the adapter verifies it.
	api.POST("/payments/webhook", rateLimitMiddleware(120, time.Minute), h.paymentWebhook)
	api.GET("/payments/webhook", rateLimitMiddleware(120, time.Minute), h.paymentWebhook)
	api.POST("/public/bookings/:booking_id/cancel", rateLimitMiddleware(10, time.Minute), h.cancelGuestBooking)

	api.GET("/businesses", h.searchBusinesses)
	api.GET("/businesses/:business_id", h.getBusiness)
	api.GET("/businesses/:business_id/services", h.listServices)
	api.GET("/businesses/:business_id/staff", h.listStaff)
	api.GET("/businesses/:business_id/slots", h.availableSlots)
	api.GET("/businesses/:business_id/reviews", h.listReviews)

	protected := api.Group("")
	protected.Use(authMiddleware(issuer))
	protected.GET("/auth/me", h.me)
	protected.POST("/auth/logout", h.logout)
	protected.GET("/businesses/me", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.listMyBusinesses)
	protected.GET("/businesses/slug-availability", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.checkSlugAvailability)

	protected.POST("/businesses", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.createBusiness)
	protected.PATCH("/businesses/:business_id", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.updateBusiness)
	protected.POST("/businesses/:business_id/publish", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.publishBusiness)
	protected.POST("/businesses/:business_id/unpublish", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.unpublishBusiness)

	owner := protected.Group("/businesses/:business_id", requireRoles(user.RoleBusinessOwner, user.RoleAdmin))
	owner.GET("/availability", h.getAvailability)
	owner.PUT("/availability", h.replaceAvailability)
	owner.PUT("/availability/dates/:date", h.setAvailabilityDate)
	owner.DELETE("/availability/dates/:date", h.deleteAvailabilityDate)
	owner.POST("/bookings/manual", h.createManualBooking)
	owner.GET("/subscription", h.getSubscription)
	owner.GET("/stats", h.businessStats)
	owner.POST("/preview-token", h.createPreviewToken)
	owner.PATCH("/staff/:staff_id", h.updateStaff)
	owner.DELETE("/staff/:staff_id", h.archiveStaff)
	protected.POST("/businesses/:business_id/services", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.createService)
	protected.PATCH("/businesses/:business_id/services/:service_id", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.updateService)
	protected.DELETE("/businesses/:business_id/services/:service_id", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.deleteService)
	protected.POST("/businesses/:business_id/staff", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.createStaff)
	protected.GET("/businesses/:business_id/bookings", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.listBusinessBookings)
	protected.PATCH("/businesses/:business_id/bookings/:booking_id/status", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.updateBusinessBookingStatus)
	protected.GET("/notifications", h.listNotifications)
	protected.PATCH("/notifications/:notification_id/read", h.markNotificationRead)
	protected.POST("/uploads/images", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.uploadImage)

	protected.POST("/bookings", requireRoles(user.RoleCustomer), h.createBooking)
	protected.GET("/bookings/me", requireRoles(user.RoleCustomer), h.listMyBookings)
	protected.PATCH("/bookings/:booking_id/cancel", h.cancelBooking)
	protected.GET("/staff/:staff_id/bookings", requireRoles(user.RoleStaff, user.RoleAdmin), h.listStaffBookings)

	protected.POST("/payments/checkout", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.startCheckout)
	protected.GET("/payments/:payment_id", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.getPayment)
	protected.POST("/promo-codes/redeem", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.redeemPromoCode)

	protected.POST("/reviews", requireRoles(user.RoleCustomer), h.createReview)
	protected.GET("/favorites", requireRoles(user.RoleCustomer), h.listFavorites)
	protected.POST("/favorites/:business_id", requireRoles(user.RoleCustomer), h.addFavorite)
	protected.DELETE("/favorites/:business_id", requireRoles(user.RoleCustomer), h.removeFavorite)
	protected.POST("/referrals", requireRoles(user.RoleCustomer), h.createReferral)

	admin := protected.Group("/admin")
	admin.Use(requireRoles(user.RoleAdmin))
	admin.GET("/users", h.adminListUsers)
	admin.GET("/businesses", h.adminListBusinesses)
	admin.PATCH("/businesses/:business_id/status", h.adminSetBusinessStatus)
	admin.GET("/bookings", h.adminListBookings)
	admin.GET("/reviews", h.adminListReviews)
	admin.PATCH("/reviews/:review_id/status", h.adminSetReviewStatus)
	admin.GET("/sms-messages", h.adminListSMS)
	admin.POST("/businesses/:business_id/subscriptions/grant", h.adminGrantSubscription)
	admin.GET("/audit-events", h.adminListAuditEvents)
	admin.GET("/stats", h.adminStats)

	return r
}

func swaggerIndex(c *gin.Context) {
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(`<!doctype html>
<html>
<head>
  <meta charset="utf-8">
  <title>Omid Booking API</title>
  <link rel="stylesheet" href="https://unpkg.com/swagger-ui-dist@5/swagger-ui.css">
</head>
<body>
  <div id="swagger-ui"></div>
  <script src="https://unpkg.com/swagger-ui-dist@5/swagger-ui-bundle.js"></script>
  <script>
    window.ui = SwaggerUIBundle({ url: "/docs/openapi.yaml", dom_id: "#swagger-ui" });
  </script>
</body>
</html>`))
}
