package application

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/audit"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/clock"
)

type staffFixture struct {
	service    *BusinessService
	staff      *fakeStaffRepo
	events     *fakeAuditRepo
	businessID uuid.UUID
	ownerID    uuid.UUID
	serviceID  uuid.UUID
	memberID   uuid.UUID
	now        time.Time
}

func newStaffFixture(t *testing.T) *staffFixture {
	t.Helper()
	now := time.Date(2026, 8, 4, 9, 0, 0, 0, time.UTC)
	businessID, ownerID, serviceID, memberID := uuid.New(), uuid.New(), uuid.New(), uuid.New()

	businesses := newFakeBusinessRepo(&business.Business{
		ID: businessID, OwnerID: ownerID, Slug: "staff-fixture",
		Status: business.StatusActive, Published: true, Timezone: "Asia/Tehran",
	})
	services := &fakeServiceRepo{items: map[uuid.UUID]*service.Service{
		serviceID: {ID: serviceID, BusinessID: businessID, Name: "Haircut", DurationMinutes: 60, Active: true},
	}}
	staffRepo := &fakeStaffRepo{items: map[uuid.UUID]*staff.StaffMember{
		memberID: {
			ID: memberID, BusinessID: businessID, Name: "Sara", Active: true,
			AssignedServiceIDs: []uuid.UUID{serviceID},
			WeeklyHours:        common.DefaultWeeklyHours(),
		},
	}}
	events := &fakeAuditRepo{}
	pinned := clock.Fixed(now)

	availability := NewAvailabilityService(businesses, services, staffRepo, &fakeBookingRepo{})
	availability.now = pinned
	svc := NewBusinessService(businesses, services, staffRepo, &fakeFileRepo{}, availability)
	svc.now = pinned
	svc.audit = NewAuditService(events, pinned)

	return &staffFixture{
		service: svc, staff: staffRepo, events: events,
		businessID: businessID, ownerID: ownerID, serviceID: serviceID, memberID: memberID, now: now,
	}
}

func TestStaffProfileServicesAndHoursAreEditable(t *testing.T) {
	f := newStaffFixture(t)
	name, bio := "سارا محمدی", "متخصص رنگ مو"
	updated, err := f.service.UpdateStaff(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER",
		f.businessID, f.memberID, UpdateStaffInput{
			Name: &name, Bio: &bio,
			AssignedServiceIDs: []uuid.UUID{},
			WeeklyHours: []common.WeeklyHours{
				{Weekday: 6, Periods: []common.Period{{Open: "10:00", Close: "14:00"}}},
			},
		})
	if err != nil {
		t.Fatalf("update staff: %v", err)
	}
	if updated.Name != name || updated.Bio != bio {
		t.Fatalf("profile was not applied: %+v", updated)
	}
	if len(updated.AssignedServiceIDs) != 0 {
		t.Fatal("an empty assignment list means the member can perform every service")
	}
	if len(updated.WeeklyHours) != 1 || updated.WeeklyHours[0].Weekday != 6 {
		t.Fatalf("the member's own schedule was not applied: %+v", updated.WeeklyHours)
	}
	if !f.events.has(audit.ActionStaffUpdated) {
		t.Fatalf("a staff edit must be audited, trail was %v", f.events.actions())
	}
}

func TestStaffUpdateRejectsAServiceFromAnotherBusiness(t *testing.T) {
	f := newStaffFixture(t)
	other := uuid.New()
	f.service.services.(*fakeServiceRepo).items[other] = &service.Service{
		ID: other, BusinessID: uuid.New(), Name: "Elsewhere", DurationMinutes: 30, Active: true,
	}
	_, err := f.service.UpdateStaff(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER",
		f.businessID, f.memberID, UpdateStaffInput{AssignedServiceIDs: []uuid.UUID{other}})
	if apperror.KindOf(err) != apperror.Validation {
		t.Fatalf("expected a service from another business to be refused, got %v", err)
	}
}

func TestStaffUpdateRejectsAnotherOwner(t *testing.T) {
	f := newStaffFixture(t)
	name := "Intruder"
	_, err := f.service.UpdateStaff(context.Background(), ownerActor(uuid.New()), "BUSINESS_OWNER",
		f.businessID, f.memberID, UpdateStaffInput{Name: &name})
	if apperror.KindOf(err) != apperror.Forbidden {
		t.Fatalf("expected another owner to be refused, got %v", err)
	}
}

// TestStaffFromAnotherBusinessReadsAsMissing keeps the console from confirming
// that an id it has no business knowing exists.
func TestStaffFromAnotherBusinessReadsAsMissing(t *testing.T) {
	f := newStaffFixture(t)
	stranger := uuid.New()
	f.staff.items[stranger] = &staff.StaffMember{ID: stranger, BusinessID: uuid.New(), Name: "Elsewhere", Active: true}

	_, err := f.service.ArchiveStaff(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, stranger)
	if apperror.KindOf(err) != apperror.NotFound {
		t.Fatalf("expected NOT_FOUND, got %v", err)
	}
}

