package settlement

import (
"context"
"os"
"testing"
"time"

"github.com/jackc/pgx/v5/pgxpool"
)

func TestPaymentLedgerAndTenantIsolation(t *testing.T) {
dbURL := os.Getenv("TEST_DATABASE_URL")
if dbURL == "" {
t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL integration test")
}

ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
defer cancel()

pool, err := pgxpool.New(ctx, dbURL)
if err != nil {
t.Fatalf("connect pool: %v", err)
}
defer pool.Close()

if err := pool.Ping(ctx); err != nil {
t.Fatalf("ping postgres: %v", err)
}

// Ensure a non-superuser role exists so PostgreSQL enforces RLS policies during testing.
_, err = pool.Exec(ctx, `
DO $$
BEGIN
IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'paas_app') THEN
CREATE ROLE paas_app LOGIN PASSWORD 'app_password' NOSUPERUSER NOCREATEDB NOCREATEROLE;
END IF;
GRANT USAGE, CREATE ON SCHEMA public TO paas_app;
GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA public TO paas_app;
GRANT USAGE, SELECT ON ALL SEQUENCES IN SCHEMA public TO paas_app;
END
$$;
`)
if err != nil {
t.Fatalf("prepare paas_app role: %v", err)
}

var tenantID string
err = pool.QueryRow(ctx, `
INSERT INTO tenants (name, slug, commission_rate)
VALUES ($1, $2, $3)
RETURNING id::text
`, "Tripoli Express", "tripoli-express-test", 0.0500).Scan(&tenantID)
if err != nil {
t.Fatalf("insert tenant: %v", err)
}

var routeID string
err = pool.QueryRow(ctx, `
INSERT INTO routes (tenant_id, name, base_fare, currency)
VALUES ($1::uuid, $2, $3, 'LYD')
RETURNING id::text
`, tenantID, "Tripoli - Benghazi", 120.00).Scan(&routeID)
if err != nil {
t.Fatalf("insert route: %v", err)
}

var stop1ID, stop2ID string
err = pool.QueryRow(ctx, `
INSERT INTO route_stops (tenant_id, route_id, stop_name, stop_sequence, lat, lng)
VALUES ($1::uuid, $2::uuid, 'Tripoli Central', 1, 32.8872, 13.1913)
RETURNING id::text
`, tenantID, routeID).Scan(&stop1ID)
if err != nil {
t.Fatalf("insert origin stop: %v", err)
}

err = pool.QueryRow(ctx, `
INSERT INTO route_stops (tenant_id, route_id, stop_name, stop_sequence, lat, lng)
VALUES ($1::uuid, $2::uuid, 'Benghazi North', 2, 32.1190, 20.0868)
RETURNING id::text
`, tenantID, routeID).Scan(&stop2ID)
if err != nil {
t.Fatalf("insert destination stop: %v", err)
}

var tripID string
err = pool.QueryRow(ctx, `
INSERT INTO trips (tenant_id, route_id, scheduled_departure, status)
VALUES ($1::uuid, $2::uuid, NOW() + INTERVAL '2 hours', 'scheduled')
RETURNING id::text
`, tenantID, routeID).Scan(&tripID)
if err != nil {
t.Fatalf("insert trip: %v", err)
}

var bookingID string
err = pool.QueryRow(ctx, `
INSERT INTO bookings (
tenant_id, trip_id, origin_stop_id, destination_stop_id,
seat_number, fare_amount, currency, payment_provider, payment_status,
qr_token, passenger_full_name, passenger_phone
)
VALUES (
$1::uuid, $2::uuid, $3::uuid, $4::uuid,
'A1', 120.00, 'LYD', 'moamalat', 'paid',
'qr-test-token-a1', 'Test Passenger', '+218910000000'
)
RETURNING id::text
`, tenantID, tripID, stop1ID, stop2ID).Scan(&bookingID)
if err != nil {
t.Fatalf("insert booking: %v", err)
}

split, err := CalculateSplit(120.00, 0.05)
if err != nil {
t.Fatalf("calculate split: %v", err)
}

_, err = pool.Exec(ctx, `
INSERT INTO payment_ledger (
tenant_id, booking_id, currency,
gross_amount, paas_commission_amount, net_operator_amount
)
VALUES ($1::uuid, $2::uuid, 'LYD', $3, $4, $5)
`, tenantID, bookingID, split.GrossAmount, split.PaasCommissionAmount, split.NetOperatorAmount)
if err != nil {
t.Fatalf("insert payment_ledger: %v", err)
}

// Connect as non-superuser paas_app to verify RLS hides rows when app.current_tenant_id is empty.
appURL := "postgres://paas_app:app_password@127.0.0.1:5432/libyabus_paas_test?sslmode=disable"
appPool, err := pgxpool.New(ctx, appURL)
if err != nil {
t.Fatalf("connect paas_app pool: %v", err)
}
defer appPool.Close()

var countWithoutTenant int
err = appPool.QueryRow(ctx, `SELECT COUNT(*) FROM payment_ledger`).Scan(&countWithoutTenant)
if err != nil {
t.Fatalf("query without tenant context: %v", err)
}
if countWithoutTenant != 0 {
t.Fatalf("expected 0 visible ledger rows without app.current_tenant_id, got %d", countWithoutTenant)
}

// Verify rows become visible inside a transaction with app.current_tenant_id set.
tx, err := appPool.Begin(ctx)
if err != nil {
t.Fatalf("begin tx: %v", err)
}
defer tx.Rollback(ctx)

if _, err := tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tenantID); err != nil {
t.Fatalf("set tenant config: %v", err)
}

