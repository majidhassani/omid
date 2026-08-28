-- Database-level protection for every meaningful booking conflict.
--
-- The exclusion constraints added in 000001 and 000005 compare bare time
-- ranges, so on their own they miss two cases the product cares about:
--
--   1. the appointment gap, which is a per-business setting rather than part
--      of the stored range;
--   2. a staff-assigned booking overlapping an unassigned one, because the two
--      constraints have mutually exclusive WHERE clauses.
--
-- This trigger closes both. It reads the business's own gap, then rejects any
-- active booking that stands in the way, treating an unassigned booking as
-- occupying the business as a whole. The application takes a transaction
-- advisory lock on the business before it writes, which is what serializes two
-- concurrent requests; the trigger and the exclusion constraints remain as the
-- backstop that makes a missed lock a failed insert rather than a double
-- booking.

CREATE OR REPLACE FUNCTION bookings_reject_conflicts() RETURNS trigger AS $$
DECLARE
    gap_minutes int;
    conflicting uuid;
BEGIN
    IF NEW.deleted_at IS NOT NULL OR NEW.status NOT IN ('PENDING', 'CONFIRMED') THEN
        RETURN NEW;
    END IF;

    SELECT COALESCE((booking_settings->>'appointment_gap_minutes')::int, 0)
    INTO gap_minutes
    FROM businesses
    WHERE id = NEW.business_id;

    gap_minutes := COALESCE(gap_minutes, 0);

    SELECT existing.id INTO conflicting
    FROM bookings existing
    WHERE existing.business_id = NEW.business_id
      AND existing.id <> NEW.id
      AND existing.deleted_at IS NULL
      AND existing.status IN ('PENDING', 'CONFIRMED')
      AND existing.start_time < NEW.end_time + make_interval(mins => gap_minutes)
      AND existing.end_time > NEW.start_time - make_interval(mins => gap_minutes)
      AND (NEW.staff_id IS NULL OR existing.staff_id IS NULL OR existing.staff_id = NEW.staff_id)
    LIMIT 1;

    IF conflicting IS NOT NULL THEN
        RAISE EXCEPTION 'booking % conflicts with booking %', NEW.id, conflicting
            USING ERRCODE = 'exclusion_violation';
    END IF;

    RETURN NEW;
END;
$$ LANGUAGE plpgsql;

CREATE TRIGGER bookings_reject_conflicts_trg
    BEFORE INSERT OR UPDATE OF start_time, end_time, staff_id, status, deleted_at ON bookings
    FOR EACH ROW EXECUTE FUNCTION bookings_reject_conflicts();

-- Existing rows are left alone: the trigger only judges new and changed
-- bookings, so the migration cannot fail on historic data.

-- The conflict lookup runs on every booking write, so give it an index that
-- covers exactly the rows it considers.
CREATE INDEX IF NOT EXISTS idx_bookings_active_business_range
    ON bookings (business_id, start_time, end_time)
    WHERE deleted_at IS NULL AND status IN ('PENDING', 'CONFIRMED');
