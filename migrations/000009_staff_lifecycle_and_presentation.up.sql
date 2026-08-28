-- Staff archiving, service ordering, structured branding, and the customer
-- cancellation deadline.

-- 1. Archiving a staff member keeps their history. A hard delete would take
--    every past booking with it, so the API only ever flips active and stamps
--    archived_at.
ALTER TABLE staff_members ADD COLUMN archived_at TIMESTAMPTZ;

UPDATE staff_members SET archived_at = updated_at WHERE NOT active AND deleted_at IS NULL;

-- Two active members of one business must not share a name: that is what an
-- accidentally repeated "default staff" looks like.
CREATE UNIQUE INDEX staff_members_active_name_unique_idx
    ON staff_members (business_id, lower(btrim(name)))
    WHERE deleted_at IS NULL AND active;

-- 2. Services carry an explicit order so the owner decides what the public page
--    lists first.
ALTER TABLE services ADD COLUMN sort_order INTEGER NOT NULL DEFAULT 0;

-- Existing services keep their current alphabetical order as a starting point.
WITH ordered AS (
    SELECT id, row_number() OVER (PARTITION BY business_id ORDER BY lower(name)) AS position
    FROM services
    WHERE deleted_at IS NULL
)
UPDATE services s SET sort_order = ordered.position
FROM ordered WHERE ordered.id = s.id;

CREATE INDEX idx_services_business_order ON services (business_id, sort_order) WHERE deleted_at IS NULL;

-- 3. Branding and social links become one structured document instead of a
--    scatter of loose columns.
ALTER TABLE businesses ADD COLUMN branding JSONB NOT NULL DEFAULT jsonb_build_object(
    'tagline', '',
    'about', '',
    'social_links', '[]'::jsonb
);

ALTER TABLE businesses ADD CONSTRAINT businesses_branding_shape_check CHECK (
    branding ? 'social_links'
    AND jsonb_typeof(branding->'social_links') = 'array'
);

-- 4. The customer cancellation deadline joins the rest of the booking policy.
--    Zero keeps the current behaviour: a customer may cancel at any time.
UPDATE businesses
SET booking_settings = booking_settings || jsonb_build_object('cancellation_deadline_hours', 0)
WHERE NOT (booking_settings ? 'cancellation_deadline_hours');
