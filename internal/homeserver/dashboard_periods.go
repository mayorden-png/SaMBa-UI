// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

type diskPeriod struct {
	Read  diskPeriodValue `json:"read"`
	Write diskPeriodValue `json:"write"`
}

type diskPeriodValue struct {
	Seconds float64 `json:"seconds"`
	Bytes   float64 `json:"bytes"`
	Peak    float64 `json:"peak"`
}

func summarizeDisk(points []dashboardSample, end int64) map[string]diskPeriod {
	periods := [...]int64{300000, 3600000, 86400000}
	keys := [...]string{"300000", "3600000", "86400000"}
	var results [len(periods)]diskPeriod
	for _, point := range points {
		if point.ioDuration <= 0 || point.At > end || point.At <= end-periods[2] {
			continue
		}
		for i, period := range periods {
			covered := min(point.ioDuration, float64(point.At-(end-period))/1000)
			if covered <= 0 {
				continue
			}
			accumulateDisk(&results[i].Read, point.Read, covered)
			accumulateDisk(&results[i].Write, point.Write, covered)
		}
	}
	return map[string]diskPeriod{keys[0]: results[0], keys[1]: results[1], keys[2]: results[2]}
}

func accumulateDisk(total *diskPeriodValue, rate *float64, seconds float64) {
	if rate == nil {
		return
	}
	total.Seconds += seconds
	total.Bytes += *rate * seconds
	total.Peak = max(total.Peak, *rate)
}
