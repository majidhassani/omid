DROP TABLE IF EXISTS sms_messages;

DROP INDEX IF EXISTS idx_otp_challenges_ip_created;
ALTER TABLE otp_challenges DROP COLUMN IF EXISTS request_ip;

DROP TABLE IF EXISTS refresh_tokens;

ALTER TABLE bookings DROP CONSTRAINT IF EXISTS bookings_business_no_overlap;
DROP INDEX IF EXISTS bookings_idempotency_key_unique_idx;
ALTER TABLE bookings
    DROP COLUMN IF EXISTS idempotency_key,
    DROP COLUMN IF EXISTS source;

DROP TABLE IF EXISTS business_blocked_times;

CREATE TABLE business_availability_overrides (
    business_id UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    date DATE NOT NULL,
    open_time TEXT NOT NULL DEFAULT '',
    close_time TEXT NOT NULL DEFAULT '',
    closed BOOLEAN NOT NULL DEFAULT false,
    PRIMARY KEY (business_id, date),
    CHECK (
        closed
        OR (
            open_time ~ '^(0[0-9]|1[0-9]|2[0-3]):[0-5][0-9]$'
            AND close_time ~ '^(0[0-9]|1[0-9]|2[0-3]):[0-5][0-9]$'
            AND open_time < close_time
        )
    )
);

CREATE INDEX idx_business_availability_overrides_date
    ON business_availability_overrides (date);

INSERT INTO business_availability_overrides (business_id, date, open_time, close_time, closed)
SELECT
    business_id,
    date,
    CASE WHEN closed OR jsonb_array_length(periods) = 0 THEN '' ELSE periods->0->>'open' END,
    CASE WHEN closed OR jsonb_array_length(periods) = 0 THEN '' ELSE periods->-1->>'close' END,
    closed OR (mode = 'EXPLICIT_SLOTS') OR jsonb_array_length(periods) = 0
FROM business_date_overrides;

DROP TABLE IF EXISTS business_date_overrides;

ALTER TABLE businesses
    DROP COLUMN IF EXISTS published_at,
    DROP COLUMN IF EXISTS published;

ALTER TABLE businesses ADD COLUMN logo_url TEXT NOT NULL DEFAULT '';

UPDATE businesses b
SET logo_url = f.url
FROM uploaded_files f
WHERE f.id = b.logo_file_id;

ALTER TABLE businesses DROP COLUMN IF EXISTS logo_file_id;
DROP TABLE IF EXISTS uploaded_files;

ALTER TABLE businesses DROP CONSTRAINT IF EXISTS businesses_theme_colors_check;
ALTER TABLE businesses DROP COLUMN IF EXISTS theme_colors;

ALTER TABLE businesses ADD COLUMN online_booking_hours JSONB NOT NULL
    DEFAULT '{"enabled":false,"open":"","close":""}'::jsonb;

UPDATE businesses
SET online_booking_hours = COALESCE(booking_settings->'online_booking_hours', online_booking_hours);

ALTER TABLE businesses DROP COLUMN IF EXISTS booking_settings;

ALTER TABLE businesses ADD COLUMN working_hours JSONB NOT NULL DEFAULT '[]'::jsonb;

UPDATE businesses SET working_hours = COALESCE((
    SELECT jsonb_agg(
        jsonb_build_object(
            'weekday', wh.weekday,
            'open', COALESCE(wh.periods->0->>'open', ''),
            'close', COALESCE(wh.periods->-1->>'close', ''),
            'closed', COALESCE(wh.closed, false) OR jsonb_array_length(COALESCE(wh.periods, '[]'::jsonb)) = 0
        ) ORDER BY wh.weekday
    )
    FROM jsonb_to_recordset(businesses.weekly_hours)
        AS wh(weekday int, closed bool, periods jsonb)
), '[]'::jsonb);

ALTER TABLE businesses DROP COLUMN IF EXISTS weekly_hours;

UPDATE staff_members SET working_hours = COALESCE((
    SELECT jsonb_agg(
        jsonb_build_object(
            'weekday', wh.weekday,
            'open', COALESCE(wh.periods->0->>'open', ''),
            'close', COALESCE(wh.periods->-1->>'close', ''),
            'closed', COALESCE(wh.closed, false) OR jsonb_array_length(COALESCE(wh.periods, '[]'::jsonb)) = 0
        ) ORDER BY wh.weekday
    )
    FROM jsonb_to_recordset(staff_members.working_hours)
        AS wh(weekday int, closed bool, periods jsonb)
), '[]'::jsonb);
