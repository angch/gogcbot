package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUpsertEnvFile_AndLoadDotEnv(t *testing.T) {
	dir := t.TempDir()
	envPath := filepath.Join(dir, ".env")

	// Seed an initial .env with a comment and an existing key
	initial := "# Custom settings\nOTHER_KEY=keep_me\nTG_API_ID=11111\n"
	if err := os.WriteFile(envPath, []byte(initial), 0o600); err != nil {
		t.Fatalf("seed write failed: %v", err)
	}

	var out bytes.Buffer
	in := strings.NewReader("+60123456789\n")
	if err := runInitEnv(in, &out, envPath, 99999, "abcdef1234567890", "", "custom_session.json"); err != nil {
		t.Fatalf("runInitEnv failed: %v", err)
	}

	info, err := os.Stat(envPath)
	if err != nil {
		t.Fatalf("stat .env failed: %v", err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Errorf("expected .env mode 0600, got %o", perm)
	}

	gotBytes, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read .env failed: %v", err)
	}
	got := string(gotBytes)
	for _, want := range []string{
		"# Custom settings",
		"OTHER_KEY=keep_me",
		"TG_API_ID=99999",
		"TG_API_HASH=abcdef1234567890",
		"TG_PHONE=+60123456789",
		"TG_SESSION=custom_session.json",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("expected %q in .env, got:\n%s", want, got)
		}
	}
	if strings.Contains(got, "TG_API_ID=11111") {
		t.Errorf("expected old TG_API_ID to be replaced, got:\n%s", got)
	}

	// Verify loadDotEnv does not override an already-set environment variable
	t.Setenv("TG_API_ID", "77777")
	t.Setenv("OTHER_KEY", "")
	_ = os.Unsetenv("OTHER_KEY")
	loadDotEnv(envPath)

	if v := os.Getenv("TG_API_ID"); v != "77777" {
		t.Errorf("expected existing TG_API_ID=77777 to be preserved, got %q", v)
	}
	if v := os.Getenv("OTHER_KEY"); v != "keep_me" {
		t.Errorf("expected OTHER_KEY=keep_me to be loaded from .env, got %q", v)
	}
}
