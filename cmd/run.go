package cmd

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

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

		if !service.Interactive() {
			log.Println("[Main] Running as OS background system service...")
			return svc.Run()
		}

		log.Println("[Main] Loading configuration and initializing bot...")
		_, database, b, _, err := openBot(cfgFile)
		if err != nil {
			return err
		}
		defer database.Close()

		log.Println("[Main] Performing database auto-migrations...")
		if err := database.AutoMigrate(); err != nil {
			return fmt.Errorf("failed auto-migrating database schema: %w", err)
		}
		b.SetCfgPath(cfgFile)

		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()

		log.Println("[Main] Starting GoGCBot daemon...")
		return b.Start(ctx)
	},
}

func init() {
	rootCmd.AddCommand(runCmd)
}
