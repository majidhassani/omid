package application

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
)

// PreviewTokenTTL is how long a preview link stays usable. It is short on
// purpose: the link bypasses the publish check, so it should not outlive the
// review it was made for.
const PreviewTokenTTL = 30 * time.Minute

// CodePreviewTokenInvalid is the stable code an expired or forged preview link
// reports.
const CodePreviewTokenInvalid = "PREVIEW_TOKEN_INVALID"

// PreviewToken is a short-lived link that lets the owner look at an unpublished
// page exactly as a customer would.
//
// It is signed rather than stored: the payload names one business and one
// expiry, and the signature is what proves the server issued it. Nothing about
// the token grants booking rights, so a leaked link can only read.
type PreviewToken struct {
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
	// URL is the ready-made link, when a public base URL is configured.
	URL string `json:"url,omitempty"`
}

// PreviewSigner issues and verifies preview tokens.
type PreviewSigner struct {
	secret []byte
	// baseURL builds the ready-made link. An empty value returns the bare token.
	baseURL string
	now     clock.Clock
}

func NewPreviewSigner(secret, baseURL string, now clock.Clock) *PreviewSigner {
	return &PreviewSigner{
		secret:  []byte(secret),
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		now:     now.Or(clock.System),
	}
}

// Issue mints a token for one business. Only its owner or an admin may ask.
func (s *BusinessService) IssuePreviewToken(ctx context.Context, actorID uuid.UUID, actorRole user.Role, businessID uuid.UUID) (*PreviewToken, error) {
	b, err := s.requireBusinessManager(ctx, actorID, actorRole, businessID)
	if err != nil {
		return nil, err
	}
	if s.preview == nil {
		return nil, apperror.New(apperror.Unavailable, "preview links are not configured")
	}
	return s.preview.issue(b.ID, b.Slug), nil
}

func (p *PreviewSigner) issue(businessID uuid.UUID, slug string) *PreviewToken {
	expiresAt := p.now.UTC().Add(PreviewTokenTTL)
	payload := businessID.String() + "." + strconv.FormatInt(expiresAt.Unix(), 10)
	token := payload + "." + p.sign(payload)
	result := &PreviewToken{Token: token, ExpiresAt: expiresAt}
	if p.baseURL != "" && slug != "" {
		result.URL = p.baseURL + "/api/v1/public/businesses/" + slug + "?preview_token=" + token
	}
	return result
}

// verify reports which business a token names, or an error when it is expired,
// tampered with, or simply not one of ours.
func (p *PreviewSigner) verify(token string) (uuid.UUID, error) {
	invalid := apperror.NewDetailed(apperror.Forbidden, CodePreviewTokenInvalid,
		"the preview link is invalid or has expired", nil)
	parts := strings.Split(strings.TrimSpace(token), ".")
	if len(parts) != 3 {
		return uuid.Nil, invalid
	}
	payload := parts[0] + "." + parts[1]
	if !hmac.Equal([]byte(parts[2]), []byte(p.sign(payload))) {
		return uuid.Nil, invalid
	}
	expiresAt, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil || p.now.UTC().After(time.Unix(expiresAt, 0).UTC()) {
		return uuid.Nil, invalid
	}
	businessID, err := uuid.Parse(parts[0])
	if err != nil {
		return uuid.Nil, invalid
	}
	return businessID, nil
}

func (p *PreviewSigner) sign(payload string) string {
	mac := hmac.New(sha256.New, p.secret)
	mac.Write([]byte(payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}
