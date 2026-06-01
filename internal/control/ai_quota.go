package control

import "time"

func aiTokenQuotaAllows(monthlyTokenQuota, usedTokens int64) bool {
	if monthlyTokenQuota <= 0 {
		return true
	}
	return usedTokens < monthlyTokenQuota
}

func aiQuotaMonthStart(now time.Time) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
}
