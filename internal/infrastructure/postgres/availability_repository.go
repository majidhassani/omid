package postgres

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/majid/omid-booking/internal/domain/common"
	"github.com/majid/omid-booking/internal/shared/apperror"
)

// LoadAvailability reads the whole schedule for a business. A nil from or to
// loads every stored date override and blocked time.
func (r *BusinessRepository) LoadAvailability(ctx context.Context, id uuid.UUID, from, to *time.Time) (*common.Availability, error) {
	availability := common.Availability{
		DateOverrides: []common.DateOverride{},
		BlockedTimes:  []common.BlockedTime{},
	}
	var weeklyHours, bookingSettings []byte
	err := r.db.QueryRow(ctx,
		"SELECT timezone, weekly_hours, booking_settings FROM businesses WHERE id=$1 AND deleted_at IS NULL", id).
		Scan(&availability.Timezone, &weeklyHours, &bookingSettings)
	if err != nil {
		return nil, mapErr(err, "business not found")
	}
	availability.WeeklyHours = decodeWeeklyHours(weeklyHours)
	availability.BookingSettings = decodeBookingSettings(bookingSettings)

	overrides, err := r.loadDateOverrides(ctx, id, from, to)
	if err != nil {
		return nil, err
	}
	availability.DateOverrides = overrides

	blocked, err := r.loadBlockedTimes(ctx, id, from, to)
	if err != nil {
		return nil, err
	}
	availability.BlockedTimes = blocked
	return &availability, nil
}

func (r *BusinessRepository) loadDateOverrides(ctx context.Context, id uuid.UUID, from, to *time.Time) ([]common.DateOverride, error) {
	query := `SELECT date::text, closed, mode, periods, explicit_slots
		FROM business_date_overrides WHERE business_id=$1`
	args := []any{id}
	if from != nil {
		args = append(args, from.Format(common.DateLayout))
		query += " AND date >= $2::date"
	}
	if to != nil {
		args = append(args, to.Format(common.DateLayout))
		query += " AND date <= $" + strconv.Itoa(len(args)) + "::date"
	}
	query += " ORDER BY date"
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err, "availability not found")
	}
	defer rows.Close()
	overrides := []common.DateOverride{}
	for rows.Next() {
		var override common.DateOverride
		var periods, explicitSlots []byte
		if err := rows.Scan(&override.Date, &override.Closed, &override.Mode, &periods, &explicitSlots); err != nil {
			return nil, mapErr(err, "availability not found")
		}
		override.Periods = []common.Period{}
		override.ExplicitSlots = []common.ExplicitSlot{}
		_ = json.Unmarshal(periods, &override.Periods)
		_ = json.Unmarshal(explicitSlots, &override.ExplicitSlots)
		overrides = append(overrides, override)
	}
	return overrides, mapErr(rows.Err(), "availability not found")
}

func (r *BusinessRepository) loadBlockedTimes(ctx context.Context, id uuid.UUID, from, to *time.Time) ([]common.BlockedTime, error) {
	query := "SELECT id, start_time, end_time, reason FROM business_blocked_times WHERE business_id=$1"
	args := []any{id}
	if to != nil {
		// A block that starts before the window still matters when it reaches
		// into it, so the range is compared against the whole block.
		args = append(args, to.AddDate(0, 0, 1))
		query += " AND start_time < $2"
	}
	if from != nil {
		args = append(args, *from)
		query += " AND end_time > $" + strconv.Itoa(len(args))
	}
	query += " ORDER BY start_time"
	rows, err := r.db.Query(ctx, query, args...)
	if err != nil {
		return nil, mapErr(err, "availability not found")
	}
	defer rows.Close()
	blocked := []common.BlockedTime{}
	for rows.Next() {
		var item common.BlockedTime
		if err := rows.Scan(&item.ID, &item.StartTime, &item.EndTime, &item.Reason); err != nil {
			return nil, mapErr(err, "availability not found")
		}
		blocked = append(blocked, item)
	}
	return blocked, mapErr(rows.Err(), "availability not found")
}

