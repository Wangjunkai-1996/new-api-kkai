package controller

import "github.com/QuantumNous/new-api/service"

func topUpPromotionFactors(group string, amount int64) (float64, float64) {
	return service.TopUpPromotionFactors(group, amount)
}
