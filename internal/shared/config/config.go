package config

import (
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Environment        string
	HTTPPort           string
	DatabaseURL        string
	JWTSecret          string
	JWTIssuer          string
	AccessTokenTTL     time.Duration
	RefreshTokenTTL    time.Duration
	CORSAllowedOrigins []string
	CORSAllowAll       bool
	UploadDir          string
	PublicBaseURL      string

	// SMSProvider selects the outbound SMS vendor. "log" only records what it
	// would have sent and is refused in production.
	SMSProvider     string
	SMSMaxAttempts  int
	SMSPollInterval time.Duration
	// SMSWebhookSecret authenticates provider delivery callbacks. The callback
	// endpoint stays closed while it is empty.
	SMSWebhookSecret string
	// Kavenegar is the domestic Iranian gateway this deployment ships with.
	KavenegarAPIKey  string
	KavenegarSender  string
	KavenegarBaseURL string

	// PaymentProvider selects the checkout gateway. "sandbox" settles nothing
	// and is refused in production.
	PaymentProvider string
	// PaymentCallbackURL is where the gateway returns the customer. It is
	// server owned so a client can never redirect a payment elsewhere.
	PaymentCallbackURL string
	// PaymentWebhookSecret authenticates gateway notifications. The endpoint
	// stays closed while it is empty.
	PaymentWebhookSecret string
	ZarinpalMerchantID   string
	ZarinpalBaseURL      string

	OTPCodeLength int
	OTPTTL        time.Duration
	// OTPExposeCode returns the generated code in the API response so the flow
	// can be exercised without a provider. It is forced off in production.
	OTPExposeCode bool
}

func Load() Config {
	cfg := Config{
		Environment:        getEnv("APP_ENV", "development"),
		HTTPPort:           getEnv("HTTP_PORT", "8080"),
		DatabaseURL:        getEnv("DATABASE_URL", "postgres://booking:booking@localhost:5432/booking?sslmode=disable"),
		JWTSecret:          getEnv("JWT_SECRET", "development-only-change-me"),
		JWTIssuer:          getEnv("JWT_ISSUER", "omid-booking"),
		AccessTokenTTL:     getDurationEnv("ACCESS_TOKEN_TTL", 24*time.Hour),
		RefreshTokenTTL:    getDurationEnv("REFRESH_TOKEN_TTL", 30*24*time.Hour),
		CORSAllowedOrigins: splitCSV(getEnv("CORS_ALLOWED_ORIGINS", "*")),
		CORSAllowAll:       getBoolEnv("CORS_ALLOW_ALL", true),
		UploadDir:          getEnv("UPLOAD_DIR", "uploads"),
		PublicBaseURL:      strings.TrimRight(getEnv("PUBLIC_BASE_URL", ""), "/"),
		SMSProvider:        strings.ToLower(getEnv("SMS_PROVIDER", "log")),
		SMSMaxAttempts:     getIntEnv("SMS_MAX_ATTEMPTS", 5),
		SMSPollInterval:    getDurationEnv("SMS_POLL_INTERVAL", 10*time.Second),
		SMSWebhookSecret:   getEnv("SMS_WEBHOOK_SECRET", ""),
		KavenegarAPIKey:    getEnv("SMS_KAVENEGAR_API_KEY", ""),
		KavenegarSender:    getEnv("SMS_KAVENEGAR_SENDER", ""),
		KavenegarBaseURL:   getEnv("SMS_KAVENEGAR_BASE_URL", ""),

		PaymentProvider:      strings.ToLower(getEnv("PAYMENT_PROVIDER", "sandbox")),
		PaymentCallbackURL:   getEnv("PAYMENT_CALLBACK_URL", ""),
		PaymentWebhookSecret: getEnv("PAYMENT_WEBHOOK_SECRET", ""),
		ZarinpalMerchantID:   getEnv("PAYMENT_ZARINPAL_MERCHANT_ID", ""),
		ZarinpalBaseURL:      getEnv("PAYMENT_ZARINPAL_BASE_URL", ""),
		OTPCodeLength:        getIntEnv("OTP_CODE_LENGTH", 5),
		OTPTTL:               getDurationEnv("OTP_TTL", 5*time.Minute),
		OTPExposeCode:        getBoolEnv("OTP_EXPOSE_CODE", true),
	}
	if cfg.IsProduction() {
		// Nothing in production may hand out verification codes over the API.
		cfg.OTPExposeCode = false
	}
	if cfg.PaymentCallbackURL == "" && cfg.PublicBaseURL != "" {
		cfg.PaymentCallbackURL = cfg.PublicBaseURL + "/api/v1/payments/webhook"
	}
	return cfg
}

func (c Config) IsProduction() bool {
	return strings.EqualFold(c.Environment, "production")
}

func getIntEnv(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return value
}

func getBoolEnv(key string, fallback bool) bool {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	value, err := strconv.ParseBool(raw)
	if err != nil {
		return fallback
	}
	return value
}

func getEnv(key, fallback string) string {
	value := strings.TrimSpace(os.Getenv(key))
	if value == "" {
		return fallback
	}
	return value
}

func getDurationEnv(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	if d, err := time.ParseDuration(raw); err == nil {
		return d
	}
	if hours, err := strconv.Atoi(raw); err == nil {
		return time.Duration(hours) * time.Hour
	}
	return fallback
}

func splitCSV(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if value := strings.TrimSpace(part); value != "" {
			out = append(out, value)
		}
	}
	return out
}
