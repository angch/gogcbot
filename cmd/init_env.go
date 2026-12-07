package cmd

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

var (
	initEnvFile    string
	initEnvAPIID   int
	initEnvAPIHash string
	initEnvPhone   string
	initEnvSession string
)

var initEnvCmd = &cobra.Command{
	Use:     "init-env",
	Aliases: []string{"setup-mtproto", "mtproto-env"},
	Short:   "Set up or update MTProto credentials (TG_API_ID, TG_API_HASH, TG_PHONE, TG_SESSION) in .env",
	Long: `Interactively or via flags creates/updates MTProto credentials in a .env file (mode 0600)
while preserving unrelated lines and comments.

Values in .env are loaded automatically by gogcbot commands unless overridden by shell env vars.`,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runInitEnv(cmd.InOrStdin(), cmd.OutOrStdout(), initEnvFile, initEnvAPIID, initEnvAPIHash, initEnvPhone, initEnvSession)
	},
}

func runInitEnv(in io.Reader, out io.Writer, envPath string, apiID int, apiHash, phone, sessionPath string) error {
	if strings.TrimSpace(envPath) == "" {
		envPath = ".env"
	}

	existing := readDotEnvMap(envPath)
	reader := bufio.NewReader(in)

	// Resolve TG_API_ID
	if apiID <= 0 {
		curID := existing["TG_API_ID"]
		if curID == "" {
			curID = os.Getenv("TG_API_ID")
		}
		prompt := "Enter Telegram TG_API_ID (from https://my.telegram.org)"
		if curID != "" {
			prompt = fmt.Sprintf("%s [current: %s, Enter to keep]", prompt, curID)
		}
		fmt.Fprintf(out, "%s: ", prompt)
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return fmt.Errorf("failed reading TG_API_ID: %w", err)
		}
		val := strings.TrimSpace(line)
		if val == "" {
			val = curID
		}
		parsed, pErr := strconv.Atoi(val)
		if pErr != nil || parsed <= 0 {
			return fmt.Errorf("invalid TG_API_ID %q: must be a positive integer", val)
		}
		apiID = parsed
	}

	// Resolve TG_API_HASH
	apiHash = strings.TrimSpace(apiHash)
	if apiHash == "" {
		curHash := existing["TG_API_HASH"]
		if curHash == "" {
			curHash = os.Getenv("TG_API_HASH")
		}
		prompt := "Enter Telegram TG_API_HASH"
		if curHash != "" {
			prompt = fmt.Sprintf("%s [current: %s, Enter to keep]", prompt, maskSecret(curHash))
		}
		fmt.Fprintf(out, "%s: ", prompt)
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return fmt.Errorf("failed reading TG_API_HASH: %w", err)
		}
		val := strings.TrimSpace(line)
		if val == "" {
			val = curHash
		}
		if val == "" {
			return fmt.Errorf("TG_API_HASH cannot be empty")
		}
		apiHash = val
	}

	// Resolve optional TG_PHONE
	phone = strings.TrimSpace(phone)
	if phone == "" {
		curPhone := existing["TG_PHONE"]
		if curPhone == "" {
			curPhone = os.Getenv("TG_PHONE")
		}
		prompt := "Enter TG_PHONE (optional, e.g. +60123456789)"
		if curPhone != "" {
			prompt = fmt.Sprintf("%s [current: %s, Enter to keep]", prompt, curPhone)
		}
		fmt.Fprintf(out, "%s: ", prompt)
		line, err := reader.ReadString('\n')
		if err != nil && err != io.EOF {
			return fmt.Errorf("failed reading TG_PHONE: %w", err)
		}
		val := strings.TrimSpace(line)
		if val == "" {
			val = curPhone
		}
		phone = val
	}

	// Resolve optional TG_SESSION
	sessionPath = strings.TrimSpace(sessionPath)
	if sessionPath == "" {
		if curSess := existing["TG_SESSION"]; curSess != "" {
			sessionPath = curSess
		} else {
			sessionPath = "session_dump.json"
		}
	}

	updates := map[string]string{
		"TG_API_ID":   strconv.Itoa(apiID),
		"TG_API_HASH": apiHash,
		"TG_SESSION":  sessionPath,
	}
	if phone != "" {
		updates["TG_PHONE"] = phone
	}

	if err := upsertEnvFile(envPath, updates); err != nil {
		return err
	}

	fmt.Fprintf(out, "✅ Saved MTProto credentials to %s (mode 0600)\n", envPath)
	return nil
}

