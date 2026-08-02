ALTER TABLE businesses
    ADD COLUMN logo_url TEXT NOT NULL DEFAULT '',
    ADD COLUMN online_booking_hours JSONB NOT NULL DEFAULT '{"enabled":false,"open":"","close":""}'::jsonb;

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
