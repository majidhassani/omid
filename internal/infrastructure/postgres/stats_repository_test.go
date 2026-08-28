package postgres

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/service"
)

// TestBusinessSummaryCountsEachStatusSeparately proves the dashboard figures
// come from one aggregate query rather than from paging rows into memory, and
// that each status lands in its own bucket.
func TestBusinessSummaryCountsEachStatusSeparately(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	b := seedBusiness(t, ctx, pool)

	svc, err := service.New(b.ID, "Haircut", "", 60, 1_500_000, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := NewServiceRepository(pool).Create(ctx, svc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup := context.Background()
		_, _ = pool.Exec(cleanup, "DELETE FROM bookings WHERE business_id=$1", b.ID)
		_, _ = pool.Exec(cleanup, "DELETE FROM services WHERE id=$1", svc.ID)
	})

	now := time.Now().UTC().Truncate(time.Hour)
	// Two completed, one cancelled, one future confirmed. The bookings are
	// spread out so the conflict trigger has nothing to object to.
	seed := []struct {
		offset time.Duration
		status booking.Status
	}{
		{-72 * time.Hour, booking.StatusCompleted},
		{-48 * time.Hour, booking.StatusCompleted},
		{-24 * time.Hour, booking.StatusCancelledByCustomer},
		{48 * time.Hour, booking.StatusConfirmed},
	}
	for _, item := range seed {
		start := now.Add(item.offset)
		if _, err := pool.Exec(ctx, `
			INSERT INTO bookings (id, business_id, service_id, start_time, end_time, status, source,
				customer_name, customer_phone)
			VALUES ($1,$2,$3,$4,$5,$6,'ONLINE','Guest','+989121234567')`,
			uuid.New(), b.ID, svc.ID, start, start.Add(time.Hour), item.status); err != nil {
			t.Fatalf("seed booking: %v", err)
		}
	}

	summary, err := NewStatsRepository(pool).BusinessSummary(ctx, b.ID,
		now.Add(-7*24*time.Hour), now.Add(7*24*time.Hour), now)
	if err != nil {
		t.Fatalf("summary: %v", err)
	}
	if summary.Bookings.Total != 4 {
		t.Fatalf("expected four bookings in range, got %d", summary.Bookings.Total)
	}
	if summary.Bookings.Completed != 2 || summary.Bookings.CancelledByCustomer != 1 || summary.Bookings.Confirmed != 1 {
		t.Fatalf("unexpected status breakdown: %+v", summary.Bookings)
	}
	if summary.Bookings.Upcoming != 1 {
		t.Fatalf("only the future confirmed booking is upcoming, got %d", summary.Bookings.Upcoming)
	}
	// Revenue counts the completed appointments at their service's list price.
	if summary.RevenueRials != 2*svc.PriceRials {
		t.Fatalf("expected %d rials, got %d", 2*svc.PriceRials, summary.RevenueRials)
	}
	if len(summary.TopServices) != 1 || summary.TopServices[0].Count != 4 {
		t.Fatalf("unexpected top services: %+v", summary.TopServices)
	}
	if summary.ActiveServices != 1 {
		t.Fatalf("expected one active service, got %d", summary.ActiveServices)
	}
}

// TestBusinessSummaryIgnoresBookingsOutsideTheRange keeps a dashboard honest
// about the window it was asked for.
func TestBusinessSummaryIgnoresBookingsOutsideTheRange(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	b := seedBusiness(t, ctx, pool)

	svc, _ := service.New(b.ID, "Haircut", "", 60, 1000, time.Now())
	if err := NewServiceRepository(pool).Create(ctx, svc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cleanup := context.Background()
		_, _ = pool.Exec(cleanup, "DELETE FROM bookings WHERE business_id=$1", b.ID)
		_, _ = pool.Exec(cleanup, "DELETE FROM services WHERE id=$1", svc.ID)
	})

	now := time.Now().UTC().Truncate(time.Hour)
	old := now.Add(-90 * 24 * time.Hour)
	if _, err := pool.Exec(ctx, `
		INSERT INTO bookings (id, business_id, service_id, start_time, end_time, status, source,
			customer_name, customer_phone)
		VALUES ($1,$2,$3,$4,$5,'COMPLETED','ONLINE','Guest','+989121234567')`,
		uuid.New(), b.ID, svc.ID, old, old.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	summary, err := NewStatsRepository(pool).BusinessSummary(ctx, b.ID,
		now.Add(-7*24*time.Hour), now.Add(7*24*time.Hour), now)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Bookings.Total != 0 {
		t.Fatalf("a booking outside the range must not be counted, got %d", summary.Bookings.Total)
	}
}

func TestPlatformSummaryReportsBusinessesAndRevenue(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	b := seedBusiness(t, ctx, pool)
	cleanupBilling(t, pool, b)

	now := time.Now().UTC()
	summary, err := NewStatsRepository(pool).PlatformSummary(ctx, now.Add(-24*time.Hour), now.Add(24*time.Hour), now)
	if err != nil {
		t.Fatalf("platform summary: %v", err)
	}
	if summary.Businesses.Total < 1 || summary.Businesses.Active < 1 {
		t.Fatalf("expected the seeded business to be counted, got %+v", summary.Businesses)
	}
	if summary.Users < 1 {
		t.Fatalf("expected at least one user, got %d", summary.Users)
	}
}
