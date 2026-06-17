INSERT INTO users (id, username, password_hash, full_name, role, created_at, updated_at) VALUES
('00000000-0000-0000-0000-000000000001', 'admin', '$2a$10$9PI1xJhtvpuh5.wdQgjSK.szrY4ur3Z6r3ZfnCqGn0jAabG7a1VWu', 'Admin User', 'ADMIN', now(), now()),
('00000000-0000-0000-0000-000000000002', 'owner', '$2a$10$9PI1xJhtvpuh5.wdQgjSK.szrY4ur3Z6r3ZfnCqGn0jAabG7a1VWu', 'Sample Owner', 'BUSINESS_OWNER', now(), now()),
('00000000-0000-0000-0000-000000000003', 'customer', '$2a$10$9PI1xJhtvpuh5.wdQgjSK.szrY4ur3Z6r3ZfnCqGn0jAabG7a1VWu', 'Sample Customer', 'CUSTOMER', now(), now()),
('00000000-0000-0000-0000-000000000004', 'staff', '$2a$10$9PI1xJhtvpuh5.wdQgjSK.szrY4ur3Z6r3ZfnCqGn0jAabG7a1VWu', 'Sample Staff', 'STAFF', now(), now())
ON CONFLICT DO NOTHING;

INSERT INTO businesses (
    id, owner_id, name, description, category, address, latitude, longitude, phone,
    cover_image_url, gallery_image_urls, working_hours, status, average_rating, review_count, created_at, updated_at
) VALUES (
    '10000000-0000-0000-0000-000000000001',
    '00000000-0000-0000-0000-000000000002',
    'Omid Barber Studio',
    'Neighborhood grooming studio with online bookings.',
    'barber',
    '123 Local Street',
    35.7219,
    51.3347,
    '+982100000000',
    'https://example.com/images/barber-cover.jpg',
    ARRAY['https://example.com/images/barber-1.jpg', 'https://example.com/images/barber-2.jpg'],
    '[{"weekday":1,"open":"09:00","close":"18:00","closed":false},{"weekday":2,"open":"09:00","close":"18:00","closed":false},{"weekday":3,"open":"09:00","close":"18:00","closed":false},{"weekday":4,"open":"09:00","close":"18:00","closed":false},{"weekday":5,"open":"09:00","close":"18:00","closed":false},{"weekday":6,"open":"10:00","close":"15:00","closed":false},{"weekday":0,"open":"","close":"","closed":true}]',
    'ACTIVE',
    5,
    1,
    now(),
    now()
) ON CONFLICT DO NOTHING;

INSERT INTO services (id, business_id, name, description, duration_minutes, price_cents, active, created_at, updated_at) VALUES
('20000000-0000-0000-0000-000000000001', '10000000-0000-0000-0000-000000000001', 'Classic Haircut', 'Clean cut and style.', 45, 1500000, true, now(), now()),
('20000000-0000-0000-0000-000000000002', '10000000-0000-0000-0000-000000000001', 'Beard Trim', 'Detailed beard shaping.', 30, 900000, true, now(), now())
ON CONFLICT DO NOTHING;

INSERT INTO staff_members (id, business_id, user_id, name, bio, active, working_hours, created_at, updated_at) VALUES (
    '30000000-0000-0000-0000-000000000001',
    '10000000-0000-0000-0000-000000000001',
    '00000000-0000-0000-0000-000000000004',
    'Sam Stylist',
    'Senior barber focused on classic cuts.',
    true,
    '[{"weekday":1,"open":"09:00","close":"17:00","closed":false},{"weekday":2,"open":"09:00","close":"17:00","closed":false},{"weekday":3,"open":"09:00","close":"17:00","closed":false},{"weekday":4,"open":"09:00","close":"17:00","closed":false},{"weekday":5,"open":"09:00","close":"17:00","closed":false},{"weekday":6,"open":"10:00","close":"14:00","closed":false},{"weekday":0,"open":"","close":"","closed":true}]',
    now(),
    now()
) ON CONFLICT DO NOTHING;

INSERT INTO staff_services (staff_id, service_id) VALUES
('30000000-0000-0000-0000-000000000001', '20000000-0000-0000-0000-000000000001'),
('30000000-0000-0000-0000-000000000001', '20000000-0000-0000-0000-000000000002')
ON CONFLICT DO NOTHING;

INSERT INTO bookings (
    id, customer_id, business_id, service_id, staff_id, start_time, end_time, status, notes, created_at, updated_at
) VALUES
('40000000-0000-0000-0000-000000000001', '00000000-0000-0000-0000-000000000003', '10000000-0000-0000-0000-000000000001', '20000000-0000-0000-0000-000000000001', '30000000-0000-0000-0000-000000000001', now() - interval '7 days', now() - interval '7 days' + interval '45 minutes', 'COMPLETED', 'Seed completed booking', now(), now()),
('40000000-0000-0000-0000-000000000002', '00000000-0000-0000-0000-000000000003', '10000000-0000-0000-0000-000000000001', '20000000-0000-0000-0000-000000000002', '30000000-0000-0000-0000-000000000001', now() + interval '2 days', now() + interval '2 days' + interval '30 minutes', 'CONFIRMED', 'Seed future booking', now(), now())
ON CONFLICT DO NOTHING;

INSERT INTO reviews (
    id, booking_id, business_id, customer_id, rating, comment, image_urls, status, created_at, updated_at
) VALUES (
    '50000000-0000-0000-0000-000000000001',
    '40000000-0000-0000-0000-000000000001',
    '10000000-0000-0000-0000-000000000001',
    '00000000-0000-0000-0000-000000000003',
    5,
    'Great service and easy booking.',
    ARRAY[]::TEXT[],
    'VISIBLE',
    now(),
    now()
) ON CONFLICT DO NOTHING;

INSERT INTO favorites (user_id, business_id, created_at) VALUES
('00000000-0000-0000-0000-000000000003', '10000000-0000-0000-0000-000000000001', now())
ON CONFLICT DO NOTHING;
