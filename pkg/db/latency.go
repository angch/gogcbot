package db

import (
	"slices"
	"time"
)

// LatencyEvent records end-to-end processing latency for moderation and message handling.
type LatencyEvent struct {
	ID            int64     `json:"id"`
	EventType     string    `json:"event_type"`
	TriggerID     string    `json:"trigger_id"`
	ChatID        int64     `json:"chat_id"`
	UserID        int64     `json:"user_id"`
	IsActionTaken bool      `json:"is_action_taken"`
	DetectMs      int64     `json:"detect_ms"`
	ActionMs      int64     `json:"action_ms"`
	TotalMs       int64     `json:"total_ms"`
	TGLagMs       int64     `json:"tg_lag_ms"`
	CreatedAt     time.Time `json:"created_at"`
}

// LatencySummary aggregates latency percentiles and averages over a time window.
type LatencySummary struct {
	Count       int     `json:"count"`
	AvgTotalMs  float64 `json:"avg_total_ms"`
	P50TotalMs  int64   `json:"p50_total_ms"`
	P95TotalMs  int64   `json:"p95_total_ms"`
	MaxTotalMs  int64   `json:"max_total_ms"`
	AvgDetectMs float64 `json:"avg_detect_ms"`
	AvgActionMs float64 `json:"avg_action_ms"`
	AvgTGLagMs  float64 `json:"avg_tg_lag_ms"`
}

// RecordLatencyEvent persists a single latency measurement row.
func (d *DB) RecordLatencyEvent(ev *LatencyEvent) error {
	if d == nil || ev == nil {
		return nil
	}
	if ev.CreatedAt.IsZero() {
		ev.CreatedAt = time.Now()
	}
	_, err := d.Exec(`
		INSERT INTO latency_events (
			event_type, trigger_id, chat_id, user_id, is_action_taken,
			detect_ms, action_ms, total_ms, tg_lag_ms, created_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, ev.EventType, ev.TriggerID, ev.ChatID, ev.UserID, ev.IsActionTaken,
		ev.DetectMs, ev.ActionMs, ev.TotalMs, ev.TGLagMs, ev.CreatedAt)
	return err
}

// GetLatencySummary computes count, averages, and P50/P95/Max total_ms over the last `hours`.
// If actionOnly is true, only events where an enforcement action was taken (spam bans/flags) are included.
func (d *DB) GetLatencySummary(hours int, actionOnly bool) (*LatencySummary, error) {
	if hours <= 0 {
		hours = 24
	}
	cutoff := time.Now().Add(-time.Duration(hours) * time.Hour)
	query := `SELECT total_ms, detect_ms, action_ms, tg_lag_ms FROM latency_events WHERE created_at >= ?`
	if actionOnly {
		query += ` AND is_action_taken = 1`
	}
	rows, err := d.Query(query, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var totals []int64
	var sumTotal, sumDetect, sumAction, sumLag int64
	for rows.Next() {
		var tot, det, act, lag int64
		if err := rows.Scan(&tot, &det, &act, &lag); err != nil {
			return nil, err
		}
		totals = append(totals, tot)
		sumTotal += tot
		sumDetect += det
		sumAction += act
		sumLag += lag
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	n := len(totals)
	if n == 0 {
		return &LatencySummary{}, nil
	}
	slices.Sort(totals)
	p50Idx := (n - 1) * 50 / 100
	p95Idx := (n - 1) * 95 / 100

	return &LatencySummary{
		Count:       n,
		AvgTotalMs:  float64(sumTotal) / float64(n),
		P50TotalMs:  totals[p50Idx],
		P95TotalMs:  totals[p95Idx],
		MaxTotalMs:  totals[n-1],
		AvgDetectMs: float64(sumDetect) / float64(n),
		AvgActionMs: float64(sumAction) / float64(n),
		AvgTGLagMs:  float64(sumLag) / float64(n),
	}, nil
}

// PruneOldLatencyEvents deletes latency_events older than retentionDays.
func (d *DB) PruneOldLatencyEvents(retentionDays int) (int64, error) {
	if retentionDays <= 0 {
		retentionDays = 7
	}
	cutoff := time.Now().AddDate(0, 0, -retentionDays)
	res, err := d.Exec(`DELETE FROM latency_events WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