func maskSecret(s string) string {
	if len(s) <= 6 {
		return "***"
	}
	return s[:3] + "..." + s[len(s)-3:]
}

func readDotEnvMap(path string) map[string]string {
	res := make(map[string]string)
	data, err := os.ReadFile(path)
	if err != nil {
		return res
	}
	for _, rawLine := range strings.Split(string(data), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		val := strings.TrimSpace(v)
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		if k != "" {
			res[k] = val
		}
	}
	return res
}

// loadDotEnv loads key=value pairs from path into the process environment
// without overwriting variables that are already set.
func loadDotEnv(path string) {
	for k, v := range readDotEnvMap(path) {
		if _, exists := os.LookupEnv(k); !exists && v != "" {
			_ = os.Setenv(k, v)
		}
	}
}

// upsertEnvFile updates existing keys in place (or appends missing ones) atomically with mode 0600.
func upsertEnvFile(path string, updates map[string]string) error {
	for k, v := range updates {
		if strings.ContainsAny(k, "\r\n\x00=") || strings.ContainsAny(v, "\r\n\x00") {
			return fmt.Errorf("invalid control character in env key %q", k)
		}
	}
	var lines []string
	if data, err := os.ReadFile(path); err == nil {
		content := strings.TrimRight(string(data), "\n")
		if content != "" {
			lines = strings.Split(content, "\n")
		}
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("failed reading %s: %w", path, err)
	}

	seen := make(map[string]bool)
	for i, rawLine := range lines {
		trimmed := strings.TrimSpace(rawLine)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		check := strings.TrimPrefix(trimmed, "export ")
		k, _, ok := strings.Cut(check, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		if newVal, wantUpdate := updates[k]; wantUpdate {
			prefix := ""
			if strings.HasPrefix(trimmed, "export ") {
				prefix = "export "
			}
			lines[i] = fmt.Sprintf("%s%s=%s", prefix, k, newVal)
			seen[k] = true
		}
	}

	orderedKeys := []string{"TG_API_ID", "TG_API_HASH", "TG_PHONE", "TG_SESSION"}
	for _, k := range orderedKeys {
		if v, ok := updates[k]; ok && !seen[k] {
			lines = append(lines, fmt.Sprintf("%s=%s", k, v))
			seen[k] = true
		}
	}
	for k, v := range updates {
		if !seen[k] {
			lines = append(lines, fmt.Sprintf("%s=%s", k, v))
		}
	}

	out := strings.Join(lines, "\n") + "\n"
	dir := filepath.Dir(path)
	if dir == "" {
		dir = "."
	}
	tmp, err := os.CreateTemp(dir, ".env.*.tmp")
	if err != nil {
		return fmt.Errorf("failed creating temp file for %s: %w", path, err)
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(out); err != nil {
		tmp.Close()
		_ = os.Remove(tmpName)
		return fmt.Errorf("failed writing temp file for %s: %w", path, err)
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("failed closing temp file for %s: %w", path, err)
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("failed setting permissions on %s: %w", path, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(tmpName)
		return fmt.Errorf("failed renaming temp file to %s: %w", path, err)
	}
	return nil
}

func init() {
	initEnvCmd.Flags().StringVar(&initEnvFile, "env-file", ".env", "Path to .env file to create or update")
	initEnvCmd.Flags().IntVar(&initEnvAPIID, "api-id", 0, "Telegram API ID (TG_API_ID)")
	initEnvCmd.Flags().StringVar(&initEnvAPIHash, "api-hash", "", "Telegram API Hash (TG_API_HASH)")
	initEnvCmd.Flags().StringVar(&initEnvPhone, "phone", "", "Optional Telegram phone number (TG_PHONE)")
	initEnvCmd.Flags().StringVar(&initEnvSession, "session", "", "Optional MTProto session file path (TG_SESSION)")
	rootCmd.AddCommand(initEnvCmd)
}
