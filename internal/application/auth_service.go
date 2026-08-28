package application

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"math/big"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/auth"
	"github.com/majid/omid-booking/internal/domain/otp"
	"github.com/majid/omid-booking/internal/domain/session"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
	phoneutil "github.com/majid/omid-booking/internal/shared/phone"
)

type AuthService struct {
	users    user.Repository
	otps     otp.Repository
	sessions session.Repository
	hasher   auth.PasswordHasher
	issuer   auth.TokenIssuer
	notifier *Notifier
	options  Options
	now      clock.Clock
}

func NewAuthService(users user.Repository, otps otp.Repository, sessions session.Repository, hasher auth.PasswordHasher, issuer auth.TokenIssuer, notifier *Notifier, options Options) *AuthService {
	return &AuthService{
		users: users, otps: otps, sessions: sessions, hasher: hasher,
		issuer: issuer, notifier: notifier, options: options.withDefaults(), now: options.Now.Or(clock.System),
	}
}

type RegisterInput struct {
	Username string
	Password string
	FullName string
	Role     user.Role
}

type LoginInput struct {
	Username string
	Password string
}

// RequestContext carries the caller details used for rate limiting and for
// labelling sessions.
type RequestContext struct {
	ClientIP  string
	UserAgent string
}

type AuthResult struct {
	User         user.User   `json:"user"`
	AccessToken  string      `json:"access_token"`
	RefreshToken string      `json:"refresh_token,omitempty"`
	ExpiresAt    time.Time   `json:"expires_at"`
	Claims       auth.Claims `json:"claims"`
}

// OTP limits. Requests are capped per phone and per address, and a code can
// only be guessed a few times before it is useless.
const (
	otpRequestsPerPhone = 3
	otpRequestWindow    = 10 * time.Minute
	otpResendInterval   = 60 * time.Second
	otpRequestsPerIP    = 15
	otpMaxAttempts      = 5
)

type OTPRequestResult struct {
	Phone     string      `json:"phone"`
	Purpose   otp.Purpose `json:"purpose"`
	ExpiresAt time.Time   `json:"expires_at"`
	// DebugCode is only populated outside production, so a developer can test
	// the flow without an SMS provider. It is never set when OTP_EXPOSE_CODE
	// is off.
	DebugCode string `json:"debug_code,omitempty"`
}

// RequestOTP issues a fresh single-use code bound to the phone and purpose. The
// code is queued for delivery and only its hash is stored.
func (s *AuthService) RequestOTP(ctx context.Context, rawPhone string, purpose otp.Purpose, request RequestContext) (*OTPRequestResult, error) {
	if s.otps == nil {
		return nil, apperror.New(apperror.Unavailable, "OTP service is not configured")
	}
	phone, err := phoneutil.NormalizeIran(rawPhone)
	if err != nil {
		return nil, err
	}
	if !purpose.Valid() {
		return nil, apperror.NewField("purpose", "purpose must be REGISTER or LOGIN")
	}
	now := s.now.UTC()

	count, err := s.otps.CountRecentByPhone(ctx, phone, now.Add(-otpRequestWindow))
	if err != nil {
		return nil, err
	}
	if count >= otpRequestsPerPhone {
		return nil, otpRateLimited("too many codes requested for this number")
	}
	ipCount, err := s.otps.CountRecentByIP(ctx, request.ClientIP, now.Add(-otpRequestWindow))
	if err != nil {
		return nil, err
	}
	if ipCount >= otpRequestsPerIP {
		return nil, otpRateLimited("too many codes requested from this address")
	}
	// A resend has to wait, otherwise the per-window budget is spent instantly.
	if latest, err := s.otps.FindLatest(ctx, phone, purpose); err == nil {
		if wait := otpResendInterval - now.Sub(latest.CreatedAt); wait > 0 {
			return nil, apperror.NewDetailed(apperror.RateLimited, otp.CodeRateLimited,
				"a code was just sent; try again shortly",
				map[string]any{"retry_after_seconds": int(wait.Seconds()) + 1})
		}
	} else if apperror.KindOf(err) != apperror.NotFound {
		return nil, err
	}

	code, err := numericCode(s.options.OTPCodeLength)
	if err != nil {
		return nil, err
	}
	challenge := &otp.Challenge{
		ID:        uuid.New(),
		Phone:     phone,
		Purpose:   purpose,
		CodeHash:  hashOTP(phone, purpose, code),
		ExpiresAt: now.Add(s.options.OTPTTL),
		RequestIP: request.ClientIP,
		CreatedAt: now,
	}
	if err := s.otps.Create(ctx, challenge); err != nil {
		return nil, err
	}
	s.notifier.OTP(ctx, phone, code, challenge.ExpiresAt)

	result := &OTPRequestResult{Phone: phone, Purpose: purpose, ExpiresAt: challenge.ExpiresAt}
	if s.options.ExposeOTPCode {
		result.DebugCode = code
	}
	return result, nil
}

