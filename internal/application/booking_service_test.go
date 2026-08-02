package application

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/shared/apperror"
	"github.com/majid/omid-booking/internal/shared/pagination"
)

func nextMondayAt(hour int) time.Time {
	now := time.Now().UTC()
	daysAhead := (int(time.Monday) - int(now.Weekday()) + 7) % 7
	if daysAhead == 0 {
		daysAhead = 7
	}
	d := now.AddDate(0, 0, daysAhead)
	return time.Date(d.Year(), d.Month(), d.Day(), hour, 0, 0, 0, time.UTC)
}

func TestBookingServiceRejectsStaffConflict(t *testing.T) {
	ctx := context.Background()
	businessID := uuid.New()
	serviceID := uuid.New()
	staffID := uuid.New()
	customerID := uuid.New()

	businesses := &fakeBusinessRepo{items: map[uuid.UUID]*business.Business{
		businessID: {ID: businessID, OwnerID: uuid.New(), Status: business.StatusActive},
	}}
	services := &fakeServiceRepo{items: map[uuid.UUID]*service.Service{
		serviceID: {ID: serviceID, BusinessID: businessID, DurationMinutes: 45, Active: true},
	}}
	staffRepo := &fakeStaffRepo{items: map[uuid.UUID]*staff.StaffMember{
		staffID: {ID: staffID, BusinessID: businessID, Active: true, AssignedServiceIDs: []uuid.UUID{serviceID}},
	}}
	bookings := &fakeBookingRepo{conflict: true}

	svc := NewBookingService(businesses, services, staffRepo, bookings)
	_, err := svc.CreateBooking(ctx, customerID, CreateBookingInput{
		BusinessID: businessID,
		ServiceID:  serviceID,
		StaffID:    &staffID,
		StartTime:  nextMondayAt(10),
	})
	if apperror.KindOf(err) != apperror.Conflict {
		t.Fatalf("expected conflict, got %v", err)
	}
	if bookings.created != nil {
		t.Fatal("booking should not be persisted when conflict exists")
	}
}

func TestBookingServiceCreatesBooking(t *testing.T) {
	ctx := context.Background()
	businessID := uuid.New()
	serviceID := uuid.New()
	staffID := uuid.New()
	customerID := uuid.New()

	bookings := &fakeBookingRepo{}
	svc := NewBookingService(
		&fakeBusinessRepo{items: map[uuid.UUID]*business.Business{businessID: {ID: businessID, Status: business.StatusActive}}},
		&fakeServiceRepo{items: map[uuid.UUID]*service.Service{serviceID: {ID: serviceID, BusinessID: businessID, DurationMinutes: 45, Active: true}}},
		&fakeStaffRepo{items: map[uuid.UUID]*staff.StaffMember{staffID: {ID: staffID, BusinessID: businessID, Active: true, AssignedServiceIDs: []uuid.UUID{serviceID}}}},
		bookings,
	)
	created, err := svc.CreateBooking(ctx, customerID, CreateBookingInput{
		BusinessID: businessID,
		ServiceID:  serviceID,
		StaffID:    &staffID,
		StartTime:  nextMondayAt(10),
	})
	if err != nil {
		t.Fatalf("create booking: %v", err)
	}
	if created.EndTime.Sub(created.StartTime) != 45*time.Minute {
		t.Fatalf("expected service duration to drive end time, got %s", created.EndTime.Sub(created.StartTime))
	}
	if bookings.created == nil {
		t.Fatal("expected booking to be persisted")
	}
}

func TestBookingServiceRejectsPastStartTime(t *testing.T) {
	ctx := context.Background()
	businessID := uuid.New()
	serviceID := uuid.New()
	customerID := uuid.New()

	bookings := &fakeBookingRepo{}
	svc := NewBookingService(
		&fakeBusinessRepo{items: map[uuid.UUID]*business.Business{businessID: {ID: businessID, Status: business.StatusActive}}},
		&fakeServiceRepo{items: map[uuid.UUID]*service.Service{serviceID: {ID: serviceID, BusinessID: businessID, DurationMinutes: 45, Active: true}}},
		&fakeStaffRepo{},
		bookings,
	)
	_, err := svc.CreateBooking(ctx, customerID, CreateBookingInput{
		BusinessID: businessID,
		ServiceID:  serviceID,
		StartTime:  time.Now().UTC().Add(-time.Hour),
	})
	if apperror.KindOf(err) != apperror.Invalid {
		t.Fatalf("expected invalid error for past booking, got %v", err)
	}
	if bookings.created != nil {
		t.Fatal("past booking should not be persisted")
	}
}

