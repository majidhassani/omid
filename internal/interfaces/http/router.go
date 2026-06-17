package httpapi

import (
	"net/http"
	"time"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"
	"github.com/majid/omid-booking/internal/application"
	"github.com/majid/omid-booking/internal/domain/auth"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/config"
	"go.uber.org/zap"
)

func NewRouter(services application.Services, issuer auth.TokenIssuer, cfg config.Config, log *zap.Logger) *gin.Engine {
	if cfg.Environment == "production" {
		gin.SetMode(gin.ReleaseMode)
	}
	r := gin.New()
	r.Use(gin.Recovery(), requestIDMiddleware(), loggerMiddleware(log))
	r.Use(cors.New(cors.Config{
		AllowOrigins:     cfg.CORSAllowedOrigins,
		AllowMethods:     []string{"GET", "POST", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Authorization", "Content-Type", "X-Request-ID"},
		ExposeHeaders:    []string{"X-Request-ID"},
		AllowCredentials: true,
		MaxAge:           12 * time.Hour,
	}))

	h := handler{services: services}
	r.GET("/health", h.health)
	r.StaticFile("/docs/openapi.yaml", "docs/openapi.yaml")
	r.GET("/swagger/index.html", swaggerIndex)

	api := r.Group("/api/v1")
	api.POST("/auth/register", h.register)
	api.POST("/auth/login", h.login)

	api.GET("/businesses", h.searchBusinesses)
	api.GET("/businesses/:business_id", h.getBusiness)
	api.GET("/businesses/:business_id/services", h.listServices)
	api.GET("/businesses/:business_id/staff", h.listStaff)
	api.GET("/businesses/:business_id/slots", h.availableSlots)
	api.GET("/businesses/:business_id/reviews", h.listReviews)

	protected := api.Group("")
	protected.Use(authMiddleware(issuer))
	protected.GET("/auth/me", h.me)

	protected.POST("/businesses", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.createBusiness)
	protected.PATCH("/businesses/:business_id", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.updateBusiness)
	protected.POST("/businesses/:business_id/services", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.createService)
	protected.POST("/businesses/:business_id/staff", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.createStaff)
	protected.GET("/businesses/:business_id/bookings", requireRoles(user.RoleBusinessOwner, user.RoleAdmin), h.listBusinessBookings)

	protected.POST("/bookings", requireRoles(user.RoleCustomer), h.createBooking)
	protected.GET("/bookings/me", requireRoles(user.RoleCustomer), h.listMyBookings)
	protected.PATCH("/bookings/:booking_id/cancel", h.cancelBooking)
	protected.GET("/staff/:staff_id/bookings", requireRoles(user.RoleStaff, user.RoleAdmin), h.listStaffBookings)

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
