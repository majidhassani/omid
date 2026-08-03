-- Date-based availability, business branding, publishing, idempotent manual
-- bookings, refresh sessions, and the SMS outbox.

-- 1. Weekly hours gain multiple periods per day so breaks can be expressed.
ALTER TABLE businesses ADD COLUMN weekly_hours JSONB NOT NULL DEFAULT '[]'::jsonb;

UPDATE businesses SET weekly_hours = COALESCE((
    SELECT jsonb_agg(
        jsonb_build_object(
            'weekday', wh.weekday,
            'closed', COALESCE(wh.closed, false) OR wh.open IS NULL OR wh.close IS NULL,
            'periods', CASE
                WHEN COALESCE(wh.closed, false) OR wh.open IS NULL OR wh.close IS NULL
                THEN '[]'::jsonb
                ELSE jsonb_build_array(jsonb_build_object('open', wh.open, 'close', wh.close))
            END
        ) ORDER BY wh.weekday
    )
    FROM jsonb_to_recordset(businesses.working_hours)
        AS wh(weekday int, open text, close text, closed bool)
), '[]'::jsonb);

ALTER TABLE businesses DROP COLUMN working_hours;

UPDATE staff_members SET working_hours = COALESCE((
    SELECT jsonb_agg(
        jsonb_build_object(
            'weekday', wh.weekday,
            'closed', COALESCE(wh.closed, false) OR wh.open IS NULL OR wh.close IS NULL,
            'periods', CASE
                WHEN COALESCE(wh.closed, false) OR wh.open IS NULL OR wh.close IS NULL
                THEN '[]'::jsonb
                ELSE jsonb_build_array(jsonb_build_object('open', wh.open, 'close', wh.close))
            END
        ) ORDER BY wh.weekday
    )
    FROM jsonb_to_recordset(staff_members.working_hours)
        AS wh(weekday int, open text, close text, closed bool)
), '[]'::jsonb);

-- 2. Booking policy moves into one document that also carries the online
--    acceptance window.
ALTER TABLE businesses ADD COLUMN booking_settings JSONB NOT NULL DEFAULT jsonb_build_object(
    'min_notice_minutes', 0,
    'booking_horizon_days', 60,
    'appointment_gap_minutes', 0,
    'reminder_minutes_before', 0,
    'online_booking_hours', jsonb_build_object('enabled', false, 'open', '', 'close', '')
);

UPDATE businesses
SET booking_settings = jsonb_set(booking_settings, '{online_booking_hours}', online_booking_hours);

ALTER TABLE businesses DROP COLUMN online_booking_hours;

-- 3. Public pages render with the three colours the owner picked.
ALTER TABLE businesses ADD COLUMN theme_colors JSONB NOT NULL
    DEFAULT '{"primary":"#2563EB","secondary":"#0F172A","accent":"#F59E0B"}'::jsonb;

ALTER TABLE businesses ADD CONSTRAINT businesses_theme_colors_check CHECK (
    theme_colors ? 'primary'
    AND theme_colors ? 'secondary'
    AND theme_colors ? 'accent'
    AND theme_colors->>'primary' ~ '^#[0-9A-F]{6}$'
    AND theme_colors->>'secondary' ~ '^#[0-9A-F]{6}$'
    AND theme_colors->>'accent' ~ '^#[0-9A-F]{6}$'
);

