package application

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
)

func TestBrandingIsNormalizedAndReturned(t *testing.T) {
	fixture := newBusinessFixture(t)
	created, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", CreateBusinessInput{
		Slug: "branded-shop", Name: "Branded", Category: "beauty",
		ThemeColors: &business.ThemeColors{Primary: "#2563EB", Secondary: "#0F172A", Accent: "#F59E0B"},
		Branding: &business.Branding{
			Tagline: "  زیبایی در آرامش  ",
			About:   " سالن تخصصی ",
			SocialLinks: []business.SocialLink{
				{Platform: " Instagram ", URL: "https://instagram.com/hora", Label: " اینستاگرام "},
				{Platform: "TELEGRAM", URL: "https://t.me/hora"},
			},
		},
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if created.Branding.Tagline != "زیبایی در آرامش" || created.Branding.About != "سالن تخصصی" {
		t.Fatalf("copy must be trimmed, got %+v", created.Branding)
	}
	if len(created.Branding.SocialLinks) != 2 {
		t.Fatalf("expected two links, got %+v", created.Branding.SocialLinks)
	}
	if created.Branding.SocialLinks[0].Platform != "instagram" {
		t.Fatalf("platform must be normalized to lowercase, got %q", created.Branding.SocialLinks[0].Platform)
	}
}

// TestBrandingRefusesANonHTTPLink is the guard against a javascript: URL
// reaching an anchor on the public page.
func TestBrandingRefusesANonHTTPLink(t *testing.T) {
	fixture := newBusinessFixture(t)
	_, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", CreateBusinessInput{
		Slug: "unsafe-links", Name: "Unsafe", Category: "beauty",
		ThemeColors: &business.ThemeColors{Primary: "#2563EB", Secondary: "#0F172A", Accent: "#F59E0B"},
		Branding: &business.Branding{SocialLinks: []business.SocialLink{
			{Platform: "instagram", URL: "javascript:alert(1)"},
		}},
	})
	if apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("expected a validation error, got %v", err)
	}
	if got := apperror.FieldOf(err); got != "branding.social_links[0].url" {
		t.Fatalf("expected the exact field path, got %q", got)
	}
}

func TestBrandingRejectsDuplicatePlatforms(t *testing.T) {
	fixture := newBusinessFixture(t)
	_, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", CreateBusinessInput{
		Slug: "dupe-links", Name: "Dupe", Category: "beauty",
		ThemeColors: &business.ThemeColors{Primary: "#2563EB", Secondary: "#0F172A", Accent: "#F59E0B"},
		Branding: &business.Branding{SocialLinks: []business.SocialLink{
			{Platform: "instagram", URL: "https://instagram.com/a"},
			{Platform: "Instagram", URL: "https://instagram.com/b"},
		}},
	})
	if got := apperror.FieldOf(err); got != "branding.social_links[1].platform" {
		t.Fatalf("expected the duplicate to be named, got %q (%v)", got, err)
	}
}

func TestServicesAreListedInTheOwnersOrder(t *testing.T) {
	fixture := newBusinessFixture(t)
	created, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", CreateBusinessInput{
		Slug: "ordered-services", Name: "Ordered", Category: "beauty",
		ThemeColors: &business.ThemeColors{Primary: "#2563EB", Secondary: "#0F172A", Accent: "#F59E0B"},
	})
	if err != nil {
		t.Fatal(err)
	}
	second := 2
	svc, err := fixture.service.CreateService(context.Background(), fixture.ownerID, "BUSINESS_OWNER", created.ID, CreateServiceInput{
		Name: "Colour", DurationMinutes: 90, PriceRials: 5000000, SortOrder: &second,
	})
	if err != nil {
		t.Fatalf("create service: %v", err)
	}
	if svc.SortOrder != 2 {
		t.Fatalf("expected the requested position, got %d", svc.SortOrder)
	}

	negative := -1
	if _, err := fixture.service.CreateService(context.Background(), fixture.ownerID, "BUSINESS_OWNER", created.ID, CreateServiceInput{
		Name: "Bad", DurationMinutes: 30, PriceRials: 1, SortOrder: &negative,
	}); apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("a negative position must be refused, got %v", err)
	}
}

