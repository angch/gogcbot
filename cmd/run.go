package cmd

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/angch/gogcbot/pkg/bot"
	svcpkg "github.com/angch/gogcbot/pkg/service"
	"github.com/kardianos/service"
	"github.com/spf13/cobra"
)

var runCmd = &cobra.Command{
	Use:   "run",
	Short: "Start the Telegram moderation bot service",
	RunE: func(cmd *cobra.Command, args []string) error {
		svc, err := svcpkg.GetService(cfgFile)
		if err != nil {
			return err
		}

		if !service.Interactive() && os.Getenv("INVOCATION_ID") == "" {
			log.Println("[Main] Running as OS background system service...")
			return svc.Run()
		}

		log.Println("[Main] Loading configuration and opening database...")
		cfg, database, dbPath, err := openConfigAndDB(cfgFile)
		if err != nil {
			return err
		}

		releaseLock, err := acquireRunLock(dbPath + ".lock")
		if err != nil {
			_ = database.Close()
			return err
		}

		if cfg.TelegramToken == "" {
			releaseLock()
			_ = database.Close()
			return fmt.Errorf("telegram_token is missing in configuration file '%s' (or GOGCBOT_TELEGRAM_TOKEN env variable)", cfgFile)
		}

		log.Println("[Main] Performing database auto-migrations...")
		if err := database.AutoMigrate(); err != nil {
			releaseLock()
			_ = database.Close()
			return fmt.Errorf("failed auto-migrating database schema: %w", err)
		}

		log.Println("[Main] Initializing Telegram Bot engine...")
		b, err := bot.NewBot(cfg, database)
		if err != nil {
			releaseLock()
			_ = database.Close()
			return fmt.Errorf("failed to initialize Telegram bot engine: %w", err)
		}
		b.SetCfgPath(cfgFile)

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		exePath := resolveExecutablePath()
		initialHash, _ := fileSHA256(exePath)
		var restartRequested atomic.Bool
		go watchBinaryAndHUP(ctx, exePath, initialHash, 30*time.Second, func(reason string) {
			log.Printf("[Main] Restart requested (%s), shutting down gracefully...", reason)
			restartRequested.Store(true)
			stop()
		})

		log.Println("[Main] Starting GoGCBot daemon...")
		runErr := b.Start(ctx)
		_ = database.Close()
		releaseLock()

		if restartRequested.Load() {
			if os.Getenv("INVOCATION_ID") != "" {
				// Let systemd Restart=always start the updated binary cleanly.
				return nil
			}
			if exePath != "" {
				log.Printf("[Main] Re-executing %s...", exePath)
				return reexecSelf(exePath)
			}
		}
		return runErr
	},
}

func init() {
	rootCmd.AddCommand(runCmd)
}
