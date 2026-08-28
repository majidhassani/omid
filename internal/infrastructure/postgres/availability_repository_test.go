package postgres

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/majid/omid-booking/internal/domain/booking"
	"github.com/majid/omid-booking/internal/domain/business"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/domain/service"
	"github.com/majid/omid-booking/internal/domain/user"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// testPool connects to the database named by TEST_DATABASE_URL. These tests
// exercise the real schema, so they are skipped when no database is available.
func testPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run postgres repository tests")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect test database: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}

// seedBusiness creates an owner and an active, published business.
func seedBusiness(t *testing.T, ctx context.Context, pool *pgxpool.Pool) *business.Business {
	t.Helper()
	owner, err := user.New("owner-"+uuid.NewString(), "$2a$10$testhash", "Owner", user.RoleBusinessOwner, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := NewUserRepository(pool).Create(ctx, owner); err != nil {
		t.Fatalf("create owner: %v", err)
	}
	b, err := business.New(owner.ID, "Test Business", "", "beauty", "Tehran", 35.7, 51.4, "09121234567", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b.Slug = "test-" + uuid.NewString()[:8]
	b.Status = business.StatusActive
	b.Published = true
	repo := NewBusinessRepository(pool)
	if err := repo.Create(ctx, b); err != nil {
		t.Fatalf("create business: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM businesses WHERE id=$1", b.ID)
		_, _ = pool.Exec(context.Background(), "DELETE FROM users WHERE id=$1", owner.ID)
	})
	return b
}

func TestAvailabilityRoundTrip(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewBusinessRepository(pool)
	b := seedBusiness(t, ctx, pool)

	loc, err := time.LoadLocation("Asia/Tehran")
	if err != nil {
		t.Fatal(err)
	}
	input := common.Availability{
		Timezone: "Asia/Tehran",
		WeeklyHours: []common.WeeklyHours{
			{Weekday: 6, Periods: []common.Period{{Open: "09:00", Close: "13:00"}, {Open: "15:00", Close: "20:00"}}},
			{Weekday: 5, Closed: true},
		},
		DateOverrides: []common.DateOverride{
			{Date: "2026-08-08", Mode: common.ModePeriods, Periods: []common.Period{{Open: "12:00", Close: "19:00"}}},
			{Date: "2026-08-09", Mode: common.ModeExplicitSlots, ExplicitSlots: []common.ExplicitSlot{
				{Start: "09:00"}, {Start: "10:00"}, {Start: "14:00"}, {Start: "15:00"},
			}},
			{Date: "2026-08-10", Closed: true},
		},
		BlockedTimes: []common.BlockedTime{{
			ID:        uuid.New(),
			StartTime: time.Date(2026, 8, 10, 14, 0, 0, 0, loc),
			EndTime:   time.Date(2026, 8, 10, 15, 30, 0, 0, loc),
			Reason:    "جلسه شخصی",
		}},
		BookingSettings: common.BookingSettings{
			MinNoticeMinutes: 60, BookingHorizonDays: 60, AppointmentGapMinutes: 30,
			OnlineBookingHours: common.OnlineBookingHours{Enabled: true, Open: "07:00", Close: "23:00"},
		},
	}
	normalized, err := input.Normalize()
	if err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if err := repo.ReplaceAvailability(ctx, b.ID, *normalized); err != nil {
		t.Fatalf("replace availability: %v", err)
	}

	stored, err := repo.LoadAvailability(ctx, b.ID, nil, nil)
	if err != nil {
		t.Fatalf("load availability: %v", err)
	}
	if len(stored.WeeklyHours) != 2 || len(stored.WeeklyHours[1].Periods) != 2 {
		t.Fatalf("expected the multi period weekday to round trip, got %+v", stored.WeeklyHours)
	}
	if len(stored.DateOverrides) != 3 {
		t.Fatalf("expected three date overrides, got %d", len(stored.DateOverrides))
	}
	if stored.DateOverrides[1].Mode != common.ModeExplicitSlots || len(stored.DateOverrides[1].ExplicitSlots) != 4 {
		t.Fatalf("expected explicit slots to round trip, got %+v", stored.DateOverrides[1])
	}
	if !stored.DateOverrides[2].Closed {
		t.Fatalf("expected 2026-08-10 to be closed, got %+v", stored.DateOverrides[2])
	}
	if len(stored.BlockedTimes) != 1 || stored.BlockedTimes[0].Reason != "جلسه شخصی" {
		t.Fatalf("expected the blocked time to round trip, got %+v", stored.BlockedTimes)
	}
	if stored.BookingSettings.AppointmentGapMinutes != 30 || !stored.BookingSettings.OnlineBookingHours.Enabled {
		t.Fatalf("expected booking settings to round trip, got %+v", stored.BookingSettings)
	}

	// A range narrows the overrides that come back.
	from := time.Date(2026, 8, 9, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 8, 9, 0, 0, 0, 0, time.UTC)
	ranged, err := repo.LoadAvailability(ctx, b.ID, &from, &to)
	if err != nil {
		t.Fatal(err)
	}
	if len(ranged.DateOverrides) != 1 || ranged.DateOverrides[0].Date != "2026-08-09" {
		t.Fatalf("expected only the requested date, got %+v", ranged.DateOverrides)
	}
}

func TestAvailabilityDateIsUniqueAndReplaceable(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewBusinessRepository(pool)
	b := seedBusiness(t, ctx, pool)

	first, err := common.NormalizeDateOverride(common.DateOverride{
		Date: "2026-08-09", Mode: common.ModeExplicitSlots,
		ExplicitSlots: []common.ExplicitSlot{{Start: "09:00"}, {Start: "10:00"}},
	}, "date_override")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertDateOverride(ctx, b.ID, *first); err != nil {
		t.Fatalf("upsert: %v", err)
	}
	// Writing the same date again replaces it rather than conflicting.
	second, err := common.NormalizeDateOverride(common.DateOverride{
		Date: "2026-08-09", Mode: common.ModeExplicitSlots,
		ExplicitSlots: []common.ExplicitSlot{{Start: "16:00"}},
	}, "date_override")
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.UpsertDateOverride(ctx, b.ID, *second); err != nil {
		t.Fatalf("second upsert: %v", err)
	}

	stored, err := repo.LoadAvailability(ctx, b.ID, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(stored.DateOverrides) != 1 || len(stored.DateOverrides[0].ExplicitSlots) != 1 {
		t.Fatalf("expected the date to be replaced, got %+v", stored.DateOverrides)
	}
	if stored.DateOverrides[0].ExplicitSlots[0].Start != "16:00" {
		t.Fatalf("expected the new slot list, got %+v", stored.DateOverrides[0].ExplicitSlots)
	}

	removed, err := repo.DeleteDateOverride(ctx, b.ID, "2026-08-09")
	if err != nil || !removed {
		t.Fatalf("expected the exception to be removed: removed=%v err=%v", removed, err)
	}
	removed, err = repo.DeleteDateOverride(ctx, b.ID, "2026-08-09")
	if err != nil || removed {
		t.Fatalf("expected the second delete to report nothing removed: removed=%v err=%v", removed, err)
	}
}

func TestThemeColorsAndPublishRoundTrip(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewBusinessRepository(pool)
	b := seedBusiness(t, ctx, pool)

	loaded, err := repo.FindByID(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.ThemeColors != business.DefaultThemeColors() {
		t.Fatalf("expected the default colours, got %+v", loaded.ThemeColors)
	}
	if loaded.Logo != nil {
		t.Fatalf("expected a null logo, got %+v", loaded.Logo)
	}

	loaded.ThemeColors = business.ThemeColors{Primary: "#112233", Secondary: "#445566", Accent: "#778899"}
	if err := repo.Update(ctx, loaded); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := repo.SetPublished(ctx, b.ID, false); err != nil {
		t.Fatalf("unpublish: %v", err)
	}
	again, err := repo.FindByID(ctx, b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if again.ThemeColors.Primary != "#112233" {
		t.Fatalf("expected the colours to persist, got %+v", again.ThemeColors)
	}
	if again.Published || again.PublishedAt != nil {
		t.Fatalf("expected the business to be unpublished, got published=%v at=%v", again.Published, again.PublishedAt)
	}
}

func TestSlugUniquenessIsCaseInsensitive(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	repo := NewBusinessRepository(pool)
	b := seedBusiness(t, ctx, pool)

	exists, err := repo.SlugExists(ctx, strings.ToUpper(b.Slug), nil)
	if err != nil {
		t.Fatal(err)
	}
	if !exists {
		t.Fatal("expected the slug lookup to ignore case")
	}
	exists, err = repo.SlugExists(ctx, b.Slug, &b.ID)
	if err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("a business must not collide with its own slug")
	}

	// The database constraint is the final authority, and it reports a stable
	// code the frontend can branch on.
	duplicate, err := business.New(b.OwnerID, "Duplicate", "", "beauty", "Tehran", 35.7, 51.4, "09121234567", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	duplicate.Slug = strings.ToUpper(b.Slug)
	duplicate.Status = business.StatusActive
	err = repo.Create(ctx, duplicate)
	if apperror.CodeOf(err) != "SLUG_TAKEN" {
		t.Fatalf("expected SLUG_TAKEN from the unique index, got %v", err)
	}
}

// TestDatabaseRejectsDoubleBooking proves the guarantee comes from the schema
// rather than from an application check before the insert.
func TestDatabaseRejectsDoubleBooking(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	b := seedBusiness(t, ctx, pool)

	svc, err := service.New(b.ID, "Haircut", "", 60, 1000, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := NewServiceRepository(pool).Create(ctx, svc); err != nil {
		t.Fatalf("create service: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), "DELETE FROM services WHERE id=$1", svc.ID) })

	repo := NewBookingRepository(pool)
	start := time.Now().UTC().Add(48 * time.Hour).Truncate(time.Hour)
	first, err := booking.NewGuest(b.ID, svc.ID, nil, start, 60, "Guest One", "+989121234567", "", "token-"+uuid.NewString(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, first, booking.Guard{}); err != nil {
		t.Fatalf("first booking: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(context.Background(), "DELETE FROM bookings WHERE business_id=$1", b.ID) })

	// The second booking overlaps the first, and the exclusion constraint on
	// the table refuses it.
	second, err := booking.NewGuest(b.ID, svc.ID, nil, start.Add(30*time.Minute), 60, "Guest Two", "+989121234568", "", "token-"+uuid.NewString(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, second, booking.Guard{}); apperror.CodeOf(err) != "SLOT_UNAVAILABLE" {
		t.Fatalf("expected SLOT_UNAVAILABLE from the database, got %v", err)
	}
}

// TestIdempotencyKeyIsUniquePerBusiness proves a replayed manual booking cannot
// create a second row even if two requests race past the lookup.
func TestIdempotencyKeyIsUniquePerBusiness(t *testing.T) {
	pool := testPool(t)
	ctx := context.Background()
	b := seedBusiness(t, ctx, pool)

	svc, err := service.New(b.ID, "Haircut", "", 60, 1000, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := NewServiceRepository(pool).Create(ctx, svc); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DELETE FROM bookings WHERE business_id=$1", b.ID)
		_, _ = pool.Exec(context.Background(), "DELETE FROM services WHERE id=$1", svc.ID)
	})

	repo := NewBookingRepository(pool)
	key := "manual-" + uuid.NewString()
	start := time.Now().UTC().Add(72 * time.Hour).Truncate(time.Hour)
	first, err := booking.NewManual(b.ID, svc.ID, nil, start, 60, "علی رضایی", "+989121234567", "رزرو تلفنی", key, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, first, booking.Guard{}); err != nil {
		t.Fatalf("first manual booking: %v", err)
	}
	found, err := repo.FindByIdempotencyKey(ctx, b.ID, key)
	if err != nil {
		t.Fatalf("lookup by idempotency key: %v", err)
	}
	if found.ID != first.ID {
		t.Fatalf("expected the original booking, got %s", found.ID)
	}

	// A different time with the same key still cannot create a second booking.
	second, err := booking.NewManual(b.ID, svc.ID, nil, start.Add(4*time.Hour), 60, "علی رضایی", "+989121234567", "", key, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.Create(ctx, second, booking.Guard{}); apperror.KindOf(err) != apperror.Conflict {
		t.Fatalf("expected the unique index to refuse a duplicate key, got %v", err)
	}
}
