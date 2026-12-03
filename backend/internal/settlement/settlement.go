package settlement

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type Split struct {
	GrossAmount          float64
	PaasCommissionAmount float64
	NetOperatorAmount    float64
}

type DailySettlementResult struct {
	TenantID             string
	SettlementDate       string
	SettledCount         int64
	GrossAmount          float64
	PaasCommissionAmount float64
	NetOperatorAmount    float64
}

func CalculateSplit(grossAmount, commissionRate float64) (Split, error) {
	if grossAmount < 0 {
		return Split{}, errors.New("gross amount cannot be negative")
	}
	if commissionRate < 0 || commissionRate >= 1 {
		return Split{}, errors.New("commission rate must be between 0 and 1")
	}

	gross := math.Round(grossAmount*100) / 100
	commission := math.Round(gross*commissionRate*100) / 100
	netOperator := math.Round((gross-commission)*100) / 100

	return Split{
		GrossAmount:          gross,
		PaasCommissionAmount: commission,
		NetOperatorAmount:    netOperator,
	}, nil
}

// SettleDaily idempotently marks unsettled payment_ledger rows for tenantID on
// settlementDate (UTC day [start, start+24h)) as settled and returns the totals.
func SettleDaily(ctx context.Context, pool *pgxpool.Pool, tenantID string, settlementDate time.Time) (DailySettlementResult, error) {
	if tenantID == "" {
		return DailySettlementResult{}, errors.New("tenantID is required")
	}

	dayStart := time.Date(settlementDate.UTC().Year(), settlementDate.UTC().Month(), settlementDate.UTC().Day(), 0, 0, 0, 0, time.UTC)
	dayEnd := dayStart.Add(24 * time.Hour)

	res := DailySettlementResult{
		TenantID:       tenantID,
		SettlementDate: dayStart.Format("2006-01-02"),
	}

	tx, err := pool.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.Serializable})
	if err != nil {
		return DailySettlementResult{}, fmt.Errorf("begin settlement tx: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(ctx)
		}
	}()

	if _, err = tx.Exec(ctx, `SELECT set_config('app.current_tenant_id', $1, true)`, tenantID); err != nil {
		return DailySettlementResult{}, fmt.Errorf("set tenant context: %w", err)
	}

	rows, err := tx.Query(ctx, `
UPDATE payment_ledger
SET settled_with_operator = true,
    settled_at = COALESCE(settled_at, NOW())
WHERE tenant_id = $1::uuid
  AND settled_with_operator = false
  AND created_at >= $2
  AND created_at < $3
RETURNING gross_amount, paas_commission_amount, net_operator_amount
`, tenantID, dayStart, dayEnd)
	if err != nil {
		return DailySettlementResult{}, fmt.Errorf("update payment_ledger: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var gross, commission, net float64
		if err = rows.Scan(&gross, &commission, &net); err != nil {
			return DailySettlementResult{}, fmt.Errorf("scan settled row: %w", err)
		}
		res.SettledCount++
		res.GrossAmount += gross
		res.PaasCommissionAmount += commission
		res.NetOperatorAmount += net
	}
	if err = rows.Err(); err != nil {
		return DailySettlementResult{}, fmt.Errorf("iterate settled rows: %w", err)
	}

	res.GrossAmount = math.Round(res.GrossAmount*100) / 100
	res.PaasCommissionAmount = math.Round(res.PaasCommissionAmount*100) / 100
	res.NetOperatorAmount = math.Round(res.NetOperatorAmount*100) / 100

	if err = tx.Commit(ctx); err != nil {
		return DailySettlementResult{}, fmt.Errorf("commit settlement tx: %w", err)
	}

	return res, nil
}