var countWithTenant int
if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM payment_ledger`).Scan(&countWithTenant); err != nil {
t.Fatalf("query with tenant context: %v", err)
}
if countWithTenant != 1 {
t.Fatalf("expected 1 visible ledger row for tenant %s, got %d", tenantID, countWithTenant)
}
}
func TestSettleDailyIdempotent(t *testing.T) {
	dbURL := os.Getenv("TEST_DATABASE_URL")
	if dbURL == "" {
		t.Skip("TEST_DATABASE_URL not set; skipping PostgreSQL idempotency test")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		t.Fatalf("connect pool: %v", err)
	}
	defer pool.Close()

	if err := pool.Ping(ctx); err != nil {
		t.Fatalf("ping postgres: %v", err)
	}

	settlementDay := time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)
	ledgerCreatedAt := settlementDay.Add(10 * time.Hour)

	var tenantID string
	err = pool.QueryRow(ctx, `
INSERT INTO tenants (name, slug, commission_rate)
VALUES ($1, $2, $3)
RETURNING id::text
`, "Benghazi Coach", "benghazi-coach-idempotency-test", 0.0500).Scan(&tenantID)
	if err != nil {
		t.Fatalf("insert tenant: %v", err)
	}

	var routeID string
	err = pool.QueryRow(ctx, `
INSERT INTO routes (tenant_id, name, base_fare, currency)
VALUES ($1::uuid, $2, $3, 'LYD')
RETURNING id::text
`, tenantID, "Tripoli - Misrata", 45.00).Scan(&routeID)
	if err != nil {
		t.Fatalf("insert route: %v", err)
	}

	var stop1ID, stop2ID string
	err = pool.QueryRow(ctx, `
INSERT INTO route_stops (tenant_id, route_id, stop_name, stop_sequence, lat, lng)
VALUES ($1::uuid, $2::uuid, 'Tripoli Bus Station', 1, 32.8872, 13.1913)
RETURNING id::text
`, tenantID, routeID).Scan(&stop1ID)
	if err != nil {
		t.Fatalf("insert origin stop: %v", err)
	}

	err = pool.QueryRow(ctx, `
INSERT INTO route_stops (tenant_id, route_id, stop_name, stop_sequence, lat, lng)
VALUES ($1::uuid, $2::uuid, 'Misrata Terminal', 2, 32.3754, 15.0925)
RETURNING id::text
`, tenantID, routeID).Scan(&stop2ID)
	if err != nil {
		t.Fatalf("insert destination stop: %v", err)
	}

	var tripID string
	err = pool.QueryRow(ctx, `
INSERT INTO trips (tenant_id, route_id, scheduled_departure, status)
VALUES ($1::uuid, $2::uuid, $3, 'completed')
RETURNING id::text
`, tenantID, routeID, ledgerCreatedAt).Scan(&tripID)
	if err != nil {
		t.Fatalf("insert trip: %v", err)
	}

	var bookingID string
	err = pool.QueryRow(ctx, `
INSERT INTO bookings (
	tenant_id, trip_id, origin_stop_id, destination_stop_id,
	seat_number, fare_amount, currency, payment_provider, payment_status,
	qr_token, passenger_full_name, passenger_phone, created_at, updated_at
)
VALUES (
	$1::uuid, $2::uuid, $3::uuid, $4::uuid,
	'B4', 45.00, 'LYD', 'moamalat', 'paid',
	'qr-idempotency-b4', 'Salma Omar', '+218920000000', $5, $5
)
RETURNING id::text
`, tenantID, tripID, stop1ID, stop2ID, ledgerCreatedAt).Scan(&bookingID)
	if err != nil {
		t.Fatalf("insert booking: %v", err)
	}

	split, err := CalculateSplit(45.00, 0.05)
	if err != nil {
		t.Fatalf("calculate split: %v", err)
	}

	_, err = pool.Exec(ctx, `
INSERT INTO payment_ledger (
	tenant_id, booking_id, currency,
	gross_amount, paas_commission_amount, net_operator_amount,
	settled_with_operator, created_at
)
VALUES ($1::uuid, $2::uuid, 'LYD', $3, $4, $5, false, $6)
`, tenantID, bookingID, split.GrossAmount, split.PaasCommissionAmount, split.NetOperatorAmount, ledgerCreatedAt)
	if err != nil {
		t.Fatalf("insert unsettled payment_ledger row: %v", err)
	}

	// First run settles the single matching row for 2026-12-03.
	firstRun, err := SettleDaily(ctx, pool, tenantID, settlementDay)
	if err != nil {
		t.Fatalf("first SettleDaily call failed: %v", err)
	}
	if firstRun.SettledCount != 1 {
		t.Fatalf("expected first SettleDaily to settle 1 row, got %d", firstRun.SettledCount)
	}
	if firstRun.GrossAmount != 45.00 || firstRun.PaasCommissionAmount != 2.25 || firstRun.NetOperatorAmount != 42.75 {
		t.Fatalf("unexpected first split totals: %+v", firstRun)
	}

	// Second run for the same tenant and UTC date must settle zero additional rows.
	secondRun, err := SettleDaily(ctx, pool, tenantID, settlementDay)
	if err != nil {
		t.Fatalf("second SettleDaily call failed: %v", err)
	}
	if secondRun.SettledCount != 0 {
		t.Fatalf("expected second SettleDaily to settle 0 additional rows, got %d", secondRun.SettledCount)
	}
	if secondRun.GrossAmount != 0 || secondRun.PaasCommissionAmount != 0 || secondRun.NetOperatorAmount != 0 {
		t.Fatalf("expected zero amounts on second SettleDaily call, got %+v", secondRun)
	}
}