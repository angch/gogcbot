package db

import (
	"path/filepath"
	"testing"
	"time"
)

func TestLatencyEvents_RecordSummaryAndPrune(t *testing.T) {
	database, err := OpenDB(filepath.Join(t.TempDir(), "latency_test.db"))
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	defer func() { _ = database.Close() }()
	if err := database.AutoMigrate(); err != nil {
		t.Fatalf("AutoMigrate: %v", err)
	}

	now := time.Now()
	events := []*LatencyEvent{
		{EventType: "message_trigger", TriggerID: "new_user_cjk", ChatID: -1001, UserID: 1, IsActionTaken: true, DetectMs: 2, ActionMs: 80, TotalMs: 85, TGLagMs: 120, CreatedAt: now.Add(-1 * time.Hour)},
		{EventType: "join_trigger", TriggerID: "new_user_spam_bio", ChatID: -1001, UserID: 2, IsActionTaken: true, DetectMs: 15, ActionMs: 100, TotalMs: 120, TGLagMs: 200, CreatedAt: now.Add(-30 * time.Minute)},
		{EventType: "banlist_message", TriggerID: "ban_list", ChatID: -1001, UserID: 3, IsActionTaken: true, DetectMs: 0, ActionMs: 40, TotalMs: 40, TGLagMs: 50, CreatedAt: now.Add(-10 * time.Minute)},
		{EventType: "clean_message", TriggerID: "", ChatID: -1001, UserID: 4, IsActionTaken: false, DetectMs: 1, ActionMs: 0, TotalMs: 3, TGLagMs: 30, CreatedAt: now.Add(-5 * time.Minute)},
		// Old event outside 24h window and > 7 days for pruning
		{EventType: "message_trigger", TriggerID: "old", ChatID: -1001, UserID: 5, IsActionTaken: true, DetectMs: 5, ActionMs: 500, TotalMs: 510, CreatedAt: now.Add(-10 * 24 * time.Hour)},
	}
	for _, ev := range events {
		if err := database.RecordLatencyEvent(ev); err != nil {
			t.Fatalf("RecordLatencyEvent: %v", err)
		}
	}

	sum, err := database.GetLatencySummary(24, true)
	if err != nil {
		t.Fatalf("GetLatencySummary: %v", err)
	}
	if sum.Count != 3 || sum.P50TotalMs != 85 || sum.MaxTotalMs != 120 {
		t.Fatalf("unexpected action-only latency summary: %+v", sum)
	}

	allSum, err := database.GetLatencySummary(24, false)
	if err != nil {
		t.Fatalf("GetLatencySummary(all): %v", err)
	}
	if allSum.Count != 4 {
		t.Fatalf("expected 4 total events in 24h, got %d", allSum.Count)
	}

	pruned, err := database.PruneOldLatencyEvents(7)
	if err != nil {
		t.Fatalf("PruneOldLatencyEvents: %v", err)
	}
	if pruned != 1 {
		t.Fatalf("expected 1 old latency event pruned, got %d", pruned)
	}
}
