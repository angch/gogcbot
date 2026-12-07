package cmd

import (
	"context"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcquireRunLock_SingleInstance(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "gogcbot.db.lock")
	release, err := acquireRunLock(lockPath)
	if err != nil {
		t.Fatalf("first acquireRunLock failed: %v", err)
	}

	if _, err := acquireRunLock(lockPath); err == nil {
		release()
		t.Fatalf("expected second acquireRunLock to fail while lock is held")
	}

	release()

	release2, err := acquireRunLock(lockPath)
	if err != nil {
		t.Fatalf("expected acquireRunLock to succeed after release: %v", err)
	}
	release2()
}

func TestWatchBinaryAndHUP_DetectsChange(t *testing.T) {
	binPath := filepath.Join(t.TempDir(), "gogcbot-test-bin")
	if err := os.WriteFile(binPath, []byte("binary-v1"), 0o755); err != nil {
		t.Fatalf("write v1: %v", err)
	}
	initialHash, err := fileSHA256(binPath)
	if err != nil {
		t.Fatalf("fileSHA256: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	var triggered atomic.Bool
	reasonCh := make(chan string, 1)
	go watchBinaryAndHUP(ctx, binPath, initialHash, 50*time.Millisecond, func(reason string) {
		triggered.Store(true)
		reasonCh <- reason
	})

	time.Sleep(80 * time.Millisecond)
	if triggered.Load() {
		t.Fatalf("watcher should not trigger before binary changes")
	}

	if err := os.WriteFile(binPath, []byte("binary-v2-updated"), 0o755); err != nil {
		t.Fatalf("write v2: %v", err)
	}

	select {
	case reason := <-reasonCh:
		if reason != "binary updated on disk" {
			t.Fatalf("unexpected restart reason: %q", reason)
		}
	case <-ctx.Done():
		t.Fatalf("timed out waiting for binary change detection")
	}
}
