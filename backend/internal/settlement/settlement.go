package settlement

import (
"errors"
"math"
)

type Split struct {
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