// TestArchivingKeepsHistory is the point of archiving rather than deleting: the
// member's record and their bookings both survive.
func TestArchivingKeepsHistory(t *testing.T) {
	f := newStaffFixture(t)
	f.staff.upcoming = 3

	result, err := f.service.ArchiveStaff(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, f.memberID)
	if err != nil {
		t.Fatalf("archive: %v", err)
	}
	if result.Staff.Active {
		t.Fatal("an archived member must not be active")
	}
	if result.Staff.ArchivedAt == nil || !result.Staff.ArchivedAt.Equal(f.now) {
		t.Fatalf("expected archived_at from the injected clock, got %v", result.Staff.ArchivedAt)
	}
	if result.UpcomingBookings != 3 {
		t.Fatalf("expected the owner to be told about the 3 appointments still held, got %d", result.UpcomingBookings)
	}
	// Nothing was deleted: the record is still readable.
	if _, err := f.staff.FindByID(context.Background(), f.memberID); err != nil {
		t.Fatalf("the record must survive archiving: %v", err)
	}
	if !f.events.has(audit.ActionStaffArchived) {
		t.Fatalf("archiving must be audited, trail was %v", f.events.actions())
	}
}

func TestArchivedStaffIsHiddenFromThePublicListing(t *testing.T) {
	f := newStaffFixture(t)
	if _, err := f.service.ArchiveStaff(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, f.memberID); err != nil {
		t.Fatal(err)
	}
	active, err := f.service.ListStaff(context.Background(), f.businessID, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 0 {
		t.Fatalf("an archived member must not appear on the public page, got %+v", active)
	}
	all, err := f.service.ListStaff(context.Background(), f.businessID, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) != 1 {
		t.Fatalf("the owner must still see the archived member, got %d", len(all))
	}
}

// TestArchivedStaffProducesNoSlots is the other half of hiding them: an
// archived member must not keep taking bookings.
func TestArchivedStaffProducesNoSlots(t *testing.T) {
	loc := tehranLocation(t)
	now := time.Date(2026, 8, 3, 8, 0, 0, 0, loc)
	fixture := newBookingFixture(t, now, defaultSettings())

	before, err := fixture.service.availability.Slots(context.Background(),
		fixture.businessID, fixture.serviceID, nil, "2026-08-04")
	if err != nil {
		t.Fatal(err)
	}
	if len(before) == 0 {
		t.Fatal("fixture assumption broken: the active member should offer slots")
	}

	fixture.staff.items[fixture.staffID].Active = false
	after, err := fixture.service.availability.Slots(context.Background(),
		fixture.businessID, fixture.serviceID, nil, "2026-08-04")
	if err != nil {
		t.Fatal(err)
	}
	for _, slot := range after {
		if slot.StaffID != nil && *slot.StaffID == fixture.staffID {
			t.Fatal("an archived member must not appear in generated slots")
		}
	}
}

func TestRestoringAnArchivedStaffMember(t *testing.T) {
	f := newStaffFixture(t)
	if _, err := f.service.ArchiveStaff(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, f.memberID); err != nil {
		t.Fatal(err)
	}
	active := true
	restored, err := f.service.UpdateStaff(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER",
		f.businessID, f.memberID, UpdateStaffInput{Active: &active})
	if err != nil {
		t.Fatalf("restore: %v", err)
	}
	if !restored.Active || restored.ArchivedAt != nil {
		t.Fatalf("expected the member back on the roster, got %+v", restored)
	}
}

// TestDuplicateActiveStaffNameIsRefused is the guard the requirements ask for
// against a repeated default staff member.
func TestDuplicateActiveStaffNameIsRefused(t *testing.T) {
	f := newStaffFixture(t)
	_, err := f.service.CreateStaff(context.Background(), f.ownerID, "BUSINESS_OWNER", f.businessID, CreateStaffInput{
		Name: " sara ",
	})
	if apperror.CodeOf(err) != "STAFF_NAME_TAKEN" {
		t.Fatalf("expected STAFF_NAME_TAKEN, got %v", err)
	}

	// Once the first one is archived the name is free again.
	if _, err := f.service.ArchiveStaff(context.Background(), ownerActor(f.ownerID), "BUSINESS_OWNER", f.businessID, f.memberID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.CreateStaff(context.Background(), f.ownerID, "BUSINESS_OWNER", f.businessID, CreateStaffInput{
		Name: "Sara",
	}); err != nil {
		t.Fatalf("the name must be free once the first member is archived: %v", err)
	}
}
