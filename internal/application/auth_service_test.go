package application

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/auth"
	"github.com/majid/omid-booking/internal/domain/otp"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// stubIssuer keeps the auth tests focused on OTP and session rules rather than
// on JWT signing.
type stubIssuer struct{ counter int }

func (s *stubIssuer) Issue(ctx context.Context, u user.User) (string, auth.Claims, error) {
	s.counter++
	claims := auth.Claims{
		UserID: u.ID, Username: u.Username, Role: u.Role,
		IssuedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(time.Hour),
	}
	return "access-token", claims, nil
}

func (s *stubIssuer) Parse(ctx context.Context, raw string) (auth.Claims, error) {
	return auth.Claims{}, apperror.New(apperror.Unauthenticated, "not implemented")
}

type authFixture struct {
	service  *AuthService
	otps     *fakeOTPRepo
	users    *fakeUserRepo
	sessions *fakeSessionRepo
	outbox   *fakeSMSRepo
	clock    time.Time
}

func newAuthFixture(t *testing.T, exposeCode bool) *authFixture {
	t.Helper()
	fixture := &authFixture{
		otps:     &fakeOTPRepo{},
		users:    newFakeUserRepo(),
		sessions: newFakeSessionRepo(),
		outbox:   &fakeSMSRepo{},
		clock:    time.Date(2026, 8, 3, 8, 0, 0, 0, time.UTC),
	}
	fixture.service = NewAuthService(fixture.users, fixture.otps, fixture.sessions, nil, &stubIssuer{},
		NewNotifier(nil, fixture.outbox, 3), Options{ExposeOTPCode: exposeCode, OTPCodeLength: 5, OTPTTL: 5 * time.Minute})
	fixture.service.now = func() time.Time { return fixture.clock }
	return fixture
}

func (f *authFixture) advance(d time.Duration) { f.clock = f.clock.Add(d) }

// storedCode reads the plaintext code from the fixture, which is only possible
// because the debug option is on. Production never exposes it.
func (f *authFixture) requestCode(t *testing.T, phone string, purpose otp.Purpose) string {
	t.Helper()
	result, err := f.service.RequestOTP(context.Background(), phone, purpose, RequestContext{ClientIP: "10.0.0.1"})
	if err != nil {
		t.Fatalf("request OTP: %v", err)
	}
	if result.DebugCode == "" {
		t.Fatal("fixture requires the debug code to be exposed")
	}
	return result.DebugCode
}

func TestOTPCodeIsNeverStoredInPlainText(t *testing.T) {
	fixture := newAuthFixture(t, true)
	code := fixture.requestCode(t, "09121234567", otp.PurposeRegister)
	if len(fixture.otps.challenges) != 1 {
		t.Fatalf("expected one challenge, got %d", len(fixture.otps.challenges))
	}
	stored := fixture.otps.challenges[0]
	if stored.CodeHash == code {
		t.Fatal("the verification code must not be stored in plain text")
	}
	if len(stored.CodeHash) != 64 {
		t.Fatalf("expected a sha256 digest, got %d characters", len(stored.CodeHash))
	}
	if stored.Phone != "+989121234567" {
		t.Fatalf("expected the phone to be normalized, got %s", stored.Phone)
	}
}