func TestBookingServiceRejectsOutsideWorkingHours(t *testing.T) {
	ctx := context.Background()
	businessID := uuid.New()
	serviceID := uuid.New()
	customerID := uuid.New()

	bookings := &fakeBookingRepo{}
	svc := NewBookingService(
		&fakeBusinessRepo{items: map[uuid.UUID]*business.Business{businessID: {ID: businessID, Status: business.StatusActive}}},
		&fakeServiceRepo{items: map[uuid.UUID]*service.Service{serviceID: {ID: serviceID, BusinessID: businessID, DurationMinutes: 45, Active: true}}},
		&fakeStaffRepo{},
		bookings,
	)
	_, err := svc.CreateBooking(ctx, customerID, CreateBookingInput{
		BusinessID: businessID,
		ServiceID:  serviceID,
		StartTime:  nextMondayAt(3),
	})
	if apperror.KindOf(err) != apperror.Invalid {
		t.Fatalf("expected invalid error for out-of-hours booking, got %v", err)
	}
	if bookings.created != nil {
		t.Fatal("out-of-hours booking should not be persisted")
	}
}

func TestGuestBookingNormalizesPhoneAndAutoAssignsStaff(t *testing.T) {
	ctx := context.Background()
	businessID, serviceID, staffID := uuid.New(), uuid.New(), uuid.New()
	bookings := &fakeBookingRepo{}
	svc := NewBookingService(
		&fakeBusinessRepo{items: map[uuid.UUID]*business.Business{businessID: {ID: businessID, Status: business.StatusActive, Timezone: "Asia/Tehran"}}},
		&fakeServiceRepo{items: map[uuid.UUID]*service.Service{serviceID: {ID: serviceID, BusinessID: businessID, DurationMinutes: 45, Active: true}}},
		&fakeStaffRepo{items: map[uuid.UUID]*staff.StaffMember{staffID: {ID: staffID, BusinessID: businessID, Active: true, AssignedServiceIDs: []uuid.UUID{serviceID}}}},
		bookings,
	)
	loc, err := time.LoadLocation("Asia/Tehran")
	if err != nil {
		t.Fatal(err)
	}
	start := nextMondayAt(10).In(loc)
	created, err := svc.CreateGuestBooking(ctx, CreateBookingInput{
		BusinessID: businessID, ServiceID: serviceID, StartTime: start,
		CustomerName: " مهمان تست ", CustomerPhone: "09121234567",
	})
	if err != nil {
		t.Fatalf("create guest booking: %v", err)
	}
	if created.CustomerID != nil {
		t.Fatal("guest booking must not have a customer account id")
	}
	if created.CustomerPhone != "+989121234567" {
		t.Fatalf("unexpected normalized phone: %s", created.CustomerPhone)
	}
	if created.StaffID == nil || *created.StaffID != staffID {
		t.Fatal("expected eligible staff to be auto-assigned")
	}
	if len(created.TrackingToken) < 32 {
		t.Fatal("expected a secure tracking token")
	}
}

func TestGuestBookingRejectsRequestOutsideOnlineBookingHours(t *testing.T) {
	businessID := uuid.New()
	svc := NewBookingService(
		&fakeBusinessRepo{items: map[uuid.UUID]*business.Business{
			businessID: {
				ID: businessID, Status: business.StatusActive, Timezone: "Asia/Tehran",
				OnlineBookingHours: common.OnlineBookingHours{Enabled: true, Open: "07:00", Close: "08:00"},
			},
		}},
		&fakeServiceRepo{}, &fakeStaffRepo{}, &fakeBookingRepo{},
	)
	svc.now = func() time.Time {
		return time.Date(2026, 8, 8, 9, 0, 0, 0, time.FixedZone("IRST", 3*60*60+30*60))
	}
	_, err := svc.CreateGuestBooking(context.Background(), CreateBookingInput{
		BusinessID: businessID, CustomerName: "Guest", CustomerPhone: "09121234567",
	})
	if apperror.CodeOf(err) != "ONLINE_BOOKING_CLOSED" {
		t.Fatalf("expected ONLINE_BOOKING_CLOSED, got %v", err)
	}
	if apperror.DetailsOf(err)["reopens_at"] != "2026-08-09T07:00:00+03:30" {
		t.Fatalf("unexpected reopens_at: %v", apperror.DetailsOf(err)["reopens_at"])
	}
}

