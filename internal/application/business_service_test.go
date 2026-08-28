package application

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/file"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

type businessFixture struct {
	repo    *fakeBusinessRepo
	files   *fakeFileRepo
	service *BusinessService
	ownerID uuid.UUID
	now     time.Time
}

func newBusinessFixture(t *testing.T) *businessFixture {
	t.Helper()
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, time.UTC)
	repo := newFakeBusinessRepo()
	services := &fakeServiceRepo{items: map[uuid.UUID]*service.Service{}}
	staffRepo := &fakeStaffRepo{items: map[uuid.UUID]*staff.StaffMember{}}
	bookings := &fakeBookingRepo{}
	files := &fakeFileRepo{}
	availability := NewAvailabilityService(repo, services, staffRepo, bookings)
	svc := NewBusinessService(repo, services, staffRepo, files, availability)
	svc.now = func() time.Time { return now }
	return &businessFixture{repo: repo, files: files, service: svc, ownerID: uuid.New(), now: now}
}

func validCreateInput() CreateBusinessInput {
	return CreateBusinessInput{
		Slug: "hora-beauty", Name: "سالن زیبایی هورا", Category: "beauty",
		Address: "تهران", Phone: "09121234567", Timezone: "Asia/Tehran",
		ThemeColors: &business.ThemeColors{Primary: "#2563eb", Secondary: "#0f172a", Accent: "#f59e0b"},
	}
}

func TestCreateBusinessNormalizesThemeColors(t *testing.T) {
	fixture := newBusinessFixture(t)
	created, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", validCreateInput())
	if err != nil {
		t.Fatalf("create business: %v", err)
	}
	want := business.ThemeColors{Primary: "#2563EB", Secondary: "#0F172A", Accent: "#F59E0B"}
	if created.ThemeColors != want {
		t.Fatalf("expected colours normalized to uppercase #RRGGBB, got %+v", created.ThemeColors)
	}
	if created.Logo != nil {
		t.Fatalf("expected logo to be null without a file, got %+v", created.Logo)
	}
}

func TestCreateBusinessRequiresAllThreeThemeColors(t *testing.T) {
	fixture := newBusinessFixture(t)

	input := validCreateInput()
	input.ThemeColors = nil
	if _, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", input); apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("expected theme_colors to be required, got %v", err)
	}

	input = validCreateInput()
	input.ThemeColors = &business.ThemeColors{Primary: "#2563EB", Secondary: "#0F172A"}
	err := fixture.service.mustFailCreate(t, fixture.ownerID, input)
	if apperror.FieldOf(err) != "theme_colors.accent" {
		t.Fatalf("expected the missing colour to be named, got %s", apperror.FieldOf(err))
	}
}

func TestThemeColorsRejectShorthandHex(t *testing.T) {
	fixture := newBusinessFixture(t)
	input := validCreateInput()
	input.ThemeColors = &business.ThemeColors{Primary: "#25E", Secondary: "#0F172A", Accent: "#F59E0B"}
	err := fixture.service.mustFailCreate(t, fixture.ownerID, input)
	if apperror.FieldOf(err) != "theme_colors.primary" {
		t.Fatalf("expected the shorthand colour to be rejected by field, got %s", apperror.FieldOf(err))
	}
}

// mustFailCreate keeps the colour assertions readable.
func (s *BusinessService) mustFailCreate(t *testing.T, ownerID uuid.UUID, input CreateBusinessInput) error {
	t.Helper()
	_, err := s.CreateBusiness(context.Background(), ownerID, "BUSINESS_OWNER", input)
	if apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("expected a validation error, got %v", err)
	}
	return err
}

func TestUpdateRejectsPartialThemeColors(t *testing.T) {
	fixture := newBusinessFixture(t)
	created, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", validCreateInput())
	if err != nil {
		t.Fatal(err)
	}
	_, err = fixture.service.UpdateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", created.ID, UpdateBusinessInput{
		ThemeColors: &business.ThemeColors{Primary: "#111111", Secondary: "#222222"},
	})
	if apperror.KindOf(err) != apperror.Validation || apperror.FieldOf(err) != "theme_colors.accent" {
		t.Fatalf("expected an incomplete colour object to be rejected, got %v", err)
	}
}

func TestLogoFileMustBelongToTheOwner(t *testing.T) {
	fixture := newBusinessFixture(t)
	strangerFile := &file.File{ID: uuid.New(), OwnerID: uuid.New(), URL: "https://cdn.example.com/a.png", MimeType: "image/png"}
	if err := fixture.files.Create(context.Background(), strangerFile); err != nil {
		t.Fatal(err)
	}
	input := validCreateInput()
	input.LogoFileID = &strangerFile.ID
	_, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", input)
	if apperror.KindOf(err) != apperror.Validation || apperror.FieldOf(err) != "logo_file_id" {
		t.Fatalf("expected another owner's file to be rejected, got %v", err)
	}
}