// VerifyOTP consumes the code and issues a session. The code is bound to the
// phone and purpose it was created for, so it cannot be replayed elsewhere.
func (s *AuthService) VerifyOTP(ctx context.Context, rawPhone, code, fullName string, purpose otp.Purpose, role user.Role, request RequestContext) (*AuthResult, error) {
	if s.otps == nil {
		return nil, apperror.New(apperror.Unavailable, "OTP service is not configured")
	}
	phone, err := phoneutil.NormalizeIran(rawPhone)
	if err != nil {
		return nil, err
	}
	if purpose == "" {
		purpose = otp.PurposeRegister
	}
	if !purpose.Valid() {
		return nil, apperror.NewField("purpose", "purpose must be REGISTER or LOGIN")
	}
	challenge, err := s.otps.FindLatest(ctx, phone, purpose)
	if err != nil {
		if apperror.KindOf(err) == apperror.NotFound {
			return nil, apperror.NewDetailed(apperror.Unauthenticated, otp.CodeNotFound, "no active code for this number", nil)
		}
		return nil, err
	}
	now := s.now.UTC()
	if now.After(challenge.ExpiresAt) {
		return nil, apperror.NewDetailed(apperror.Unauthenticated, otp.CodeExpired, "code has expired", nil)
	}
	if challenge.Attempts >= otpMaxAttempts {
		return nil, otpRateLimited("too many failed attempts for this code")
	}
	expected := hashOTP(phone, purpose, strings.TrimSpace(code))
	if subtle.ConstantTimeCompare([]byte(expected), []byte(challenge.CodeHash)) != 1 {
		_ = s.otps.IncrementAttempts(ctx, challenge.ID)
		return nil, apperror.NewDetailed(apperror.Unauthenticated, otp.CodeInvalid, "code is not valid", nil)
	}
	// Consume the code before issuing anything, so two concurrent requests
	// cannot both succeed with it.
	consumed, err := s.otps.MarkVerified(ctx, challenge.ID, now)
	if err != nil {
		return nil, err
	}
	if !consumed {
		return nil, apperror.NewDetailed(apperror.Unauthenticated, otp.CodeAlreadyUsed, "code has already been used", nil)
	}

	if role == "" {
		role = user.RoleBusinessOwner
	}
	if role != user.RoleBusinessOwner {
		return nil, apperror.New(apperror.Invalid, "OTP flow supports the BUSINESS_OWNER role")
	}
	u, err := s.users.FindByPhone(ctx, phone)
	if err != nil {
		if apperror.KindOf(err) != apperror.NotFound {
			return nil, err
		}
		if purpose == otp.PurposeLogin {
			return nil, apperror.New(apperror.Unauthenticated, "account not found")
		}
		if strings.TrimSpace(fullName) == "" {
			return nil, apperror.NewField("full_name", "full_name is required for registration")
		}
		u, err = user.NewWithPhone(phone, fullName, role, now)
		if err != nil {
			return nil, err
		}
		if err := s.users.Create(ctx, u); err != nil {
			return nil, err
		}
	} else {
		if u.Role != user.RoleBusinessOwner {
			return nil, apperror.New(apperror.Forbidden, "phone belongs to an unsupported account role")
		}
		if err := s.users.UpdateOTPProfile(ctx, u.ID, fullName, now); err != nil {
			return nil, err
		}
		u, err = s.users.FindByID(ctx, u.ID)
		if err != nil {
			return nil, err
		}
	}
	return s.issue(ctx, *u, request)
}

