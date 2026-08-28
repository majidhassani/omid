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
	"github.com/majid/omid-booking/internal/domain/billing"
	domainsms "github.com/majid/omid-booking/internal/domain/sms"
	paymentinfra "github.com/majid/omid-booking/internal/infrastructure/payment"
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
		Plans:         postgres.NewPlanRepository(pool),
		Payments:      postgres.NewPaymentRepository(pool),
		Subscriptions: postgres.NewSubscriptionRepository(pool),
		Promos:        postgres.NewPromoRepository(pool),
		AuditEvents:   postgres.NewAuditRepository(pool),
		Stats:         postgres.NewStatsRepository(pool),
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

	// SMS is delivered by a background worker reading the outbox, so a slow or
	// failing provider never delays or rolls back a booking.
	provider := selectSMSProvider(cfg, log)
	decoder, _ := provider.(domainsms.ReceiptDecoder)
	if cfg.SMSWebhookSecret == "" {
		log.Warn("SMS_WEBHOOK_SECRET is not set; provider delivery callbacks are refused")
	}

	gateway := selectPaymentGateway(cfg, log)
	if cfg.PaymentWebhookSecret == "" {
		log.Warn("PAYMENT_WEBHOOK_SECRET is not set; gateway notifications are refused")
	}

	services := application.NewServices(repos, hasher, jwtManager, notifier, application.Options{
		AccessTokenTTL:  cfg.AccessTokenTTL,
		RefreshTokenTTL: cfg.RefreshTokenTTL,
		ExposeOTPCode:   cfg.OTPExposeCode,
		OTPCodeLength:   cfg.OTPCodeLength,
		OTPTTL:          cfg.OTPTTL,
		SMS: application.SMSOptions{
			Provider:      provider.Name(),
			Decoder:       decoder,
			WebhookSecret: cfg.SMSWebhookSecret,
		},
		Billing: application.BillingOptions{
			Gateway:     gateway,
			CallbackURL: cfg.PaymentCallbackURL,
		},
		// Preview links are signed rather than stored, so they share the
		// deployment's signing secret.
		PreviewSecret: cfg.JWTSecret,
		PublicBaseURL: cfg.PublicBaseURL,
	})
	router := httpapi.NewRouter(services, files, jwtManager, cfg, log)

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
		log.Info("starting api",
			zap.String("addr", server.Addr),
			zap.String("sms_provider", provider.Name()),
			zap.String("payment_provider", cfg.PaymentProvider))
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
// development logger, so queued messages fail loudly and visibly in the outbox
// instead of being silently discarded by a mock.
func selectSMSProvider(cfg config.Config, log *zap.Logger) domainsms.Provider {
	switch cfg.SMSProvider {
	case "kavenegar":
		provider, err := smsinfra.NewKavenegarProvider(smsinfra.KavenegarConfig{
			APIKey:  cfg.KavenegarAPIKey,
			Sender:  cfg.KavenegarSender,
			BaseURL: cfg.KavenegarBaseURL,
		})
		if err != nil {
			if cfg.IsProduction() {
				log.Fatal("kavenegar is selected but not usable", zap.Error(err))
			}
			log.Error("kavenegar is selected but not usable", zap.Error(err))
			return smsinfra.UnavailableProvider{}
		}
		return provider
	case "", "log":
		if cfg.IsProduction() {
			log.Fatal("no SMS provider is configured in production",
				zap.String("hint", "set SMS_PROVIDER=kavenegar and its credentials"))
		}
		return smsinfra.NewLogProvider(log)
	default:
		if cfg.IsProduction() {
			log.Fatal("unknown SMS provider", zap.String("provider", cfg.SMSProvider))
		}
		log.Error("unknown SMS provider", zap.String("provider", cfg.SMSProvider))
		return smsinfra.UnavailableProvider{}
	}
}

// selectPaymentGateway picks the configured checkout provider. Production
// refuses the sandbox, which settles nothing, so a live deployment cannot
// pretend to take money.
func selectPaymentGateway(cfg config.Config, log *zap.Logger) billing.Gateway {
	switch cfg.PaymentProvider {
	case "zarinpal":
		gateway, err := paymentinfra.NewZarinpalGateway(paymentinfra.ZarinpalConfig{
			MerchantID:    cfg.ZarinpalMerchantID,
			CallbackURL:   cfg.PaymentCallbackURL,
			BaseURL:       cfg.ZarinpalBaseURL,
			WebhookSecret: cfg.PaymentWebhookSecret,
		})
		if err != nil {
			if cfg.IsProduction() {
				log.Fatal("zarinpal is selected but not usable", zap.Error(err))
			}
			log.Error("zarinpal is selected but not usable", zap.Error(err))
			return nil
		}
		return gateway
	case "", "sandbox":
		if cfg.IsProduction() {
			log.Fatal("no payment gateway is configured in production",
				zap.String("hint", "set PAYMENT_PROVIDER=zarinpal and its credentials"))
		}
		return paymentinfra.SandboxGateway{
			WebhookSecret: cfg.PaymentWebhookSecret,
			ReturnURL:     cfg.PaymentCallbackURL,
		}
	default:
		if cfg.IsProduction() {
			log.Fatal("unknown payment provider", zap.String("provider", cfg.PaymentProvider))
		}
		log.Error("unknown payment provider", zap.String("provider", cfg.PaymentProvider))
		return nil
	}
}