-- 4. Uploads become addressable records so a logo can be referenced by id.
CREATE TABLE uploaded_files (
    id UUID PRIMARY KEY,
    owner_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    storage_name TEXT NOT NULL,
    url TEXT NOT NULL,
    mime_type TEXT NOT NULL,
    width INTEGER,
    height INTEGER,
    size_bytes BIGINT NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_uploaded_files_owner ON uploaded_files (owner_id, created_at DESC);

ALTER TABLE businesses ADD COLUMN logo_file_id UUID REFERENCES uploaded_files(id) ON DELETE SET NULL;

WITH migrated AS (
    INSERT INTO uploaded_files (id, owner_id, storage_name, url, mime_type, size_bytes)
    SELECT
        gen_random_uuid(),
        b.owner_id,
        regexp_replace(b.logo_url, '^.*/', ''),
        b.logo_url,
        CASE
            WHEN b.logo_url ILIKE '%.png' THEN 'image/png'
            WHEN b.logo_url ILIKE '%.webp' THEN 'image/webp'
            ELSE 'image/jpeg'
        END,
        0
    FROM businesses b
    WHERE b.logo_url <> ''
    RETURNING id, owner_id, url
)
UPDATE businesses b
SET logo_file_id = migrated.id
FROM migrated
WHERE migrated.url = b.logo_url AND migrated.owner_id = b.owner_id;

ALTER TABLE businesses DROP COLUMN logo_url;

-- 5. Owner-controlled publishing is independent of admin review.
ALTER TABLE businesses
    ADD COLUMN published BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN published_at TIMESTAMPTZ;

UPDATE businesses SET published = true, published_at = now() WHERE status = 'ACTIVE';

-- 6. Date overrides replace the single-interval exception table.
CREATE TABLE business_date_overrides (
    business_id UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    date DATE NOT NULL,
    closed BOOLEAN NOT NULL DEFAULT false,
    mode TEXT NOT NULL DEFAULT 'PERIODS' CHECK (mode IN ('PERIODS', 'EXPLICIT_SLOTS')),
    periods JSONB NOT NULL DEFAULT '[]'::jsonb,
    explicit_slots JSONB NOT NULL DEFAULT '[]'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (business_id, date),
    CONSTRAINT business_date_overrides_single_source CHECK (
        CASE WHEN mode = 'PERIODS'
            THEN jsonb_array_length(explicit_slots) = 0
            ELSE jsonb_array_length(periods) = 0
        END
    ),
    CONSTRAINT business_date_overrides_open_day_has_slots CHECK (
        closed
        OR (mode = 'PERIODS' AND jsonb_array_length(periods) > 0)
        OR (mode = 'EXPLICIT_SLOTS' AND jsonb_array_length(explicit_slots) > 0)
    )
);

CREATE INDEX idx_business_date_overrides_date ON business_date_overrides (date);

INSERT INTO business_date_overrides (business_id, date, closed, mode, periods, explicit_slots)
SELECT
    business_id,
    date,
    closed,
    'PERIODS',
    CASE
        WHEN closed THEN '[]'::jsonb
        ELSE jsonb_build_array(jsonb_build_object('open', open_time, 'close', close_time))
    END,
    '[]'::jsonb
FROM business_availability_overrides;

DROP TABLE business_availability_overrides;

-- 7. Temporary closures that do not change the recurring schedule.
CREATE TABLE business_blocked_times (
    id UUID PRIMARY KEY,
    business_id UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    start_time TIMESTAMPTZ NOT NULL,
    end_time TIMESTAMPTZ NOT NULL,
    reason TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (end_time > start_time)
);

CREATE INDEX idx_business_blocked_times_range
    ON business_blocked_times (business_id, start_time, end_time);

-- 8. Bookings record where they came from and stay unique per idempotency key.
--    A business without staff members is protected by its own overlap
--    constraint, mirroring the per-staff constraint added in 000001.
ALTER TABLE bookings
    ADD COLUMN source TEXT NOT NULL DEFAULT 'ONLINE' CHECK (source IN ('ONLINE', 'CUSTOMER', 'MANUAL')),
    ADD COLUMN idempotency_key TEXT;

UPDATE bookings SET source = 'CUSTOMER' WHERE customer_id IS NOT NULL;

CREATE UNIQUE INDEX bookings_idempotency_key_unique_idx
    ON bookings (business_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL AND deleted_at IS NULL;

ALTER TABLE bookings ADD CONSTRAINT bookings_business_no_overlap
    EXCLUDE USING gist (
        business_id WITH =,
        tstzrange(start_time, end_time, '[)') WITH &&
    )
    WHERE (staff_id IS NULL AND deleted_at IS NULL AND status IN ('PENDING', 'CONFIRMED'));

-- 9. Refresh sessions that can be rotated and revoked.
CREATE TABLE refresh_tokens (
    id UUID PRIMARY KEY,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    token_hash TEXT NOT NULL UNIQUE,
    expires_at TIMESTAMPTZ NOT NULL,
    revoked_at TIMESTAMPTZ,
    replaced_by UUID REFERENCES refresh_tokens(id) ON DELETE SET NULL,
    user_agent TEXT NOT NULL DEFAULT '',
    client_ip TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_refresh_tokens_active ON refresh_tokens (user_id) WHERE revoked_at IS NULL;

-- 10. OTP requests are rate limited by address as well as by phone.
ALTER TABLE otp_challenges ADD COLUMN request_ip TEXT NOT NULL DEFAULT '';

CREATE INDEX idx_otp_challenges_ip_created ON otp_challenges (request_ip, created_at DESC);

-- 11. Outbound SMS is queued so provider failures never touch a booking.
CREATE TABLE sms_messages (
    id UUID PRIMARY KEY,
    recipient_phone TEXT NOT NULL,
    template TEXT NOT NULL,
    body TEXT NOT NULL,
    status TEXT NOT NULL DEFAULT 'PENDING' CHECK (status IN ('PENDING', 'SENT', 'FAILED', 'CANCELLED')),
    attempts INTEGER NOT NULL DEFAULT 0,
    max_attempts INTEGER NOT NULL DEFAULT 5,
    scheduled_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    sent_at TIMESTAMPTZ,
    last_error TEXT NOT NULL DEFAULT '',
    provider TEXT NOT NULL DEFAULT '',
    provider_message_id TEXT NOT NULL DEFAULT '',
    business_id UUID REFERENCES businesses(id) ON DELETE SET NULL,
    booking_id UUID REFERENCES bookings(id) ON DELETE SET NULL,
    dedupe_key TEXT,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_sms_messages_dispatch ON sms_messages (scheduled_at) WHERE status = 'PENDING';
CREATE INDEX idx_sms_messages_booking ON sms_messages (booking_id);
CREATE UNIQUE INDEX sms_messages_dedupe_unique_idx ON sms_messages (dedupe_key) WHERE dedupe_key IS NOT NULL;
