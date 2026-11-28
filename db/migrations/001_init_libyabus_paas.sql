CREATE EXTENSION IF NOT EXISTS pgcrypto;

CREATE TABLE IF NOT EXISTS tenants (
id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
name TEXT NOT NULL,
slug TEXT NOT NULL UNIQUE,
commission_rate NUMERIC(5, 4) NOT NULL DEFAULT 0.0500 CHECK (commission_rate >= 0 AND commission_rate < 1),
is_active BOOLEAN NOT NULL DEFAULT true,
created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS vehicles (
id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
imei VARCHAR(20) NOT NULL UNIQUE,
plate_number TEXT NOT NULL,
seat_capacity INT NOT NULL DEFAULT 45 CHECK (seat_capacity > 0),
is_active BOOLEAN NOT NULL DEFAULT true,
created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
UNIQUE (tenant_id, plate_number)
);

CREATE TABLE IF NOT EXISTS routes (
id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
name TEXT NOT NULL,
base_fare NUMERIC(12, 2) NOT NULL CHECK (base_fare >= 0),
currency VARCHAR(3) NOT NULL DEFAULT 'LYD',
created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS route_stops (
id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
route_id UUID NOT NULL REFERENCES routes(id) ON DELETE CASCADE,
stop_name TEXT NOT NULL,
stop_sequence INT NOT NULL CHECK (stop_sequence > 0),
lat DOUBLE PRECISION NOT NULL,
lng DOUBLE PRECISION NOT NULL,
UNIQUE (route_id, stop_sequence)
);

CREATE TABLE IF NOT EXISTS trips (
id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
route_id UUID NOT NULL REFERENCES routes(id) ON DELETE RESTRICT,
vehicle_id UUID REFERENCES vehicles(id) ON DELETE SET NULL,
scheduled_departure TIMESTAMPTZ NOT NULL,
status VARCHAR(24) NOT NULL DEFAULT 'scheduled'
    CHECK (status IN ('scheduled', 'boarding', 'in_transit', 'completed', 'cancelled')),
created_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE TABLE IF NOT EXISTS bookings (
id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
trip_id UUID NOT NULL REFERENCES trips(id) ON DELETE CASCADE,
origin_stop_id UUID NOT NULL REFERENCES route_stops(id) ON DELETE RESTRICT,
destination_stop_id UUID NOT NULL REFERENCES route_stops(id) ON DELETE RESTRICT,
seat_number VARCHAR(10) NOT NULL,
fare_amount NUMERIC(12, 2) NOT NULL CHECK (fare_amount >= 0),
currency VARCHAR(3) NOT NULL DEFAULT 'LYD',
payment_provider VARCHAR(32) NOT NULL DEFAULT 'moamalat',
payment_status VARCHAR(24) NOT NULL DEFAULT 'pending'
    CHECK (payment_status IN ('pending', 'paid', 'failed', 'refunded', 'expired')),
qr_token TEXT NOT NULL UNIQUE,
passenger_full_name TEXT NOT NULL,
passenger_phone VARCHAR(24) NOT NULL,
created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW()
);

CREATE UNIQUE INDEX IF NOT EXISTS uq_bookings_active_trip_seat
ON bookings (trip_id, seat_number)
WHERE payment_status IN ('pending', 'paid');

CREATE TABLE IF NOT EXISTS vehicle_telemetry (
id BIGSERIAL,
tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
vehicle_id UUID NOT NULL REFERENCES vehicles(id) ON DELETE CASCADE,
lat DOUBLE PRECISION NOT NULL,
lng DOUBLE PRECISION NOT NULL,
speed_kmh NUMERIC(6, 2) NOT NULL DEFAULT 0,
ignition BOOLEAN NOT NULL DEFAULT false,
recorded_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
PRIMARY KEY (id, recorded_at)
);

CREATE TABLE IF NOT EXISTS payment_ledger (
id UUID PRIMARY KEY DEFAULT gen_random_uuid(),
tenant_id UUID NOT NULL REFERENCES tenants(id) ON DELETE CASCADE,
booking_id UUID NOT NULL REFERENCES bookings(id) ON DELETE RESTRICT,
currency VARCHAR(3) NOT NULL DEFAULT 'LYD',
gross_amount NUMERIC(12, 2) NOT NULL CHECK (gross_amount >= 0),
paas_commission_amount NUMERIC(12, 2) NOT NULL CHECK (paas_commission_amount >= 0),
net_operator_amount NUMERIC(12, 2) NOT NULL CHECK (net_operator_amount >= 0),
settled_with_operator BOOLEAN NOT NULL DEFAULT false,
settled_at TIMESTAMPTZ,
created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
CONSTRAINT chk_ledger_split_sum
    CHECK (gross_amount = paas_commission_amount + net_operator_amount)
);

CREATE INDEX IF NOT EXISTS idx_trips_tenant_departure
ON trips (tenant_id, scheduled_departure);

CREATE INDEX IF NOT EXISTS idx_telemetry_vehicle_recorded_at
ON vehicle_telemetry (vehicle_id, recorded_at DESC);

CREATE INDEX IF NOT EXISTS idx_payment_ledger_tenant_created_at
ON payment_ledger (tenant_id, created_at);

ALTER TABLE vehicles ENABLE ROW LEVEL SECURITY;
ALTER TABLE routes ENABLE ROW LEVEL SECURITY;
ALTER TABLE route_stops ENABLE ROW LEVEL SECURITY;
ALTER TABLE trips ENABLE ROW LEVEL SECURITY;
ALTER TABLE bookings ENABLE ROW LEVEL SECURITY;
ALTER TABLE vehicle_telemetry ENABLE ROW LEVEL SECURITY;
ALTER TABLE payment_ledger ENABLE ROW LEVEL SECURITY;

ALTER TABLE vehicles FORCE ROW LEVEL SECURITY;
ALTER TABLE routes FORCE ROW LEVEL SECURITY;
ALTER TABLE route_stops FORCE ROW LEVEL SECURITY;
ALTER TABLE trips FORCE ROW LEVEL SECURITY;
ALTER TABLE bookings FORCE ROW LEVEL SECURITY;
ALTER TABLE vehicle_telemetry FORCE ROW LEVEL SECURITY;
ALTER TABLE payment_ledger FORCE ROW LEVEL SECURITY;

DO $$
DECLARE
tbl TEXT;
tenant_tables TEXT[] := ARRAY[
    'vehicles',
    'routes',
    'route_stops',
    'trips',
    'bookings',
    'vehicle_telemetry',
    'payment_ledger'
];
BEGIN
FOREACH tbl IN ARRAY tenant_tables LOOP
    EXECUTE format('DROP POLICY IF EXISTS %I_tenant_isolation ON %I', tbl, tbl);
    EXECUTE format(
        'CREATE POLICY %I_tenant_isolation ON %I FOR ALL USING (tenant_id = NULLIF(current_setting(''app.current_tenant_id'', true), '''')::uuid) WITH CHECK (tenant_id = NULLIF(current_setting(''app.current_tenant_id'', true), '''')::uuid)',
        tbl,
        tbl
    );
END LOOP;
END
$$;