type fakeBusinessRepo struct {
	items         map[uuid.UUID]*business.Business
	ratingUpdated bool
}

func (r *fakeBusinessRepo) Create(ctx context.Context, b *business.Business) error {
	r.items[b.ID] = b
	return nil
}

func (r *fakeBusinessRepo) Update(ctx context.Context, b *business.Business) error {
	r.items[b.ID] = b
	return nil
}

func (r *fakeBusinessRepo) FindByID(ctx context.Context, id uuid.UUID) (*business.Business, error) {
	b, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "business not found")
	}
	return b, nil
}

func (r *fakeBusinessRepo) FindBySlug(ctx context.Context, slug string) (*business.Business, error) {
	for _, item := range r.items {
		if item.Slug == slug && item.Status == business.StatusActive {
			return item, nil
		}
	}
	return nil, apperror.New(apperror.NotFound, "business not found")
}

func (r *fakeBusinessRepo) ListByOwner(ctx context.Context, ownerID uuid.UUID) ([]business.Business, error) {
	items := []business.Business{}
	for _, item := range r.items {
		if item.OwnerID == ownerID {
			items = append(items, *item)
		}
	}
	return items, nil
}

func (r *fakeBusinessRepo) Search(ctx context.Context, filter business.SearchFilter) ([]business.Business, int, error) {
	return nil, 0, nil
}

func (r *fakeBusinessRepo) ListAdmin(ctx context.Context, page pagination.Page) ([]business.Business, int, error) {
	return nil, 0, nil
}

func (r *fakeBusinessRepo) UpdateStatus(ctx context.Context, id uuid.UUID, status business.Status) error {
	return nil
}

func (r *fakeBusinessRepo) UpdateRatingSummary(ctx context.Context, id uuid.UUID) error {
	r.ratingUpdated = true
	return nil
}

type fakeServiceRepo struct {
	items map[uuid.UUID]*service.Service
}

func (r *fakeServiceRepo) Create(ctx context.Context, svc *service.Service) error { return nil }
func (r *fakeServiceRepo) Update(ctx context.Context, svc *service.Service) error { return nil }
func (r *fakeServiceRepo) FindByID(ctx context.Context, id uuid.UUID) (*service.Service, error) {
	svc, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "service not found")
	}
	return svc, nil
}
func (r *fakeServiceRepo) ListByBusiness(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]service.Service, error) {
	return nil, nil
}
func (r *fakeServiceRepo) SoftDelete(ctx context.Context, id uuid.UUID) error { return nil }

type fakeStaffRepo struct {
	items map[uuid.UUID]*staff.StaffMember
}

func (r *fakeStaffRepo) Create(ctx context.Context, member *staff.StaffMember) error { return nil }
func (r *fakeStaffRepo) Update(ctx context.Context, member *staff.StaffMember) error { return nil }
func (r *fakeStaffRepo) FindByID(ctx context.Context, id uuid.UUID) (*staff.StaffMember, error) {
	member, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "staff not found")
	}
	return member, nil
}
func (r *fakeStaffRepo) ListByBusiness(ctx context.Context, businessID uuid.UUID, activeOnly bool) ([]staff.StaffMember, error) {
	items := []staff.StaffMember{}
	for _, item := range r.items {
		if item.BusinessID == businessID && (!activeOnly || item.Active) {
			items = append(items, *item)
		}
	}
	return items, nil
}

type fakeBookingRepo struct {
	conflict bool
	created  *booking.Booking
	items    map[uuid.UUID]*booking.Booking
}

func (r *fakeBookingRepo) Create(ctx context.Context, bk *booking.Booking) error {
	r.created = bk
	return nil
}
func (r *fakeBookingRepo) FindByID(ctx context.Context, id uuid.UUID) (*booking.Booking, error) {
	bk, ok := r.items[id]
	if !ok {
		return nil, apperror.New(apperror.NotFound, "booking not found")
	}
	return bk, nil
}
func (r *fakeBookingRepo) UpdateStatus(ctx context.Context, id uuid.UUID, status booking.Status) error {
	return nil
}
func (r *fakeBookingRepo) HasStaffConflict(ctx context.Context, staffID uuid.UUID, start, end time.Time, excludeBookingID *uuid.UUID) (bool, error) {
	return r.conflict, nil
}
func (r *fakeBookingRepo) List(ctx context.Context, filter booking.ListFilter) ([]booking.Booking, int, error) {
	return nil, 0, nil
}
