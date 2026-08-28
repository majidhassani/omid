-- Delivery receipts for outbound SMS.
--
-- Sending and delivering are different events: the provider accepts a message
-- first and reports what happened to it later, over a callback. Recording both
-- keeps the outbox honest about what actually reached a handset.

ALTER TABLE sms_messages
    ADD COLUMN delivered_at TIMESTAMPTZ,
    ADD COLUMN provider_status TEXT NOT NULL DEFAULT '';

ALTER TABLE sms_messages DROP CONSTRAINT IF EXISTS sms_messages_status_check;
ALTER TABLE sms_messages ADD CONSTRAINT sms_messages_status_check
    CHECK (status IN ('PENDING', 'SENT', 'DELIVERED', 'FAILED', 'CANCELLED'));

-- A receipt arrives keyed by the provider's own message id, so that lookup has
-- to be fast and is only meaningful once a provider accepted the message.
CREATE INDEX IF NOT EXISTS idx_sms_messages_provider_message
    ON sms_messages (provider, provider_message_id)
    WHERE provider_message_id <> '';

-- Operators filter the outbox by state and recency when a delivery is queried.
CREATE INDEX IF NOT EXISTS idx_sms_messages_status_created
    ON sms_messages (status, created_at DESC);