// ReplaceAvailability writes the entire schedule in one transaction. If any
// part fails nothing at all is stored.
func (r *BusinessRepository) ReplaceAvailability(ctx context.Context, id uuid.UUID, availability common.Availability) error {
	weekly, err := encodeWeeklyHours(availability.WeeklyHours)
	if err != nil {
		return apperror.Wrap(apperror.Invalid, "invalid weekly hours", err)
	}
	settings, err := encodeBookingSettings(availability.BookingSettings)
	if err != nil {
		return apperror.Wrap(apperror.Invalid, "invalid booking settings", err)
	}
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return mapErr(err, "business not found")
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx,
		"UPDATE businesses SET timezone=$2, weekly_hours=$3, booking_settings=$4, updated_at=now() WHERE id=$1 AND deleted_at IS NULL",
		id, availability.Timezone, weekly, settings)
	if err := execOne(tag, err, "business not found"); err != nil {
		return err
	}

	if _, err := tx.Exec(ctx, "DELETE FROM business_date_overrides WHERE business_id=$1", id); err != nil {
		return mapErr(err, "business not found")
	}
	for _, override := range availability.DateOverrides {
		if err := insertDateOverride(ctx, tx, id, override); err != nil {
			return err
		}
	}

	if _, err := tx.Exec(ctx, "DELETE FROM business_blocked_times WHERE business_id=$1", id); err != nil {
		return mapErr(err, "business not found")
	}
	for _, blocked := range availability.BlockedTimes {
		if _, err := tx.Exec(ctx,
			"INSERT INTO business_blocked_times (id, business_id, start_time, end_time, reason) VALUES ($1,$2,$3,$4,$5)",
			blocked.ID, id, blocked.StartTime, blocked.EndTime, blocked.Reason); err != nil {
			return mapErr(err, "business not found")
		}
	}
	return mapErr(tx.Commit(ctx), "business not found")
}

// UpsertDateOverride replaces the settings of one date, including its whole
// explicit slot list, so the frontend can manage single hours and save them.
func (r *BusinessRepository) UpsertDateOverride(ctx context.Context, id uuid.UUID, override common.DateOverride) error {
	tx, err := r.db.Begin(ctx)
	if err != nil {
		return mapErr(err, "business not found")
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var exists bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM businesses WHERE id=$1 AND deleted_at IS NULL)", id).Scan(&exists); err != nil {
		return mapErr(err, "business not found")
	}
	if !exists {
		return apperror.New(apperror.NotFound, "business not found")
	}
	if _, err := tx.Exec(ctx, "DELETE FROM business_date_overrides WHERE business_id=$1 AND date=$2::date", id, override.Date); err != nil {
		return mapErr(err, "business not found")
	}
	if err := insertDateOverride(ctx, tx, id, override); err != nil {
		return err
	}
	return mapErr(tx.Commit(ctx), "business not found")
}

// DeleteDateOverride drops the exception so the date follows the weekly
// schedule again.
func (r *BusinessRepository) DeleteDateOverride(ctx context.Context, id uuid.UUID, date string) (bool, error) {
	tag, err := r.db.Exec(ctx, "DELETE FROM business_date_overrides WHERE business_id=$1 AND date=$2::date", id, date)
	if err != nil {
		return false, mapErr(err, "availability not found")
	}
	return tag.RowsAffected() > 0, nil
}

func insertDateOverride(ctx context.Context, tx pgx.Tx, businessID uuid.UUID, override common.DateOverride) error {
	periods, err := json.Marshal(override.Periods)
	if err != nil {
		return apperror.Wrap(apperror.Invalid, "invalid periods", err)
	}
	explicitSlots, err := json.Marshal(override.ExplicitSlots)
	if err != nil {
		return apperror.Wrap(apperror.Invalid, "invalid explicit slots", err)
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO business_date_overrides (business_id, date, closed, mode, periods, explicit_slots, updated_at)
		VALUES ($1,$2::date,$3,$4,$5,$6,now())`,
		businessID, override.Date, override.Closed, override.Mode, periods, explicitSlots)
	return mapErr(err, "business not found")
}
