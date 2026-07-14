DROP TABLE IF EXISTS notifications;

ALTER TABLE bookings DROP CONSTRAINT IF EXISTS bookings_status_check;
UPDATE bookings SET status = 'CANCELLED' WHERE status IN ('CANCELLED_BY_CUSTOMER', 'CANCELLED_BY_BUSINESS');
ALTER TABLE bookings ADD CONSTRAINT bookings_status_check CHECK (
    status IN ('PENDING', 'CONFIRMED', 'CANCELLED', 'COMPLETED', 'NO_SHOW')
);
DELETE FROM bookings WHERE customer_id IS NULL;
DROP INDEX IF EXISTS bookings_tracking_token_unique_idx;
ALTER TABLE bookings
    DROP COLUMN IF EXISTS tracking_token,
    DROP COLUMN IF EXISTS customer_phone,
    DROP COLUMN IF EXISTS customer_name;
ALTER TABLE bookings ALTER COLUMN customer_id SET NOT NULL;

ALTER TABLE services RENAME COLUMN price_rials TO price_cents;

DROP INDEX IF EXISTS businesses_slug_unique_idx;
ALTER TABLE businesses
    DROP COLUMN IF EXISTS timezone,
    DROP COLUMN IF EXISTS slug;

DROP TABLE IF EXISTS otp_challenges;
DROP INDEX IF EXISTS users_phone_unique_idx;
ALTER TABLE users
    DROP COLUMN IF EXISTS phone_verified_at,
    DROP COLUMN IF EXISTS phone;