func TestLogoCanBeSetAndClearedWithNull(t *testing.T) {
	fixture := newBusinessFixture(t)
	logo := &file.File{ID: uuid.New(), OwnerID: fixture.ownerID, URL: "https://cdn.example.com/logo.png", MimeType: "image/png"}
	if err := fixture.files.Create(context.Background(), logo); err != nil {
		t.Fatal(err)
	}
	input := validCreateInput()
	input.LogoFileID = &logo.ID
	created, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", input)
	if err != nil {
		t.Fatalf("create business: %v", err)
	}
	if created.LogoFileID == nil || *created.LogoFileID != logo.ID {
		t.Fatalf("expected the logo file to be attached, got %+v", created.LogoFileID)
	}

	// An explicit null clears the logo; omitting the field leaves it alone.
	updated, err := fixture.service.UpdateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", created.ID, UpdateBusinessInput{
		Name: strPtr("unchanged logo"),
	})
	if err != nil {
		t.Fatal(err)
	}
	if updated.LogoFileID == nil {
		t.Fatal("omitting logo_file_id must not clear the logo")
	}
	cleared, err := fixture.service.UpdateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", created.ID, UpdateBusinessInput{
		LogoFileID: OptionalUUID{Set: true, Value: nil},
	})
	if err != nil {
		t.Fatal(err)
	}
	if cleared.LogoFileID != nil || cleared.Logo != nil {
		t.Fatalf("expected a null logo_file_id to clear the logo, got %+v", cleared.LogoFileID)
	}
}

func TestLegacyWorkingHoursStillAccepted(t *testing.T) {
	fixture := newBusinessFixture(t)
	input := validCreateInput()
	input.WorkingHours = []common.WorkingPeriod{{Weekday: 6, Open: "09:00", Close: "20:00"}}
	created, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", input)
	if err != nil {
		t.Fatalf("create business: %v", err)
	}
	if len(created.WeeklyHours) != 1 || len(created.WeeklyHours[0].Periods) != 1 {
		t.Fatalf("expected the legacy schedule to map onto one period, got %+v", created.WeeklyHours)
	}
	if created.WeeklyHours[0].Periods[0].Open != "09:00" || created.WeeklyHours[0].Periods[0].Close != "20:00" {
		t.Fatalf("unexpected mapped period: %+v", created.WeeklyHours[0].Periods[0])
	}
	// The legacy view is still returned so older clients keep working.
	if len(created.WorkingHours) != 1 || created.WorkingHours[0].Close != "20:00" {
		t.Fatalf("expected working_hours to still be returned, got %+v", created.WorkingHours)
	}
}

func TestUpdateRejectsAnotherOwner(t *testing.T) {
	fixture := newBusinessFixture(t)
	created, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", validCreateInput())
	if err != nil {
		t.Fatal(err)
	}
	_, err = fixture.service.UpdateBusiness(context.Background(), uuid.New(), "BUSINESS_OWNER", created.ID, UpdateBusinessInput{
		Name: strPtr("hijacked"),
	})
	if apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected another owner to be refused, got %v", err)
	}
}

func TestOnlyAdminsCanChangeBusinessStatus(t *testing.T) {
	fixture := newBusinessFixture(t)
	created, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", validCreateInput())
	if err != nil {
		t.Fatal(err)
	}
	active := business.StatusActive
	if _, err := fixture.service.UpdateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", created.ID, UpdateBusinessInput{
		Status: &active,
	}); apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("an owner must not approve their own business, got %v", err)
	}
}

func TestPublishIsSeparateFromAdminApproval(t *testing.T) {
	fixture := newBusinessFixture(t)
	created, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", validCreateInput())
	if err != nil {
		t.Fatal(err)
	}
	if created.Published {
		t.Fatal("a new business must start unpublished")
	}
	published, err := fixture.service.SetPublished(context.Background(), ownerActor(fixture.ownerID), "BUSINESS_OWNER", created.ID, true)
	if err != nil {
		t.Fatalf("publish: %v", err)
	}
	if !published.Published {
		t.Fatal("expected the business to be published")
	}
	// Publishing does not approve the business: the admin review status is
	// untouched and the page stays unbookable.
	if published.Status != business.StatusPending {
		t.Fatalf("publishing must not change the review status, got %s", published.Status)
	}
	if apperror.CodeOf(published.Bookable()) != "BUSINESS_NOT_APPROVED" {
		t.Fatalf("expected an unapproved business to stay unbookable, got %v", published.Bookable())
	}

	if _, err := fixture.service.SetPublished(context.Background(), ownerActor(uuid.New()), "BUSINESS_OWNER", created.ID, false); apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected another owner to be refused, got %v", err)
	}
}

