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
	domainsms "github.com/majid/omid-booking/internal/domain/sms"
	"github.com/majid/omid-booking/internal/infrastructure/postgres"
	"github.com/majid/omid-booking/internal/infrastructure/security"
	smsinfra "github.com/majid/omid-booking/internal/infrastructure/sms"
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

	files := postgres.NewFileRepository(pool)
	outbox := postgres.NewSMSRepository(pool)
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
		Files:         files,
		Sessions:      postgres.NewSessionRepository(pool),
		SMS:           outbox,
	}

	hasher := security.NewBcryptHasher(bcrypt.DefaultCost)
	jwtManager := security.NewJWTManager(cfg.JWTSecret, cfg.JWTIssuer, cfg.AccessTokenTTL)
	notifier := application.NewNotifier(repos.Notifications, outbox, cfg.SMSMaxAttempts)
	services := application.NewServices(repos, hasher, jwtManager, notifier, application.Options{
		AccessTokenTTL:  cfg.AccessTokenTTL,
		RefreshTokenTTL: cfg.RefreshTokenTTL,
		ExposeOTPCode:   cfg.OTPExposeCode,
		OTPCodeLength:   cfg.OTPCodeLength,
		OTPTTL:          cfg.OTPTTL,
	})
	router := httpapi.NewRouter(services, files, jwtManager, cfg, log)

	// SMS is delivered by a background worker reading the outbox, so a slow or
	// failing provider never delays or rolls back a booking.
	provider := selectSMSProvider(cfg, log)
	dispatcher := smsinfra.NewDispatcher(outbox, provider, log, smsinfra.DispatcherOptions{
		Interval: cfg.SMSPollInterval,
	})
	go dispatcher.Run(ctx)

	server := &http.Server{
		Addr:              ":" + cfg.HTTPPort,
		Handler:           router,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	go func() {
		log.Info("starting api", zap.String("addr", server.Addr), zap.String("sms_provider", provider.Name()))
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

// selectSMSProvider picks the configured vendor. Production refuses the
// development logger, so queued messages fail loudly in the outbox instead of
// being silently discarded.
func selectSMSProvider(cfg config.Config, log *zap.Logger) domainsms.Provider {
	switch cfg.SMSProvider {
	case "", "log":
		if cfg.IsProduction() {
			log.Error("no SMS provider configured in production; messages will stay queued and fail",
				zap.String("hint", "set SMS_PROVIDER and its credentials"))
			return smsinfra.UnavailableProvider{}
		}
		return smsinfra.NewLogProvider(log)
	default:
		log.Error("unknown SMS provider", zap.String("provider", cfg.SMSProvider))
		return smsinfra.UnavailableProvider{}
	}
}
