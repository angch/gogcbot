package db

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestGetSleeperRescanCandidates(t *testing.T) {
	tmpDir, err := os.MkdirTemp("", "gogcbot_sleeper_db_test_*")
	if err != nil {
		t.Fatalf("failed to create temp dir: %v", err)
	}
	defer func() { _ = os.RemoveAll(tmpDir) }()

	database, err := OpenDB(filepath.Join(tmpDir, "test.db"))
	if err != nil {
		t.Fatalf("failed to open db: %v", err)
	}
	defer func() { _ = database.Close() }()

	now := time.Now()
	fastInterval := 5 * time.Minute
	fastWindow := 1 * time.Hour
	slowInterval := 1 * time.Hour
	slowWindow := 24 * time.Hour

	// 1. Joined 20m ago, fetched 6m ago -> DUE (fast phase: >= 5m)
	_, _, _ = database.GetOrCreateUser(101, "fast_due", "Fast", "Due", 0)
	_ = database.LogUserJoin(101, -1001, "Group", "supergroup")
	_, _ = database.Exec(`UPDATE user_joins SET joined_at = ? WHERE user_id = 101`, now.Add(-20*time.Minute))
	_ = database.SaveUserProfile(&UserProfile{UserID: 101, FetchedAt: now.Add(-6 * time.Minute)})

	// 2. Joined 20m ago, fetched 2m ago -> NOT DUE (fast phase: < 5m)
	_, _, _ = database.GetOrCreateUser(102, "fast_fresh", "Fast", "Fresh", 0)
	_ = database.LogUserJoin(102, -1001, "Group", "supergroup")
	_, _ = database.Exec(`UPDATE user_joins SET joined_at = ? WHERE user_id = 102`, now.Add(-20*time.Minute))
	_ = database.SaveUserProfile(&UserProfile{UserID: 102, FetchedAt: now.Add(-2 * time.Minute)})

	// 3. Joined 3h ago, fetched 65m ago -> DUE (slow phase: >= 1h)
	_, _, _ = database.GetOrCreateUser(103, "slow_due", "Slow", "Due", 0)
	_ = database.LogUserJoin(103, -1001, "Group", "supergroup")
	_, _ = database.Exec(`UPDATE user_joins SET joined_at = ? WHERE user_id = 103`, now.Add(-3*time.Hour))
	_ = database.SaveUserProfile(&UserProfile{UserID: 103, FetchedAt: now.Add(-65 * time.Minute)})

	// 4. Joined 3h ago, fetched 30m ago -> NOT DUE (slow phase: < 1h)
	_, _, _ = database.GetOrCreateUser(104, "slow_fresh", "Slow", "Fresh", 0)
	_ = database.LogUserJoin(104, -1001, "Group", "supergroup")
	_, _ = database.Exec(`UPDATE user_joins SET joined_at = ? WHERE user_id = 104`, now.Add(-3*time.Hour))
	_ = database.SaveUserProfile(&UserProfile{UserID: 104, FetchedAt: now.Add(-30 * time.Minute)})

	// 5. Joined 25h ago, fetched 2h ago -> EXCLUDED (outside 24h window)
	_, _, _ = database.GetOrCreateUser(105, "too_old", "Too", "Old", 0)
	_ = database.LogUserJoin(105, -1001, "Group", "supergroup")
	_, _ = database.Exec(`UPDATE user_joins SET joined_at = ? WHERE user_id = 105`, now.Add(-25*time.Hour))
	_ = database.SaveUserProfile(&UserProfile{UserID: 105, FetchedAt: now.Add(-2 * time.Hour)})

	// 6. Banned or high-rep -> EXCLUDED
	_, _, _ = database.GetOrCreateUser(106, "banned", "Banned", "User", 0)
	_ = database.SetUserBanned(106, true)
	_, _, _ = database.GetOrCreateUser(107, "highrep", "High", "Rep", 50)

	candidates, err := database.GetSleeperRescanCandidates(5, now, fastInterval, fastWindow, slowInterval, slowWindow)
	if err != nil {
		t.Fatalf("GetSleeperRescanCandidates failed: %v", err)
	}

	got := make(map[int64]bool)
	for _, u := range candidates {
		got[u.UserID] = true
	}

	if !got[101] || !got[103] {
		t.Errorf("expected users 101 and 103 to be due, got %v", got)
	}
	for _, excluded := range []int64{102, 104, 105, 106, 107} {
		if got[excluded] {
			t.Errorf("expected user %d to be excluded, got %v", excluded, got)
		}
	}
}