func TestSlugAvailability(t *testing.T) {
	fixture := newBusinessFixture(t)
	if _, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", validCreateInput()); err != nil {
		t.Fatal(err)
	}

	taken, err := fixture.service.CheckSlug(context.Background(), uuid.New(), "BUSINESS_OWNER", "Hora-Beauty")
	if err != nil {
		t.Fatal(err)
	}
	if taken.Available {
		t.Fatal("expected the slug check to be case insensitive")
	}

	free, err := fixture.service.CheckSlug(context.Background(), fixture.ownerID, "BUSINESS_OWNER", "hora-nails")
	if err != nil {
		t.Fatal(err)
	}
	if !free.Available {
		t.Fatalf("expected an unused slug to be available, got %+v", free)
	}

	// The owner renaming their own business must not collide with itself.
	own, err := fixture.service.CheckSlug(context.Background(), fixture.ownerID, "BUSINESS_OWNER", "hora-beauty")
	if err != nil {
		t.Fatal(err)
	}
	if !own.Available {
		t.Fatal("an owner must not be blocked by their own slug")
	}

	reserved, err := fixture.service.CheckSlug(context.Background(), fixture.ownerID, "BUSINESS_OWNER", "admin")
	if err != nil {
		t.Fatal(err)
	}
	if reserved.Available {
		t.Fatal("expected a system slug to be reserved")
	}
}

func TestReservedAndMalformedSlugsAreRejectedOnCreate(t *testing.T) {
	fixture := newBusinessFixture(t)
	for _, slug := range []string{"admin", "dashboard", "ab", "Has Spaces", "-leading"} {
		input := validCreateInput()
		input.Slug = slug
		if _, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", input); apperror.KindOf(err) != apperror.Validation {
			t.Fatalf("expected slug %q to be rejected, got %v", slug, err)
		}
	}
}

func TestDuplicateSlugReportsStableCode(t *testing.T) {
	fixture := newBusinessFixture(t)
	if _, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", validCreateInput()); err != nil {
		t.Fatal(err)
	}
	_, err := fixture.service.CreateBusiness(context.Background(), uuid.New(), "BUSINESS_OWNER", validCreateInput())
	if apperror.CodeOf(err) != "SLUG_TAKEN" {
		t.Fatalf("expected SLUG_TAKEN, got %v", err)
	}
}

func TestPublicBusinessRequiresPublishAndApproval(t *testing.T) {
	fixture := newBusinessFixture(t)
	created, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", validCreateInput())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := fixture.service.GetPublicBusiness(context.Background(), "hora-beauty", ""); apperror.CodeOf(err) != "BUSINESS_NOT_PUBLISHED" {
		t.Fatalf("expected BUSINESS_NOT_PUBLISHED, got %v", err)
	}

	stored := fixture.repo.items[created.ID]
	stored.Published = true
	stored.Status = business.StatusActive
	stored.BookingSettings = common.BookingSettings{
		BookingHorizonDays: 60,
		OnlineBookingHours: common.OnlineBookingHours{Enabled: true, Open: "07:00", Close: "23:00"},
	}

	// 08:00 UTC is 11:30 in Tehran, inside the acceptance window.
	page, err := fixture.service.GetPublicBusiness(context.Background(), "hora-beauty", "")
	if err != nil {
		t.Fatalf("public page: %v", err)
	}
	if !page.BookingAcceptance.IsOpen || page.BookingAcceptance.ReopensAt != nil {
		t.Fatalf("expected acceptance to be open, got %+v", page.BookingAcceptance)
	}
	if page.Business.ThemeColors.Primary != "#2563EB" {
		t.Fatalf("the public page must carry the theme colours, got %+v", page.Business.ThemeColors)
	}
}

func TestPublicBusinessReportsWhenAcceptanceReopens(t *testing.T) {
	fixture := newBusinessFixture(t)
	created, err := fixture.service.CreateBusiness(context.Background(), fixture.ownerID, "BUSINESS_OWNER", validCreateInput())
	if err != nil {
		t.Fatal(err)
	}
	stored := fixture.repo.items[created.ID]
	stored.Published = true
	stored.Status = business.StatusActive
	stored.BookingSettings = common.BookingSettings{
		BookingHorizonDays: 60,
		OnlineBookingHours: common.OnlineBookingHours{Enabled: true, Open: "07:00", Close: "09:00"},
	}

	// 08:00 UTC is 11:30 in Tehran, after the window closed at 09:00.
	page, err := fixture.service.GetPublicBusiness(context.Background(), "hora-beauty", "")
	if err != nil {
		t.Fatal(err)
	}
	if page.BookingAcceptance.IsOpen {
		t.Fatal("expected acceptance to be closed")
	}
	if got := page.BookingAcceptance.ReopensAt.Format(time.RFC3339); got != "2026-08-04T07:00:00+03:30" {
		t.Fatalf("unexpected reopens_at: %s", got)
	}
}

func strPtr(value string) *string { return &value }