func TestOTPIsNotExposedInProductionMode(t *testing.T) {
	fixture := newAuthFixture(t, false)
	result, err := fixture.service.RequestOTP(context.Background(), "09121234567", otp.PurposeRegister, RequestContext{ClientIP: "10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if result.DebugCode != "" {
		t.Fatal("the code must never be returned when it is not exposed")
	}
	// It still has to reach the user, so it is queued for delivery.
	if len(fixture.outbox.templates()) != 1 || fixture.outbox.templates()[0] != "OTP" {
		t.Fatalf("expected the code to be queued for delivery, got %v", fixture.outbox.templates())
	}
}

func TestOTPIsSingleUse(t *testing.T) {
	fixture := newAuthFixture(t, true)
	code := fixture.requestCode(t, "09121234567", otp.PurposeRegister)

	if _, err := fixture.service.VerifyOTP(context.Background(), "09121234567", code, "Hora Owner",
		otp.PurposeRegister, user.RoleBusinessOwner, RequestContext{}); err != nil {
		t.Fatalf("first verification failed: %v", err)
	}
	_, err := fixture.service.VerifyOTP(context.Background(), "09121234567", code, "Hora Owner",
		otp.PurposeRegister, user.RoleBusinessOwner, RequestContext{})
	if apperror.CodeOf(err) != otp.CodeNotFound && apperror.CodeOf(err) != otp.CodeAlreadyUsed {
		t.Fatalf("expected a consumed code to be refused, got %v", err)
	}
}

func TestOTPIsBoundToItsPurpose(t *testing.T) {
	fixture := newAuthFixture(t, true)
	code := fixture.requestCode(t, "09121234567", otp.PurposeRegister)

	// A code issued for registration must not satisfy a login.
	_, err := fixture.service.VerifyOTP(context.Background(), "09121234567", code, "",
		otp.PurposeLogin, user.RoleBusinessOwner, RequestContext{})
	if apperror.CodeOf(err) != otp.CodeNotFound {
		t.Fatalf("expected a purpose mismatch to be refused, got %v", err)
	}
}

func TestExpiredOTPIsRejected(t *testing.T) {
	fixture := newAuthFixture(t, true)
	code := fixture.requestCode(t, "09121234567", otp.PurposeRegister)
	fixture.advance(6 * time.Minute)

	_, err := fixture.service.VerifyOTP(context.Background(), "09121234567", code, "Hora Owner",
		otp.PurposeRegister, user.RoleBusinessOwner, RequestContext{})
	if apperror.CodeOf(err) != otp.CodeExpired {
		t.Fatalf("expected OTP_EXPIRED, got %v", err)
	}
}

func TestWrongOTPIsRejectedAndEventuallyRateLimited(t *testing.T) {
	fixture := newAuthFixture(t, true)
	code := fixture.requestCode(t, "09121234567", otp.PurposeRegister)
	wrong := "00000"
	if code == wrong {
		wrong = "11111"
	}

	for attempt := 0; attempt < otpMaxAttempts; attempt++ {
		_, err := fixture.service.VerifyOTP(context.Background(), "09121234567", wrong, "Hora Owner",
			otp.PurposeRegister, user.RoleBusinessOwner, RequestContext{})
		if apperror.CodeOf(err) != otp.CodeInvalid {
			t.Fatalf("attempt %d: expected OTP_INVALID, got %v", attempt, err)
		}
	}
	// Once the attempt budget is spent, even the correct code is refused.
	_, err := fixture.service.VerifyOTP(context.Background(), "09121234567", code, "Hora Owner",
		otp.PurposeRegister, user.RoleBusinessOwner, RequestContext{})
	if apperror.CodeOf(err) != otp.CodeRateLimited {
		t.Fatalf("expected OTP_RATE_LIMITED after too many attempts, got %v", err)
	}
}

func TestOTPResendIsThrottled(t *testing.T) {
	fixture := newAuthFixture(t, true)
	fixture.requestCode(t, "09121234567", otp.PurposeRegister)

	_, err := fixture.service.RequestOTP(context.Background(), "09121234567", otp.PurposeRegister, RequestContext{ClientIP: "10.0.0.1"})
	if apperror.CodeOf(err) != otp.CodeRateLimited {
		t.Fatalf("expected an immediate resend to be throttled, got %v", err)
	}
	if apperror.DetailsOf(err)["retry_after_seconds"] == nil {
		t.Fatal("expected the throttle to say how long to wait")
	}

	fixture.advance(otpResendInterval)
	if _, err := fixture.service.RequestOTP(context.Background(), "09121234567", otp.PurposeRegister, RequestContext{ClientIP: "10.0.0.1"}); err != nil {
		t.Fatalf("expected a resend after the interval to succeed: %v", err)
	}
}

func TestOTPRequestsAreCappedPerPhone(t *testing.T) {
	fixture := newAuthFixture(t, true)
	for request := 0; request < otpRequestsPerPhone; request++ {
		if _, err := fixture.service.RequestOTP(context.Background(), "09121234567", otp.PurposeRegister, RequestContext{ClientIP: "10.0.0.1"}); err != nil {
			t.Fatalf("request %d failed: %v", request, err)
		}
		fixture.advance(otpResendInterval)
	}
	_, err := fixture.service.RequestOTP(context.Background(), "09121234567", otp.PurposeRegister, RequestContext{ClientIP: "10.0.0.1"})
	if apperror.CodeOf(err) != otp.CodeRateLimited {
		t.Fatalf("expected the per-phone cap to apply, got %v", err)
	}
}

func TestOTPRequestsAreCappedPerAddress(t *testing.T) {
	fixture := newAuthFixture(t, true)
	// Each request uses a different number but the same address.
	for request := 0; request < otpRequestsPerIP; request++ {
		phone := "0912000" + pad4(request)
		if _, err := fixture.service.RequestOTP(context.Background(), phone, otp.PurposeRegister, RequestContext{ClientIP: "10.0.0.9"}); err != nil {
			t.Fatalf("request %d failed: %v", request, err)
		}
	}
	_, err := fixture.service.RequestOTP(context.Background(), "09129999999", otp.PurposeRegister, RequestContext{ClientIP: "10.0.0.9"})
	if apperror.CodeOf(err) != otp.CodeRateLimited {
		t.Fatalf("expected the per-address cap to apply, got %v", err)
	}
	// A different address is unaffected.
	if _, err := fixture.service.RequestOTP(context.Background(), "09129999999", otp.PurposeRegister, RequestContext{ClientIP: "10.0.0.10"}); err != nil {
		t.Fatalf("a different address must not be limited: %v", err)
	}
}

func pad4(value int) string {
	digits := []byte{'0', '0', '0', '0'}
	for index := 3; index >= 0 && value > 0; index-- {
		digits[index] = byte('0' + value%10)
		value /= 10
	}
	return string(digits)
}

func TestVerifyIssuesARefreshTokenThatRotates(t *testing.T) {
	fixture := newAuthFixture(t, true)
	code := fixture.requestCode(t, "09121234567", otp.PurposeRegister)
	result, err := fixture.service.VerifyOTP(context.Background(), "09121234567", code, "Hora Owner",
		otp.PurposeRegister, user.RoleBusinessOwner, RequestContext{ClientIP: "10.0.0.1", UserAgent: "test"})
	if err != nil {
		t.Fatalf("verify: %v", err)
	}
	if result.RefreshToken == "" {
		t.Fatal("expected a refresh token to be issued")
	}
	// Only the digest is stored, so a database dump cannot be replayed.
	if _, exists := fixture.sessions.tokens[result.RefreshToken]; exists {
		t.Fatal("the refresh token must not be stored in plain text")
	}

	refreshed, err := fixture.service.Refresh(context.Background(), result.RefreshToken, RequestContext{ClientIP: "10.0.0.1"})
	if err != nil {
		t.Fatalf("refresh: %v", err)
	}
	if refreshed.RefreshToken == result.RefreshToken {
		t.Fatal("expected the refresh token to rotate")
	}

	// Replaying the old token fails and, because it was already revoked, drops
	// every session for that user.
	if _, err := fixture.service.Refresh(context.Background(), result.RefreshToken, RequestContext{}); apperror.CodeOf(err) != "REFRESH_TOKEN_INVALID" {
		t.Fatalf("expected a replayed token to be refused, got %v", err)
	}
	if _, err := fixture.service.Refresh(context.Background(), refreshed.RefreshToken, RequestContext{}); apperror.CodeOf(err) != "REFRESH_TOKEN_INVALID" {
		t.Fatalf("expected the whole session family to be revoked after a replay, got %v", err)
	}
}

func TestLogoutRevokesOneOrAllSessions(t *testing.T) {
	fixture := newAuthFixture(t, true)
	code := fixture.requestCode(t, "09121234567", otp.PurposeRegister)
	first, err := fixture.service.VerifyOTP(context.Background(), "09121234567", code, "Hora Owner",
		otp.PurposeRegister, user.RoleBusinessOwner, RequestContext{})
	if err != nil {
		t.Fatal(err)
	}
	fixture.advance(otpResendInterval)
	code = fixture.requestCode(t, "09121234567", otp.PurposeLogin)
	second, err := fixture.service.VerifyOTP(context.Background(), "09121234567", code, "",
		otp.PurposeLogin, user.RoleBusinessOwner, RequestContext{})
	if err != nil {
		t.Fatal(err)
	}

	revoked, err := fixture.service.Logout(context.Background(), first.User.ID, first.RefreshToken, false)
	if err != nil || revoked != 1 {
		t.Fatalf("expected one session to be revoked, got %d (%v)", revoked, err)
	}
	if _, err := fixture.service.Refresh(context.Background(), first.RefreshToken, RequestContext{}); err == nil {
		t.Fatal("expected the revoked session to stop working")
	}
	if _, err := fixture.service.Refresh(context.Background(), second.RefreshToken, RequestContext{}); err != nil {
		t.Fatalf("the other session must keep working: %v", err)
	}

	if _, err := fixture.service.Logout(context.Background(), first.User.ID, "", true); err != nil {
		t.Fatalf("sign out everywhere: %v", err)
	}
	if _, err := fixture.service.Refresh(context.Background(), second.RefreshToken, RequestContext{}); err == nil {
		t.Fatal("expected signing out everywhere to end every session")
	}
}

func TestLogoutRefusesAnotherAccountsToken(t *testing.T) {
	fixture := newAuthFixture(t, true)
	code := fixture.requestCode(t, "09121234567", otp.PurposeRegister)
	result, err := fixture.service.VerifyOTP(context.Background(), "09121234567", code, "Hora Owner",
		otp.PurposeRegister, user.RoleBusinessOwner, RequestContext{})
	if err != nil {
		t.Fatal(err)
	}
	// Signing out is authorized against the caller's own account, not against
	// whichever token they happened to send.
	_, err = fixture.service.Logout(context.Background(), uuid.New(), result.RefreshToken, false)
	if apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected another account's token to be refused, got %v", err)
	}
	if _, err := fixture.service.Refresh(context.Background(), result.RefreshToken, RequestContext{}); err != nil {
		t.Fatalf("the session must survive the refused sign out: %v", err)
	}
}