func otpRateLimited(message string) error {
	return apperror.NewDetailed(apperror.RateLimited, otp.CodeRateLimited, message, nil)
}

// hashOTP binds the stored hash to the phone and purpose, so a hash taken from
// one row cannot verify a code for a different number or flow.
func hashOTP(phone string, purpose otp.Purpose, code string) string {
	sum := sha256.Sum256([]byte(phone + "|" + string(purpose) + "|" + strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

func numericCode(length int) (string, error) {
	var builder strings.Builder
	for index := 0; index < length; index++ {
		digit, err := rand.Int(rand.Reader, big.NewInt(10))
		if err != nil {
			return "", apperror.Wrap(apperror.Internal, "could not generate a verification code", err)
		}
		builder.WriteByte(byte('0' + digit.Int64()))
	}
	return builder.String(), nil
}

func (s *AuthService) Register(ctx context.Context, input RegisterInput, request RequestContext) (*AuthResult, error) {
	input.Username = strings.TrimSpace(strings.ToLower(input.Username))
	if len(input.Password) < 8 {
		return nil, apperror.New(apperror.Invalid, "password must be at least 8 characters")
	}
	if len(input.Password) > 72 {
		return nil, apperror.New(apperror.Invalid, "password must be at most 72 characters")
	}
	if input.Role == "" {
		input.Role = user.RoleCustomer
	}
	if !input.Role.Valid() {
		return nil, apperror.New(apperror.Invalid, "invalid role")
	}
	if input.Role == user.RoleAdmin {
		return nil, apperror.New(apperror.Forbidden, "admin users must be created by an administrator")
	}
	if _, err := s.users.FindByUsername(ctx, input.Username); err == nil {
		return nil, apperror.New(apperror.Conflict, "username already exists")
	} else if apperror.KindOf(err) != apperror.NotFound {
		return nil, err
	}
	hash, err := s.hasher.Hash(input.Password)
	if err != nil {
		return nil, apperror.Wrap(apperror.Internal, "could not hash password", err)
	}
	u, err := user.New(input.Username, hash, input.FullName, input.Role, s.now.UTC())
	if err != nil {
		return nil, err
	}
	if err := s.users.Create(ctx, u); err != nil {
		return nil, err
	}
	return s.issue(ctx, *u, request)
}

func (s *AuthService) Login(ctx context.Context, input LoginInput, request RequestContext) (*AuthResult, error) {
	u, err := s.users.FindByUsername(ctx, strings.TrimSpace(input.Username))
	if err != nil {
		return nil, apperror.New(apperror.Unauthenticated, "invalid username or password")
	}
	if err := s.hasher.Compare(u.PasswordHash, input.Password); err != nil {
		return nil, apperror.New(apperror.Unauthenticated, "invalid username or password")
	}
	return s.issue(ctx, *u, request)
}

func (s *AuthService) Me(ctx context.Context, id uuid.UUID) (*user.User, error) {
	return s.users.FindByID(ctx, id)
}

// Refresh rotates a session. The presented token is revoked as the replacement
// is stored, so a token that leaked can be used at most once.
func (s *AuthService) Refresh(ctx context.Context, rawToken string, request RequestContext) (*AuthResult, error) {
	if s.sessions == nil {
		return nil, apperror.New(apperror.Unavailable, "sessions are not configured")
	}
	token := strings.TrimSpace(rawToken)
	if token == "" {
		return nil, apperror.NewField("refresh_token", "refresh_token is required")
	}
	stored, err := s.sessions.FindByHash(ctx, hashToken(token))
	if err != nil {
		if apperror.KindOf(err) == apperror.NotFound {
			return nil, invalidRefreshToken()
		}
		return nil, err
	}
	now := s.now.UTC()
	if !stored.Active(now) {
		// A token that was already rotated is being replayed, which means the
		// old value leaked. Signing out is different: it revokes without a
		// replacement and should not punish the account's other sessions.
		if stored.RevokedAt != nil && stored.ReplacedBy != nil {
			_, _ = s.sessions.RevokeAllForUser(ctx, stored.UserID, now)
		}
		return nil, invalidRefreshToken()
	}
	u, err := s.users.FindByID(ctx, stored.UserID)
	if err != nil {
		return nil, invalidRefreshToken()
	}
	value, next, err := s.newRefreshToken(*u, request, now)
	if err != nil {
		return nil, err
	}
	if err := s.sessions.Rotate(ctx, stored.ID, next); err != nil {
		if apperror.KindOf(err) == apperror.NotFound {
			return nil, invalidRefreshToken()
		}
		return nil, err
	}
	result, err := s.accessResult(ctx, *u)
	if err != nil {
		return nil, err
	}
	result.RefreshToken = value
	return result, nil
}

// Logout revokes a single session, or every session for the user.
func (s *AuthService) Logout(ctx context.Context, userID uuid.UUID, rawToken string, allSessions bool) (int, error) {
	if s.sessions == nil {
		return 0, apperror.New(apperror.Unavailable, "sessions are not configured")
	}
	now := s.now.UTC()
	if allSessions {
		return s.sessions.RevokeAllForUser(ctx, userID, now)
	}
	token := strings.TrimSpace(rawToken)
	if token == "" {
		return 0, apperror.NewField("refresh_token", "refresh_token is required unless all_sessions is true")
	}
	stored, err := s.sessions.FindByHash(ctx, hashToken(token))
	if err != nil {
		if apperror.KindOf(err) == apperror.NotFound {
			return 0, nil
		}
		return 0, err
	}
	if stored.UserID != userID {
		return 0, apperror.New(apperror.Forbidden, "refresh token belongs to another account")
	}
	if err := s.sessions.Revoke(ctx, stored.ID, now); err != nil {
		return 0, err
	}
	return 1, nil
}

func invalidRefreshToken() error {
	return apperror.NewDetailed(apperror.Unauthenticated, "REFRESH_TOKEN_INVALID", "refresh token is invalid or expired", nil)
}

func (s *AuthService) issue(ctx context.Context, u user.User, request RequestContext) (*AuthResult, error) {
	result, err := s.accessResult(ctx, u)
	if err != nil {
		return nil, err
	}
	if s.sessions == nil {
		return result, nil
	}
	value, token, err := s.newRefreshToken(u, request, s.now.UTC())
	if err != nil {
		return nil, err
	}
	if err := s.sessions.Create(ctx, token); err != nil {
		return nil, err
	}
	result.RefreshToken = value
	return result, nil
}

func (s *AuthService) accessResult(ctx context.Context, u user.User) (*AuthResult, error) {
	token, claims, err := s.issuer.Issue(ctx, u)
	if err != nil {
		return nil, apperror.Wrap(apperror.Internal, "could not issue token", err)
	}
	return &AuthResult{User: u, AccessToken: token, ExpiresAt: claims.ExpiresAt, Claims: claims}, nil
}

func (s *AuthService) newRefreshToken(u user.User, request RequestContext, now time.Time) (string, *session.RefreshToken, error) {
	value, err := secureToken()
	if err != nil {
		return "", nil, err
	}
	return value, &session.RefreshToken{
		ID:        uuid.New(),
		UserID:    u.ID,
		TokenHash: hashToken(value),
		ExpiresAt: now.Add(s.options.RefreshTokenTTL),
		UserAgent: truncate(request.UserAgent, 300),
		ClientIP:  request.ClientIP,
		CreatedAt: now,
	}, nil
}

// hashToken stores only a digest of the refresh token, so a database dump
// cannot be replayed against the API.
func hashToken(value string) string {
	sum := sha256.Sum256([]byte(value))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	return value[:max]
}
