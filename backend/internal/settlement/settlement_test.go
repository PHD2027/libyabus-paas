package settlement

import (
"math"
"testing"
)

func TestCalculateSplit(t *testing.T) {
got, err := CalculateSplit(120.00, 0.05)
if err != nil {
t.Fatalf("unexpected error: %v", err)
}
if math.Abs(got.GrossAmount-120.00) > 1e-9 {
t.Fatalf("expected gross 120.00, got %.2f", got.GrossAmount)
}
if math.Abs(got.PaasCommissionAmount-6.00) > 1e-9 {
t.Fatalf("expected commission 6.00, got %.2f", got.PaasCommissionAmount)
}
if math.Abs(got.NetOperatorAmount-114.00) > 1e-9 {
t.Fatalf("expected net operator 114.00, got %.2f", got.NetOperatorAmount)
}
}
