package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/angch/gogcbot/pkg/bot"
	"github.com/angch/gogcbot/pkg/config"
	"github.com/angch/gogcbot/pkg/db"
)

func openConfigAndDB(cfgPath string) (*config.Config, *db.DB, string, error) {
	cfg, err := config.LoadConfig(cfgPath)
	if err != nil {
		return nil, nil, "", fmt.Errorf("failed to load configuration from '%s': %w", cfgPath, err)
	}

	dbPath := cfg.DBPath
	if !filepath.IsAbs(dbPath) {
		dbPath = filepath.Join(filepath.Dir(cfgPath), dbPath)
	}

	database, err := db.OpenDB(dbPath)
	if err != nil {
		return nil, nil, "", fmt.Errorf("failed to open database at '%s': %w", dbPath, err)
	}

	return cfg, database, dbPath, nil
}

func openBot(cfgPath string) (*config.Config, *db.DB, *bot.Bot, string, error) {
	cfg, database, dbPath, err := openConfigAndDB(cfgPath)
	if err != nil {
		return nil, nil, nil, "", err
	}

	if cfg.TelegramToken == "" {
		database.Close()
		return nil, nil, nil, "", fmt.Errorf("telegram_token is missing in configuration file '%s' (or GOGCBOT_TELEGRAM_TOKEN env variable)", cfgPath)
	}

	b, err := bot.NewBot(cfg, database)
	if err != nil {
		database.Close()
		return nil, nil, nil, "", fmt.Errorf("failed to initialize Telegram bot engine: %w", err)
	}
	return cfg, database, b, dbPath, nil
}

func writeReportOutput(out io.Writer, outputPath, content, savedLabel string) error {
	if outputPath != "" {
		if err := os.WriteFile(outputPath, []byte(content), 0644); err != nil {
			return fmt.Errorf("failed to write output to '%s': %w", outputPath, err)
		}
		fmt.Fprintf(out, "✅ %s: %s\n", savedLabel, outputPath)
		return nil
	}
	_, _ = fmt.Fprint(out, content)
	return nil
}

func truncateSnippet(s string, maxRunes int, emptyFallback string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	if s == "" {
		return emptyFallback
	}
	runes := []rune(s)
	if len(runes) > maxRunes && maxRunes > 3 {
		return string(runes[:maxRunes-3]) + "..."
	}
	return s
}

func removeLocalFiles(paths []string) int {
	removed := 0
	for _, p := range paths {
		if os.Remove(p) == nil {
			removed++
		}
	}
	return removed
}
