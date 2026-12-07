package cmd

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"time"
)

func resolveExecutablePath() string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil && resolved != "" {
		return resolved
	}
	return exe
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()

	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", err
	}
	if n == 0 {
		return "", io.ErrUnexpectedEOF
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// watchBinaryAndHUP monitors exePath for content changes on each interval tick
// and listens for SIGHUP to trigger a safe graceful restart via onRestart.
func watchBinaryAndHUP(ctx context.Context, exePath, initialHash string, interval time.Duration, onRestart func(reason string)) {
	if interval <= 0 {
		interval = 30 * time.Second
	}
	hupCh, stopHup := notifyHup()
	defer stopHup()

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-hupCh:
			onRestart("received SIGHUP")
			return
		case <-ticker.C:
			if exePath == "" || initialHash == "" {
				continue
			}
			curHash, err := fileSHA256(exePath)
			if err != nil || curHash == "" || curHash == initialHash {
				continue
			}
			// Wait briefly and re-hash to avoid restarting mid-write during a build.
			select {
			case <-ctx.Done():
				return
			case <-time.After(1 * time.Second):
			}
			confirmHash, err := fileSHA256(exePath)
			if err == nil && confirmHash == curHash && confirmHash != initialHash {
				onRestart("binary updated on disk")
				return
			}
		}
	}
}
