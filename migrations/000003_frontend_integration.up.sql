ALTER TABLE users
    ADD COLUMN phone TEXT,
    ADD COLUMN phone_verified_at TIMESTAMPTZ;

CREATE UNIQUE INDEX users_phone_unique_idx ON users (lower(phone))
    WHERE phone IS NOT NULL AND deleted_at IS NULL;

UPDATE users SET phone = '+989120000002', phone_verified_at = now()
WHERE id = '00000000-0000-0000-0000-000000000002';

CREATE TABLE otp_challenges (
    id UUID PRIMARY KEY,
    phone TEXT NOT NULL,
    purpose TEXT NOT NULL CHECK (purpose IN ('REGISTER', 'LOGIN')),
    code_hash TEXT NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    attempts INTEGER NOT NULL DEFAULT 0 CHECK (attempts >= 0),
    verified_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_otp_challenges_phone_created
    ON otp_challenges (phone, created_at DESC);

ALTER TABLE businesses
    ADD COLUMN slug TEXT,
    ADD COLUMN timezone TEXT NOT NULL DEFAULT 'Asia/Tehran';

UPDATE businesses
SET slug = CASE
    WHEN id = '10000000-0000-0000-0000-000000000001' THEN 'omid-barber-studio'
    ELSE 'business-' || left(id::text, 8)
END;

ALTER TABLE businesses ALTER COLUMN slug SET NOT NULL;
CREATE UNIQUE INDEX businesses_slug_unique_idx ON businesses (lower(slug))
    WHERE deleted_at IS NULL;

ALTER TABLE services RENAME COLUMN price_cents TO price_rials;

ALTER TABLE bookings ALTER COLUMN customer_id DROP NOT NULL;
ALTER TABLE bookings
    ADD COLUMN customer_name TEXT NOT NULL DEFAULT '',
    ADD COLUMN customer_phone TEXT NOT NULL DEFAULT '',
    ADD COLUMN tracking_token TEXT;

CREATE UNIQUE INDEX bookings_tracking_token_unique_idx ON bookings (tracking_token)
    WHERE tracking_token IS NOT NULL AND deleted_at IS NULL;

ALTER TABLE bookings DROP CONSTRAINT bookings_status_check;
UPDATE bookings SET status = 'CANCELLED_BY_CUSTOMER' WHERE status = 'CANCELLED';
ALTER TABLE bookings ADD CONSTRAINT bookings_status_check CHECK (
    status IN ('PENDING', 'CONFIRMED', 'COMPLETED', 'CANCELLED_BY_CUSTOMER', 'CANCELLED_BY_BUSINESS', 'NO_SHOW')
);

CREATE TABLE notifications (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    type TEXT NOT NULL,
    title TEXT NOT NULL,
    message TEXT NOT NULL,
    data JSONB NOT NULL DEFAULT '{}',
    read_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_notifications_user_created ON notifications (user_id, created_at DESC);
