UPDATE businesses SET booking_settings = booking_settings - 'cancellation_deadline_hours';

ALTER TABLE businesses DROP CONSTRAINT IF EXISTS businesses_branding_shape_check;
ALTER TABLE businesses DROP COLUMN IF EXISTS branding;

DROP INDEX IF EXISTS idx_services_business_order;
ALTER TABLE services DROP COLUMN IF EXISTS sort_order;

DROP INDEX IF EXISTS staff_members_active_name_unique_idx;
ALTER TABLE staff_members DROP COLUMN IF EXISTS archived_at;