// TestPreviewTokenShowsAnUnpublishedPage covers the whole P2 preview flow: the
// owner mints a link, the link works, and it never looks bookable.
func TestPreviewTokenShowsAnUnpublishedPage(t *testing.T) {
	now := time.Date(2026, 8, 4, 9, 0, 0, 0, time.UTC)
	businessID, ownerID := uuid.New(), uuid.New()
	businesses := newFakeBusinessRepo(&business.Business{
		ID: businessID, OwnerID: ownerID, Slug: "not-live-yet",
		Status: business.StatusPending, Published: false, Timezone: "Asia/Tehran",
		BookingSettings: common.DefaultBookingSettings(),
	})
	svc := newPreviewCapableService(businesses, clock.Fixed(now))

	// Without a token the page is refused, which is the whole point.
	if _, err := svc.GetPublicBusiness(context.Background(), "not-live-yet", ""); apperror.CodeOf(err) != "BUSINESS_NOT_PUBLISHED" {
		t.Fatalf("expected BUSINESS_NOT_PUBLISHED, got %v", err)
	}

	token, err := svc.IssuePreviewToken(context.Background(), ownerID, "BUSINESS_OWNER", businessID)
	if err != nil {
		t.Fatalf("issue preview token: %v", err)
	}
	if !token.ExpiresAt.Equal(now.Add(PreviewTokenTTL)) {
		t.Fatalf("expected a short-lived token, got %s", token.ExpiresAt)
	}

	page, err := svc.GetPublicBusiness(context.Background(), "not-live-yet", token.Token)
	if err != nil {
		t.Fatalf("preview: %v", err)
	}
	if !page.Preview {
		t.Fatal("the response must say it is a preview")
	}
	if page.BookingAcceptance.IsOpen {
		t.Fatal("a preview must never look bookable")
	}
}

func TestPreviewTokenRejectsAnotherOwner(t *testing.T) {
	businessID, ownerID := uuid.New(), uuid.New()
	businesses := newFakeBusinessRepo(&business.Business{
		ID: businessID, OwnerID: ownerID, Slug: "private", Timezone: "Asia/Tehran",
	})
	svc := newPreviewCapableService(businesses, clock.Fixed(time.Now()))

	if _, err := svc.IssuePreviewToken(context.Background(), uuid.New(), "BUSINESS_OWNER", businessID); apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected another owner to be refused, got %v", err)
	}
}

func TestExpiredOrForgedPreviewTokensAreRefused(t *testing.T) {
	now := time.Date(2026, 8, 4, 9, 0, 0, 0, time.UTC)
	businessID, ownerID := uuid.New(), uuid.New()
	businesses := newFakeBusinessRepo(&business.Business{
		ID: businessID, OwnerID: ownerID, Slug: "not-live-yet", Timezone: "Asia/Tehran",
	})
	svc := newPreviewCapableService(businesses, clock.Fixed(now))
	token, err := svc.IssuePreviewToken(context.Background(), ownerID, "BUSINESS_OWNER", businessID)
	if err != nil {
		t.Fatal(err)
	}

	// A tampered signature is refused.
	forged := token.Token[:strings.LastIndex(token.Token, ".")] + ".not-the-signature"
	if _, err := svc.GetPublicBusiness(context.Background(), "not-live-yet", forged); apperror.CodeOf(err) != CodePreviewTokenInvalid {
		t.Fatalf("expected PREVIEW_TOKEN_INVALID for a forged token, got %v", err)
	}

	// The same token is refused once it has expired.
	svc.preview.now = clock.Fixed(now.Add(PreviewTokenTTL + time.Minute))
	if _, err := svc.GetPublicBusiness(context.Background(), "not-live-yet", token.Token); apperror.CodeOf(err) != CodePreviewTokenInvalid {
		t.Fatalf("expected PREVIEW_TOKEN_INVALID after expiry, got %v", err)
	}
}

// TestPreviewTokenIsBoundToOneBusiness stops a link for one page opening
// another.
func TestPreviewTokenIsBoundToOneBusiness(t *testing.T) {
	now := time.Date(2026, 8, 4, 9, 0, 0, 0, time.UTC)
	ownerID := uuid.New()
	first, second := uuid.New(), uuid.New()
	businesses := newFakeBusinessRepo(
		&business.Business{ID: first, OwnerID: ownerID, Slug: "first", Timezone: "Asia/Tehran"},
		&business.Business{ID: second, OwnerID: ownerID, Slug: "second", Timezone: "Asia/Tehran"},
	)
	svc := newPreviewCapableService(businesses, clock.Fixed(now))
	token, err := svc.IssuePreviewToken(context.Background(), ownerID, "BUSINESS_OWNER", first)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GetPublicBusiness(context.Background(), "second", token.Token); apperror.CodeOf(err) != CodePreviewTokenInvalid {
		t.Fatalf("a token for one business must not open another, got %v", err)
	}
}

// newPreviewCapableService wires just enough of the business service to
// exercise preview links.
func newPreviewCapableService(businesses *fakeBusinessRepo, now clock.Clock) *BusinessService {
	services := &fakeServiceRepo{items: map[uuid.UUID]*service.Service{}}
	staffRepo := &fakeStaffRepo{}
	availability := NewAvailabilityService(businesses, services, staffRepo, &fakeBookingRepo{})
	availability.now = now
	svc := NewBusinessService(businesses, services, staffRepo, &fakeFileRepo{}, availability)
	svc.now = now
	svc.preview = NewPreviewSigner("preview-signing-secret", "https://hora.test", now)
	svc.audit = NewAuditService(&fakeAuditRepo{}, now)
	return svc
}
