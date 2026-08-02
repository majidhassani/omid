DROP TABLE IF EXISTS business_availability_overrides;

ALTER TABLE businesses
    DROP COLUMN IF EXISTS online_booking_hours,
    DROP COLUMN IF EXISTS logo_url;
