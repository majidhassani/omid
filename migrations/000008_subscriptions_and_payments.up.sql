-- Commercial access: plans, payments, subscriptions, promo codes, and the
-- append-only trail that explains how every one of them came about.

-- 1. Plans are server owned. Price, currency, and term are read from here and
--    copied onto a payment at checkout, so nothing a client sends decides what
--    it is charged.
CREATE TABLE plans (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code TEXT NOT NULL,
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    price_rials BIGINT NOT NULL CHECK (price_rials >= 0),
    currency TEXT NOT NULL DEFAULT 'IRR',
    duration_days INTEGER NOT NULL CHECK (duration_days > 0),
    active BOOLEAN NOT NULL DEFAULT true,
    sort_order INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX plans_code_unique_idx ON plans (upper(code));

INSERT INTO plans (id, code, name, description, price_rials, duration_days, sort_order) VALUES
    ('60000000-0000-0000-0000-000000000001', 'MONTHLY',   'اشتراک یک‌ماهه',  'دسترسی کامل به صفحه عمومی و رزرو آنلاین برای ۳۰ روز',   4900000,  30, 1),
    ('60000000-0000-0000-0000-000000000002', 'QUARTERLY', 'اشتراک سه‌ماهه', 'دسترسی کامل به صفحه عمومی و رزرو آنلاین برای ۹۰ روز',  13500000,  90, 2),
    ('60000000-0000-0000-0000-000000000003', 'YEARLY',    'اشتراک یک‌ساله', 'دسترسی کامل به صفحه عمومی و رزرو آنلاین برای ۳۶۵ روز', 49000000, 365, 3)
ON CONFLICT DO NOTHING;

-- 2. Promo codes grant a term without a payment. Every limit is a column so the
--    database, not a pre-check, decides whether an allowance is still free.
CREATE TABLE promo_codes (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    code TEXT NOT NULL,
    plan_id UUID REFERENCES plans(id) ON DELETE SET NULL,
    duration_days INTEGER CHECK (duration_days IS NULL OR duration_days > 0),
    max_redemptions INTEGER CHECK (max_redemptions IS NULL OR max_redemptions > 0),
    max_per_user INTEGER NOT NULL DEFAULT 1 CHECK (max_per_user > 0),
    max_per_business INTEGER NOT NULL DEFAULT 1 CHECK (max_per_business > 0),
    redeemed_count INTEGER NOT NULL DEFAULT 0 CHECK (redeemed_count >= 0),
    starts_at TIMESTAMPTZ,
    expires_at TIMESTAMPTZ,
    active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    -- A code has to say how long it grants, either on its own or through a plan.
    CONSTRAINT promo_codes_grants_a_term CHECK (plan_id IS NOT NULL OR duration_days IS NOT NULL),
    CONSTRAINT promo_codes_within_allowance CHECK (max_redemptions IS NULL OR redeemed_count <= max_redemptions)
);

CREATE UNIQUE INDEX promo_codes_code_unique_idx ON promo_codes (upper(code));

-- 3. Payments record one checkout attempt each.
CREATE TABLE payments (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    plan_id UUID NOT NULL REFERENCES plans(id),
    amount_rials BIGINT NOT NULL CHECK (amount_rials >= 0),
    currency TEXT NOT NULL DEFAULT 'IRR',
    status TEXT NOT NULL DEFAULT 'PENDING'
        CHECK (status IN ('PENDING', 'SUCCEEDED', 'FAILED', 'CANCELLED')),
    provider TEXT NOT NULL,
    provider_reference TEXT,
    provider_payment_id TEXT NOT NULL DEFAULT '',
    redirect_url TEXT NOT NULL DEFAULT '',
    failure_reason TEXT NOT NULL DEFAULT '',
    idempotency_key TEXT,
    paid_at TIMESTAMPTZ,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- A gateway callback names a reference; two payments must never answer to one.
CREATE UNIQUE INDEX payments_provider_reference_unique_idx
    ON payments (provider, provider_reference)
    WHERE provider_reference IS NOT NULL;

-- Repeating a checkout with the same key returns the first attempt.
CREATE UNIQUE INDEX payments_idempotency_key_unique_idx
    ON payments (business_id, idempotency_key)
    WHERE idempotency_key IS NOT NULL;

CREATE INDEX idx_payments_business_created ON payments (business_id, created_at DESC);

-- 4. Subscriptions are the terms of access themselves.
CREATE TABLE subscriptions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    plan_id UUID REFERENCES plans(id) ON DELETE SET NULL,
    status TEXT NOT NULL DEFAULT 'ACTIVE'
        CHECK (status IN ('ACTIVE', 'EXPIRED', 'CANCELLED')),
    source TEXT NOT NULL CHECK (source IN ('payment', 'promo', 'admin')),
    payment_id UUID REFERENCES payments(id) ON DELETE SET NULL,
    promo_code_id UUID REFERENCES promo_codes(id) ON DELETE SET NULL,
    granted_by UUID REFERENCES users(id) ON DELETE SET NULL,
    starts_at TIMESTAMPTZ NOT NULL,
    ends_at TIMESTAMPTZ NOT NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    CHECK (ends_at > starts_at),
    -- The source has to be backed by the thing it names.
    CONSTRAINT subscriptions_source_is_backed CHECK (
        (source = 'payment' AND payment_id IS NOT NULL)
        OR (source = 'promo' AND promo_code_id IS NOT NULL)
        OR (source = 'admin')
    )
);

-- One payment buys one subscription. This is what makes a replayed gateway
-- success event incapable of granting a second term.
CREATE UNIQUE INDEX subscriptions_payment_unique_idx
    ON subscriptions (payment_id)
    WHERE payment_id IS NOT NULL;

CREATE INDEX idx_subscriptions_business_window
    ON subscriptions (business_id, ends_at DESC)
    WHERE status = 'ACTIVE';

-- 5. Redemptions are the per-user and per-business promo allowance ledger.
CREATE TABLE promo_redemptions (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    promo_code_id UUID NOT NULL REFERENCES promo_codes(id) ON DELETE CASCADE,
    business_id UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    subscription_id UUID REFERENCES subscriptions(id) ON DELETE SET NULL,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_promo_redemptions_user ON promo_redemptions (promo_code_id, user_id);
CREATE INDEX idx_promo_redemptions_business ON promo_redemptions (promo_code_id, business_id);

-- 6. The audit trail. It is append-only by design; nothing revokes a row.
CREATE TABLE audit_events (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    actor_id UUID REFERENCES users(id) ON DELETE SET NULL,
    actor_role TEXT NOT NULL DEFAULT '',
    action TEXT NOT NULL,
    entity_type TEXT NOT NULL,
    entity_id UUID,
    business_id UUID REFERENCES businesses(id) ON DELETE SET NULL,
    metadata JSONB NOT NULL DEFAULT '{}'::jsonb,
    client_ip TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_audit_events_business_created ON audit_events (business_id, created_at DESC);
CREATE INDEX idx_audit_events_action_created ON audit_events (action, created_at DESC);
CREATE INDEX idx_audit_events_actor_created ON audit_events (actor_id, created_at DESC);

-- 7. Businesses that are already published keep working. Turning subscription
--    enforcement on must not take a live page offline, so every published
--    business is granted a one-year term recorded as an admin grant.
INSERT INTO subscriptions (business_id, plan_id, status, source, starts_at, ends_at)
SELECT
    b.id,
    '60000000-0000-0000-0000-000000000003',
    'ACTIVE',
    'admin',
    now(),
    now() + interval '365 days'
FROM businesses b
WHERE b.deleted_at IS NULL AND b.published;

INSERT INTO audit_events (actor_id, actor_role, action, entity_type, entity_id, business_id, metadata)
SELECT
    NULL,
    'SYSTEM',
    'SUBSCRIPTION_GRANTED',
    'SUBSCRIPTION',
    s.id,
    s.business_id,
    jsonb_build_object('reason', 'migration grant so published pages stay reachable', 'duration_days', 365)
FROM subscriptions s
WHERE s.source = 'admin' AND s.granted_by IS NULL;
