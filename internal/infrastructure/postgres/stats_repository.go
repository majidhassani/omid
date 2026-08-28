package postgres

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/majid/omid-booking/internal/domain/stats"
)

type StatsRepository struct{ db *pgxpool.Pool }

func NewStatsRepository(db *pgxpool.Pool) *StatsRepository { return &StatsRepository{db: db} }

// bookingCountColumns is the one status breakdown both dashboards need. It is
// written once so the owner and platform views can never drift apart.
const bookingCountColumns = `
	count(*),
	count(*) FILTER (WHERE bk.status = 'PENDING'),
	count(*) FILTER (WHERE bk.status = 'CONFIRMED'),
	count(*) FILTER (WHERE bk.status = 'COMPLETED'),
	count(*) FILTER (WHERE bk.status = 'CANCELLED_BY_CUSTOMER'),
	count(*) FILTER (WHERE bk.status = 'CANCELLED_BY_BUSINESS'),
	count(*) FILTER (WHERE bk.status = 'NO_SHOW'),
	count(*) FILTER (WHERE bk.status IN ('PENDING', 'CONFIRMED') AND bk.start_time > $3)`

// BusinessSummary aggregates one business over one range in a handful of
// queries rather than by paging rows into memory.
func (r *StatsRepository) BusinessSummary(ctx context.Context, businessID uuid.UUID, from, to, now time.Time) (*stats.BusinessSummary, error) {
	summary := &stats.BusinessSummary{From: from, To: to, TopServices: []stats.ServiceCount{}}

	if err := r.db.QueryRow(ctx, `
		SELECT `+bookingCountColumns+`,
			COALESCE(sum(s.price_rials) FILTER (WHERE bk.status = 'COMPLETED'), 0)
		FROM bookings bk
		JOIN services s ON s.id = bk.service_id
		WHERE bk.business_id = $4 AND bk.deleted_at IS NULL
		AND bk.start_time >= $1 AND bk.start_time < $2`,
		from, to, now, businessID).Scan(
		&summary.Bookings.Total, &summary.Bookings.Pending, &summary.Bookings.Confirmed,
		&summary.Bookings.Completed, &summary.Bookings.CancelledByCustomer,
		&summary.Bookings.CancelledByBusiness, &summary.Bookings.NoShow,
		&summary.Bookings.Upcoming, &summary.RevenueRials); err != nil {
		return nil, mapErr(err, "business not found")
	}

	rows, err := r.db.Query(ctx, `
		SELECT s.id, s.name, count(*) AS bookings
		FROM bookings bk
		JOIN services s ON s.id = bk.service_id
		WHERE bk.business_id = $3 AND bk.deleted_at IS NULL
		AND bk.start_time >= $1 AND bk.start_time < $2
		GROUP BY s.id, s.name
		ORDER BY bookings DESC, s.name
		LIMIT 5`, from, to, businessID)
	if err != nil {
		return nil, mapErr(err, "business not found")
	}
	defer rows.Close()
	for rows.Next() {
		var item stats.ServiceCount
		if err := rows.Scan(&item.ServiceID, &item.Name, &item.Count); err != nil {
			return nil, mapErr(err, "business not found")
		}
		summary.TopServices = append(summary.TopServices, item)
	}
	if err := rows.Err(); err != nil {
		return nil, mapErr(err, "business not found")
	}

	if err := r.db.QueryRow(ctx, `
		SELECT
			b.average_rating,
			b.review_count,
			(SELECT count(*) FROM staff_members sm
				WHERE sm.business_id = b.id AND sm.deleted_at IS NULL AND sm.active),
			(SELECT count(*) FROM services s
				WHERE s.business_id = b.id AND s.deleted_at IS NULL AND s.active)
		FROM businesses b WHERE b.id = $1 AND b.deleted_at IS NULL`, businessID).Scan(
		&summary.AverageRating, &summary.ReviewCount, &summary.ActiveStaff, &summary.ActiveServices); err != nil {
		return nil, mapErr(err, "business not found")
	}
	return summary, nil
}

// PlatformSummary aggregates every business for the superadmin dashboard.
func (r *StatsRepository) PlatformSummary(ctx context.Context, from, to, now time.Time) (*stats.PlatformSummary, error) {
	summary := &stats.PlatformSummary{From: from, To: to}

	if err := r.db.QueryRow(ctx, `
		SELECT
			count(*),
			count(*) FILTER (WHERE status = 'ACTIVE'),
			count(*) FILTER (WHERE status = 'PENDING'),
			count(*) FILTER (WHERE status = 'INACTIVE'),
			count(*) FILTER (WHERE published)
		FROM businesses WHERE deleted_at IS NULL`).Scan(
		&summary.Businesses.Total, &summary.Businesses.Active, &summary.Businesses.Pending,
		&summary.Businesses.Inactive, &summary.Businesses.Published); err != nil {
		return nil, mapErr(err, "statistics not available")
	}

	if err := r.db.QueryRow(ctx, `
		SELECT `+bookingCountColumns+`
		FROM bookings bk
		WHERE bk.deleted_at IS NULL AND bk.start_time >= $1 AND bk.start_time < $2`,
		from, to, now).Scan(
		&summary.Bookings.Total, &summary.Bookings.Pending, &summary.Bookings.Confirmed,
		&summary.Bookings.Completed, &summary.Bookings.CancelledByCustomer,
		&summary.Bookings.CancelledByBusiness, &summary.Bookings.NoShow,
		&summary.Bookings.Upcoming); err != nil {
		return nil, mapErr(err, "statistics not available")
	}

	if err := r.db.QueryRow(ctx, `
		SELECT
			count(*) FILTER (WHERE status = 'SUCCEEDED'),
			count(*) FILTER (WHERE status = 'FAILED'),
			COALESCE(sum(amount_rials) FILTER (WHERE status = 'SUCCEEDED'), 0)
		FROM payments WHERE created_at >= $1 AND created_at < $2`, from, to).Scan(
		&summary.Revenue.SucceededPayments, &summary.Revenue.FailedPayments,
		&summary.Revenue.GrossRials); err != nil {
		return nil, mapErr(err, "statistics not available")
	}

	if err := r.db.QueryRow(ctx, `
		SELECT count(DISTINCT business_id) FROM subscriptions
		WHERE status = 'ACTIVE' AND starts_at <= $1 AND ends_at > $1`, now).
		Scan(&summary.ActiveSubscriptions); err != nil {
		return nil, mapErr(err, "statistics not available")
	}

	if err := r.db.QueryRow(ctx, `
		SELECT
			count(*),
			count(*) FILTER (WHERE created_at >= $1 AND created_at < $2)
		FROM users WHERE deleted_at IS NULL`, from, to).
		Scan(&summary.Users, &summary.NewUsers); err != nil {
		return nil, mapErr(err, "statistics not available")
	}
	return summary, nil
}
