DROP INDEX IF EXISTS idx_bookings_active_business_range;
DROP TRIGGER IF EXISTS bookings_reject_conflicts_trg ON bookings;
DROP FUNCTION IF EXISTS bookings_reject_conflicts();
