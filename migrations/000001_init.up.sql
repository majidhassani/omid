CREATE EXTENSION IF NOT EXISTS pgcrypto;
CREATE EXTENSION IF NOT EXISTS btree_gist;

CREATE TABLE users (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    username TEXT NOT NULL,
    password_hash TEXT NOT NULL,
    full_name TEXT NOT NULL DEFAULT '',
    role TEXT NOT NULL CHECK (role IN ('CUSTOMER', 'BUSINESS_OWNER', 'STAFF', 'ADMIN')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ
);

CREATE UNIQUE INDEX users_username_unique_idx ON users (lower(username)) WHERE deleted_at IS NULL;
CREATE INDEX idx_users_role ON users (role) WHERE deleted_at IS NULL;

CREATE TABLE businesses (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    owner_id UUID NOT NULL REFERENCES users(id),
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    category TEXT NOT NULL,
    address TEXT NOT NULL DEFAULT '',
    latitude DOUBLE PRECISION NOT NULL,
    longitude DOUBLE PRECISION NOT NULL,
    phone TEXT NOT NULL DEFAULT '',
    cover_image_url TEXT NOT NULL DEFAULT '',
    gallery_image_urls TEXT[] NOT NULL DEFAULT '{}',
    working_hours JSONB NOT NULL DEFAULT '[]',
    status TEXT NOT NULL CHECK (status IN ('PENDING', 'ACTIVE', 'INACTIVE')) DEFAULT 'PENDING',
    average_rating DOUBLE PRECISION NOT NULL DEFAULT 0,
    review_count INTEGER NOT NULL DEFAULT 0,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ
);

CREATE INDEX idx_businesses_owner ON businesses (owner_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_businesses_location ON businesses (latitude, longitude) WHERE deleted_at IS NULL;
CREATE INDEX idx_businesses_category ON businesses (category) WHERE deleted_at IS NULL;
CREATE INDEX idx_businesses_status ON businesses (status) WHERE deleted_at IS NULL;

CREATE TABLE services (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID NOT NULL REFERENCES businesses(id),
    name TEXT NOT NULL,
    description TEXT NOT NULL DEFAULT '',
    duration_minutes INTEGER NOT NULL CHECK (duration_minutes > 0),
    price_cents BIGINT NOT NULL CHECK (price_cents >= 0),
    active BOOLEAN NOT NULL DEFAULT true,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ
);

CREATE INDEX idx_services_business ON services (business_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_services_name ON services (lower(name)) WHERE deleted_at IS NULL;

CREATE TABLE staff_members (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    business_id UUID NOT NULL REFERENCES businesses(id),
    user_id UUID REFERENCES users(id),
    name TEXT NOT NULL,
    bio TEXT NOT NULL DEFAULT '',
    active BOOLEAN NOT NULL DEFAULT true,
    working_hours JSONB NOT NULL DEFAULT '[]',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ
);

CREATE INDEX idx_staff_business ON staff_members (business_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_staff_user ON staff_members (user_id) WHERE deleted_at IS NULL;

CREATE TABLE staff_services (
    staff_id UUID NOT NULL REFERENCES staff_members(id) ON DELETE CASCADE,
    service_id UUID NOT NULL REFERENCES services(id) ON DELETE CASCADE,
    PRIMARY KEY (staff_id, service_id)
);

CREATE TABLE bookings (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    customer_id UUID NOT NULL REFERENCES users(id),
    business_id UUID NOT NULL REFERENCES businesses(id),
    service_id UUID NOT NULL REFERENCES services(id),
    staff_id UUID REFERENCES staff_members(id),
    start_time TIMESTAMPTZ NOT NULL,
    end_time TIMESTAMPTZ NOT NULL,
    status TEXT NOT NULL CHECK (status IN ('PENDING', 'CONFIRMED', 'CANCELLED', 'COMPLETED', 'NO_SHOW')) DEFAULT 'PENDING',
    notes TEXT NOT NULL DEFAULT '',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ,
    CHECK (end_time > start_time)
);

CREATE INDEX idx_bookings_customer ON bookings (customer_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_bookings_business ON bookings (business_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_bookings_staff ON bookings (staff_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_bookings_time_range ON bookings (start_time, end_time) WHERE deleted_at IS NULL;
ALTER TABLE bookings ADD CONSTRAINT bookings_staff_no_overlap
    EXCLUDE USING gist (
        staff_id WITH =,
        tstzrange(start_time, end_time, '[)') WITH &&
    )
    WHERE (staff_id IS NOT NULL AND deleted_at IS NULL AND status IN ('PENDING', 'CONFIRMED'));

CREATE TABLE reviews (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    booking_id UUID NOT NULL UNIQUE REFERENCES bookings(id),
    business_id UUID NOT NULL REFERENCES businesses(id),
    customer_id UUID NOT NULL REFERENCES users(id),
    rating INTEGER NOT NULL CHECK (rating BETWEEN 1 AND 5),
    comment TEXT NOT NULL DEFAULT '',
    image_urls TEXT[] NOT NULL DEFAULT '{}',
    status TEXT NOT NULL CHECK (status IN ('VISIBLE', 'HIDDEN')) DEFAULT 'VISIBLE',
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    deleted_at TIMESTAMPTZ
);

CREATE INDEX idx_reviews_business ON reviews (business_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_reviews_customer ON reviews (customer_id) WHERE deleted_at IS NULL;
CREATE INDEX idx_reviews_rating ON reviews (rating) WHERE deleted_at IS NULL;
CREATE INDEX idx_reviews_status ON reviews (status) WHERE deleted_at IS NULL;

CREATE TABLE favorites (
    user_id UUID NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    business_id UUID NOT NULL REFERENCES businesses(id) ON DELETE CASCADE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    PRIMARY KEY (user_id, business_id)
);

CREATE INDEX idx_favorites_user ON favorites (user_id);

CREATE TABLE referrals (
    id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
    sender_user_id UUID NOT NULL REFERENCES users(id),
    business_id UUID NOT NULL REFERENCES businesses(id),
    receiver_name TEXT NOT NULL DEFAULT '',
    receiver_contact TEXT NOT NULL DEFAULT '',
    message TEXT NOT NULL DEFAULT '',
    referral_code TEXT NOT NULL UNIQUE,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_referrals_sender ON referrals (sender_user_id);
CREATE INDEX idx_referrals_business ON referrals (business_id);
