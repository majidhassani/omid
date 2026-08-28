DROP INDEX IF EXISTS idx_sms_messages_status_created;
DROP INDEX IF EXISTS idx_sms_messages_provider_message;

UPDATE sms_messages SET status = 'SENT' WHERE status = 'DELIVERED';

ALTER TABLE sms_messages DROP CONSTRAINT IF EXISTS sms_messages_status_check;
ALTER TABLE sms_messages ADD CONSTRAINT sms_messages_status_check
    CHECK (status IN ('PENDING', 'SENT', 'FAILED', 'CANCELLED'));

ALTER TABLE sms_messages
    DROP COLUMN IF EXISTS provider_status,
    DROP COLUMN IF EXISTS delivered_at;
