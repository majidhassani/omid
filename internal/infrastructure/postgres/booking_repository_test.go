package postgres

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/staff"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// bookingFixture is a business with one service, one staff member, and the
// appointment gap the test wants, all stored in the real schema.
type bookingFixture struct {
	business *business.Business
	service  *service.Service
	staff    *staff.StaffMember
	repo     *BookingRepository
	start    time.Time
}

func newBookingFixture(t *testing.T, ctx context.Context, pool *pgxpool.Pool, gapMinutes int) *bookingFixture {
	t.Helper()
	b := seedBusiness(t, ctx, pool)

	if gapMinutes > 0 {
		if _, err := pool.Exec(ctx, `
			UPDATE businesses
			SET booking_settings = jsonb_set(booking_settings, '{appointment_gap_minutes}', to_jsonb($2::int))
			WHERE id = $1`, b.ID, gapMinutes); err != nil {
			t.Fatalf("set appointment gap: %v", err)
		}
	}

	svc, err := service.New(b.ID, "Haircut", "", 60, 1000, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := NewServiceRepository(pool).Create(ctx, svc); err != nil {
		t.Fatalf("create service: %v", err)
	}
	member, err := staff.New(b.ID, nil, "Sara", "", []uuid.UUID{svc.ID}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := NewStaffRepository(pool).Create(ctx, member); err != nil {
		t.Fatalf("create staff: %v", err)
	}
	t.Cleanup(func() {
		cleanup := context.Background()
		_, _ = pool.Exec(cleanup, "DELETE FROM bookings WHERE business_id=$1", b.ID)
		_, _ = pool.Exec(cleanup, "DELETE FROM staff_services WHERE staff_id=$1", member.ID)
		_, _ = pool.Exec(cleanup, "DELETE FROM staff_members WHERE id=$1", member.ID)
		_, _ = pool.Exec(cleanup, "DELETE FROM services WHERE id=$1", svc.ID)
	})

	return &bookingFixture{
		business: b,
		service:  svc,
		staff:    member,
		repo:     NewBookingRepository(pool),
		start:    time.Now().UTC().Add(96 * time.Hour).Truncate(time.Hour),
	}
}

func (f *bookingFixture) guest(t *testing.T, staffID *uuid.UUID, start time.Time) *booking.Booking {
	t.Helper()
	bk, err := booking.NewGuest(f.business.ID, f.service.ID, staffID, start, 60,
		"Guest", "+989121234567", "", "token-"+uuid.NewString(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return bk
}

// TestDatabaseRejectsBookingInsideAppointmentGap proves the gap is a database
// invariant rather than a check the application happens to run first. The two
// bookings below do not overlap at all; only the 30 minute gap separates them.
func TestDatabaseRejectsBookingInsideAppointmentGap(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	f := newBookingFixture(t, ctx, pool, 30)

	first := f.guest(t, &f.staff.ID, f.start)
	if err := f.repo.Create(ctx, first, booking.Guard{GapMinutes: 30}); err != nil {
		t.Fatalf("first booking: %v", err)
	}

	// Starts 15 minutes after the first one ends, inside the gap.
	tooSoon := f.guest(t, &f.staff.ID, f.start.Add(75*time.Minute))
	if err := f.repo.Create(ctx, tooSoon, booking.Guard{GapMinutes: 30}); apperror.CodeOf(err) != "SLOT_UNAVAILABLE" {
		t.Fatalf("expected SLOT_UNAVAILABLE inside the appointment gap, got %v", err)
	}

	// Exactly one gap later is allowed.
	fits := f.guest(t, &f.staff.ID, f.start.Add(90*time.Minute))
	if err := f.repo.Create(ctx, fits, booking.Guard{GapMinutes: 30}); err != nil {
		t.Fatalf("a booking one full gap later must be accepted: %v", err)
	}
}

// TestDatabaseRejectsUnassignedBookingAgainstStaffBooking covers the case the
// two exclusion constraints cannot see on their own: one of them only compares
// staff-assigned rows, the other only unassigned ones.
func TestDatabaseRejectsUnassignedBookingAgainstStaffBooking(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	f := newBookingFixture(t, ctx, pool, 0)

	assigned := f.guest(t, &f.staff.ID, f.start)
	if err := f.repo.Create(ctx, assigned, booking.Guard{}); err != nil {
		t.Fatalf("staff booking: %v", err)
	}

	unassigned := f.guest(t, nil, f.start.Add(30*time.Minute))
	if err := f.repo.Create(ctx, unassigned, booking.Guard{}); apperror.CodeOf(err) != "SLOT_UNAVAILABLE" {
		t.Fatalf("an unassigned booking occupies the whole business; expected SLOT_UNAVAILABLE, got %v", err)
	}
}

// TestDatabaseRejectsStaffBookingAgainstUnassignedBooking is the same rule read
// from the other side: a booking nobody is assigned to blocks every member.
func TestDatabaseRejectsStaffBookingAgainstUnassignedBooking(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	f := newBookingFixture(t, ctx, pool, 0)

	unassigned := f.guest(t, nil, f.start)
	if err := f.repo.Create(ctx, unassigned, booking.Guard{}); err != nil {
		t.Fatalf("unassigned booking: %v", err)
	}

	assigned := f.guest(t, &f.staff.ID, f.start.Add(30*time.Minute))
	if err := f.repo.Create(ctx, assigned, booking.Guard{}); apperror.CodeOf(err) != "SLOT_UNAVAILABLE" {
		t.Fatalf("expected SLOT_UNAVAILABLE, got %v", err)
	}
}

// TestConcurrentInsertsLeaveOneWinner runs the real race against the real
// database. Every request passes its own pre-check, so only the advisory lock,
// the trigger, and the exclusion constraints decide the outcome.
func TestConcurrentInsertsLeaveOneWinner(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	f := newBookingFixture(t, ctx, pool, 0)

	const attempts = 10
	var wg sync.WaitGroup
	results := make([]error, attempts)
	ready := make(chan struct{})
	for index := 0; index < attempts; index++ {
		wg.Add(1)
		go func(slot int) {
			defer wg.Done()
			bk := f.guest(t, &f.staff.ID, f.start)
			<-ready
			results[slot] = f.repo.Create(context.Background(), bk, booking.Guard{})
		}(index)
	}
	close(ready)
	wg.Wait()

	won := 0
	for _, err := range results {
		if err == nil {
			won++
			continue
		}
		if apperror.CodeOf(err) != "SLOT_UNAVAILABLE" {
			t.Fatalf("a losing request must report SLOT_UNAVAILABLE, got %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("expected exactly one booking to win the slot, got %d", won)
	}
}

// TestConcurrentInsertsRespectTheAppointmentGap proves the gap survives the
// race too: the second start is legal on its own but sits inside the gap of the
// first, so only one of the two can be stored.
func TestConcurrentInsertsRespectTheAppointmentGap(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	f := newBookingFixture(t, ctx, pool, 30)

	starts := []time.Time{f.start, f.start.Add(75 * time.Minute)}
	var wg sync.WaitGroup
	results := make([]error, len(starts))
	ready := make(chan struct{})
	for index, start := range starts {
		wg.Add(1)
		go func(slot int, at time.Time) {
			defer wg.Done()
			bk := f.guest(t, &f.staff.ID, at)
			<-ready
			results[slot] = f.repo.Create(context.Background(), bk, booking.Guard{GapMinutes: 30})
		}(index, start)
	}
	close(ready)
	wg.Wait()

	won := 0
	for _, err := range results {
		if err == nil {
			won++
			continue
		}
		if apperror.CodeOf(err) != "SLOT_UNAVAILABLE" {
			t.Fatalf("expected SLOT_UNAVAILABLE, got %v", err)
		}
	}
	if won != 1 {
		t.Fatalf("the appointment gap must hold under concurrency; %d bookings were stored", won)
	}
}
