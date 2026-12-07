package service

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"

	"github.com/angch/gogcbot/pkg/bot"
	"github.com/angch/gogcbot/pkg/config"
	"github.com/angch/gogcbot/pkg/db"
	"github.com/kardianos/service"
)

type BotProgram struct {
	CfgFile string
	mu      sync.Mutex
	cancel  context.CancelFunc
	bot     *bot.Bot
	db      *db.DB
	done    chan struct{}
}

func NewBotProgram(cfgFile string) *BotProgram {
	return &BotProgram{CfgFile: cfgFile}
}

func (p *BotProgram) Start(s service.Service) error {
	log.Println("[Service] Starting GoGCBot service program...")
	cfg, err := config.LoadConfig(p.CfgFile)
	if err != nil {
		return fmt.Errorf("failed to load config (%s): %w", p.CfgFile, err)
	}

	dbPath := cfg.DBPath
	if !filepath.IsAbs(dbPath) {
		dbPath = filepath.Join(filepath.Dir(p.CfgFile), dbPath)
	}

	database, err := db.OpenDB(dbPath)
	if err != nil {
		return fmt.Errorf("failed to open database (%s): %w", dbPath, err)
	}

	if err := database.AutoMigrate(); err != nil {
		_ = database.Close()
		return fmt.Errorf("database auto-migration failed (%s): %w", dbPath, err)
	}

	b, err := bot.NewBot(cfg, database)
	if err != nil {
		_ = database.Close()
		return fmt.Errorf("failed to initialize bot: %w", err)
	}
	b.SetCfgPath(p.CfgFile)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	p.mu.Lock()
	p.db = database
	p.bot = b
	p.cancel = cancel
	p.done = done
	p.mu.Unlock()

	go func() {
		defer close(done)
		if err := b.Start(ctx); err != nil {
			log.Printf("[Service] Bot engine stopped: %v", err)
		}
	}()
	return nil
}

func (p *BotProgram) Stop(s service.Service) error {
	log.Println("[Service] Stopping GoGCBot service program...")
	p.mu.Lock()
	cancel := p.cancel
	database := p.db
	done := p.done
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
	if database != nil {
		return database.Close()
	}
	return nil
}

func GetService(cfgFile string) (service.Service, error) {
	absCfg, err := filepath.Abs(cfgFile)
	if err != nil {
		absCfg = cfgFile
	}

	execPath, err := os.Executable()
	if err != nil {
		execPath = ""
	} else {
		if absExec, err := filepath.Abs(execPath); err == nil {
			execPath = absExec
		}
	}

	prg := NewBotProgram(absCfg)
	svcConfig := &service.Config{
		Name:        "GoGCBot",
		DisplayName: "GoGCBot Telegram Moderation Service",
		Description: "Telegram Group Moderation & User Reputation Bot Daemon Service",
		Executable:  execPath,
		Arguments:   []string{"run", "--config", absCfg},
		Option: service.KeyValue{
			"WorkingDirectory": filepath.Dir(absCfg),
		},
	}

	svc, err := service.New(prg, svcConfig)
	if err != nil {
		return nil, fmt.Errorf("failed to initialize OS service manager: %w", err)
	}

	return svc, nil
}
