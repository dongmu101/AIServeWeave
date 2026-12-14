package cliusage

import "time"

type queryLog struct {
	provider         Provider
	trigger, status  string
	started, checked time.Time
	elapsed          time.Duration
	usedCache        bool
	next             *time.Time
}

// A different account can shorten the schedule. Calculate it once the batch
// has settled, then release the monitor lock before writing to the log.
// 同批其他账户可能缩短查询周期。整批结束后计算计划时间，在锁外写日志。
func (m *Monitor) logQueries(queries []queryLog) {
	if len(queries) == 0 {
		return
	}
	m.mu.Lock()
	now := m.clock.Now()
	normal := m.normalIntervalLocked(m.interval, now)
	for i := range queries {
		p := queries[i].provider
		if m.interval == 0 || (p.RestrictedAt != nil && !p.RestrictedAt().IsZero()) {
			continue
		}
		for _, current := range m.providers {
			if current.key() == p.key() && current.Source == p.Source {
				delay := m.delayLocked(p, normal, m.interval, now)
				next := now.Add(max(0, delay, time.Minute-now.Sub(m.lastAttempt)))
				queries[i].next = &next
				break
			}
		}
	}
	m.mu.Unlock()
	for _, q := range queries {
		fields := []any{"runtime_id", q.provider.RuntimeID, "trigger", q.trigger,
			"started_at", q.started, "duration_ms", q.elapsed.Milliseconds(),
			"status", q.status, "used_cache", q.usedCache, "next_query_at", q.next}
		if !q.checked.IsZero() {
			fields = append(fields, "checked_at", q.checked)
		}
		m.logger.Info("Claude Code quota query finished", fields...)
	}
}
