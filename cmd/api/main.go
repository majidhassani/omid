package main

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata"

	"github.com/majid/omid-booking/internal/application"
	notificationinfra "github.com/majid/omid-booking/internal/infrastructure/notification"
	"github.com/majid/omid-booking/internal/infrastructure/postgres"
	"github.com/majid/omid-booking/internal/infrastructure/security"
	httpapi "github.com/majid/omid-booking/internal/interfaces/http"
	"github.com/majid/omid-booking/internal/shared/config"
	"github.com/majid/omid-booking/internal/shared/logger"
	"go.uber.org/zap"
	"golang.org/x/crypto/bcrypt"
)

func main() {
	cfg := config.Load()
	log, err := logger.New(cfg)
	if err != nil {
		panic(err)
	}
	defer log.Sync()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := postgres.NewPool(ctx, cfg)
	if err != nil {
		log.Fatal("connect database", zap.Error(err))
	}
	defer pool.Close()

	repos := application.Repositories{
		Users:         postgres.NewUserRepository(pool),
		Businesses:    postgres.NewBusinessRepository(pool),
		Services:      postgres.NewServiceRepository(pool),
		Staff:         postgres.NewStaffRepository(pool),
		Bookings:      postgres.NewBookingRepository(pool),
		Reviews:       postgres.NewReviewRepository(pool),
		Favorites:     postgres.NewFavoriteRepository(pool),
		Referrals:     postgres.NewReferralRepository(pool),
		OTPs:          postgres.NewOTPRepository(pool),
		Notifications: postgres.NewNotificationRepository(pool),
	}
	hasher := security.NewBcryptHasher(bcrypt.DefaultCost)
	jwtManager := security.NewJWTManager(cfg.JWTSecret, cfg.JWTIssuer, cfg.AccessTokenTTL)
	services := application.NewServices(repos, hasher, jwtManager, notificationinfra.NewMockSender())
	router := httpapi.NewRouter(services, jwtManager, cfg, log)

	server := &http.Server{
		Addr:              ":" + cfg.HTTPPort,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Info("starting api", zap.String("addr", server.Addr))
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal("http server failed", zap.Error(err))
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		log.Error("graceful shutdown failed", zap.Error(err))
	}
}
