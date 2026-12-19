// Package bot provides the main Telegram bot engine, update processing, and moderation command handlers.
package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/angch/gogcbot/pkg/cleaner"
	"github.com/angch/gogcbot/pkg/config"
	"github.com/angch/gogcbot/pkg/db"
	"github.com/angch/gogcbot/pkg/detector"
	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// Bot wraps the Telegram Bot API client, database connection, retention cleaner, and configuration state.
type Bot struct {
	cfg                  *config.Config
	cfgPath              string
	db                   *db.DB
	api                  *tgbotapi.BotAPI
	cleaner              *cleaner.RetentionCleaner
	detector             *detector.Detector
	botUser              tgbotapi.User
	mu                   sync.RWMutex
	httpClient           *http.Client
	lifecycleCtx         context.Context
	mockChatMemberFunc   func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error)
	mockSendFunc         func(c tgbotapi.Chattable) (tgbotapi.Message, error)
	mockRequestFunc      func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error)
	mockDownloadFileFunc func(fileID string) ([]byte, error)
	banCheckMu           sync.Mutex
	isBanCheckRunning    bool
	bgWg                 sync.WaitGroup
	banRecheckMu         sync.Mutex
	pendingBanRecheck    map[cacheKey]struct{}
	adminCache           ttlBoolCache
	primaryMemberCache   ttlBoolCache
	modGroupCache        ttlBoolCache
	mentionMemberCache   ttlBoolCache
}

type cacheKey struct {
	chatID int64
	userID int64
}

type ttlBoolEntry struct {
	allowed   bool
	expiresAt time.Time
}

// ttlBoolCache is a thread-safe, bounded TTL cache keyed by (chatID, userID).
type ttlBoolCache struct {
	mu      sync.RWMutex
	entries map[cacheKey]ttlBoolEntry
}

const (
	defaultBoolCacheTTL     = 5 * time.Minute
	defaultBoolCacheMaxSize = 2048
)

func (c *ttlBoolCache) get(chatID, userID int64) (bool, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.entries == nil {
		return false, false
	}
	ent, ok := c.entries[cacheKey{chatID: chatID, userID: userID}]
	if !ok || time.Now().After(ent.expiresAt) {
		return false, false
	}
	return ent.allowed, true
}

func (c *ttlBoolCache) set(chatID, userID int64, allowed bool) {
	now := time.Now()
	c.mu.Lock()
	if c.entries == nil {
		c.entries = make(map[cacheKey]ttlBoolEntry)
	} else if len(c.entries) >= defaultBoolCacheMaxSize {
		for k, v := range c.entries {
			if now.After(v.expiresAt) {
				delete(c.entries, k)
			}
		}
		// Enforce a hard upper bound even if all entries are still within TTL.
		if len(c.entries) >= defaultBoolCacheMaxSize {
			toEvict := len(c.entries) - defaultBoolCacheMaxSize + 1
			for k := range c.entries {
				delete(c.entries, k)
				toEvict--
				if toEvict <= 0 {
					break
				}
			}
		}
	}
	c.entries[cacheKey{chatID: chatID, userID: userID}] = ttlBoolEntry{
		allowed:   allowed,
		expiresAt: now.Add(defaultBoolCacheTTL),
	}
	c.mu.Unlock()
}

func (c *ttlBoolCache) invalidate(chatID, userID int64) {
	c.mu.Lock()
	if c.entries != nil {
		delete(c.entries, cacheKey{chatID: chatID, userID: userID})
	}
	c.mu.Unlock()
}

var (
	newBotAPIFunc      = tgbotapi.NewBotAPI
	loginRetryDelay    = 5 * time.Second
	maxLoginRetries    = 6
	globalMockSendFunc func(c tgbotapi.Chattable) (tgbotapi.Message, error)
)

// SetNewBotAPIFuncForTesting overrides the BotAPI constructor for unit testing.
func SetNewBotAPIFuncForTesting(f func(token string) (*tgbotapi.BotAPI, error)) func() {
	orig := newBotAPIFunc
	origDelay := loginRetryDelay
	origRetries := maxLoginRetries
	newBotAPIFunc = f
	loginRetryDelay = 1 * time.Millisecond
	maxLoginRetries = 1
	return func() {
		newBotAPIFunc = orig
		loginRetryDelay = origDelay
		maxLoginRetries = origRetries
	}
}

// SetMockSendFuncForTesting overrides the default Send behavior globally for unit testing.
func SetMockSendFuncForTesting(f func(c tgbotapi.Chattable) (tgbotapi.Message, error)) func() {
	orig := globalMockSendFunc
	globalMockSendFunc = f
	return func() {
		globalMockSendFunc = orig
	}
}

// NewBot initializes a new Bot instance using the provided configuration and database client.
func NewBot(cfg *config.Config, database *db.DB) (*Bot, error) {
	if cfg.TelegramToken == "" {
		return nil, fmt.Errorf("telegram_token is required\n-> Action: Set 'telegram_token' in configuration file or export GOGCBOT_TELEGRAM_TOKEN=\"<token>\"")
	}

	var api *tgbotapi.BotAPI
	var err error

	for attempt := 1; attempt <= maxLoginRetries; attempt++ {
		api, err = newBotAPIFunc(cfg.TelegramToken)
		if err == nil {
			break
		}

		log.Printf("[Bot] Telegram login denied/failed (attempt %d/%d): %v. Sleeping %v before retrying (may have started up too soon)...",
			attempt, maxLoginRetries, err, loginRetryDelay)

		if attempt < maxLoginRetries {
			time.Sleep(loginRetryDelay)
		}
	}

	if err != nil {
		return nil, fmt.Errorf("failed to authenticate Telegram Bot API after %d attempts: %w\n-> Action: Check your Telegram Bot Token with @BotFather and ensure active internet connectivity", maxLoginRetries, err)
	}
	if api == nil {
		return nil, fmt.Errorf("failed to authenticate Telegram Bot API after %d attempts: nil API client", maxLoginRetries)
	}

	// Enable debug mode for tgbotapi to log raw HTTP Telegram API calls & responses
	if cfg.LogLevel == "debug" || cfg.LogLevel == "" {
		api.Debug = true
	}

	log.Printf("[Bot] Authorized on account %s (ID: %d)", api.Self.UserName, api.Self.ID)

	// If super admin ID is not set in config, attempt fallback to bot user ID or log warning
	if cfg.SuperAdminID == 0 {
		log.Printf("[Bot] WARNING: super_admin_id is not specified in config. You can set it using /setsuperadmin or updating config.yaml")
	}

	rc := cleaner.NewRetentionCleaner(database, cfg.CleanupIntervalHr)

	det := BuildDetector(cfg, database)

	if database != nil && len(cfg.AutoFlag.BlockedKeywords) > 0 {
		_ = database.SyncSpamSnippets(cfg.AutoFlag.BlockedKeywords)
	}

	b := &Bot{
		cfg:        cfg,
		cfgPath:    "config.yaml",
		db:         database,
		api:        api,
		cleaner:    rc,
		detector:   det,
		botUser:    api.Self,
		httpClient: &http.Client{Timeout: 10 * time.Second},
	}

	return b, nil
}

func sanitizeChattable(c tgbotapi.Chattable) tgbotapi.Chattable {
	switch v := c.(type) {
	case tgbotapi.MessageConfig:
		v.Text = strings.ToValidUTF8(v.Text, "")
		return v
	case *tgbotapi.MessageConfig:
		v.Text = strings.ToValidUTF8(v.Text, "")
		return v
	case tgbotapi.EditMessageTextConfig:
		v.Text = strings.ToValidUTF8(v.Text, "")
		return v
	case *tgbotapi.EditMessageTextConfig:
		v.Text = strings.ToValidUTF8(v.Text, "")
		return v
	case tgbotapi.EditMessageCaptionConfig:
		v.Caption = strings.ToValidUTF8(v.Caption, "")
		return v
	case *tgbotapi.EditMessageCaptionConfig:
		v.Caption = strings.ToValidUTF8(v.Caption, "")
		return v
	case tgbotapi.PhotoConfig:
		v.Caption = strings.ToValidUTF8(v.Caption, "")
		return v
	case *tgbotapi.PhotoConfig:
		v.Caption = strings.ToValidUTF8(v.Caption, "")
		return v
	case tgbotapi.DocumentConfig:
		v.Caption = strings.ToValidUTF8(v.Caption, "")
		return v
	case *tgbotapi.DocumentConfig:
		v.Caption = strings.ToValidUTF8(v.Caption, "")
		return v
	default:
		return c
	}
}

// Send wraps b.api.Send to echo all outgoing Telegram API message calls to standard logs for debugging.
func (b *Bot) Send(c tgbotapi.Chattable) (tgbotapi.Message, error) {
	c = sanitizeChattable(c)
	log.Printf("[Telegram API Call] Send -> Payload: %#v", c)
	if b.mockSendFunc != nil {
		return b.mockSendFunc(c)
	}
	if globalMockSendFunc != nil {
		return globalMockSendFunc(c)
	}
	if b.api == nil {
		return tgbotapi.Message{}, nil
	}
	msg, err := b.api.Send(c)
	if err != nil {
		log.Printf("[Telegram API Error] Send failed: %v", err)
	} else {
		log.Printf("[Telegram API Response] Send success -> MessageID: %d in ChatID: %d", msg.MessageID, msg.Chat.ID)
	}
	return msg, err
}

// Request wraps b.api.Request to echo all outgoing Telegram API request calls to standard logs for debugging.
func (b *Bot) Request(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error) {
	c = sanitizeChattable(c)
	log.Printf("[Telegram API Call] Request -> Payload: %#v", c)
	if b.mockRequestFunc != nil {
		return b.mockRequestFunc(c)
	}
	if b.api == nil {
		return &tgbotapi.APIResponse{Ok: true}, nil
	}
	resp, err := b.api.Request(c)
	if err != nil {
		log.Printf("[Telegram API Error] Request failed: %v", err)
	} else if resp != nil {
		log.Printf("[Telegram API Response] Request success -> Ok: %t, Description: %s", resp.Ok, resp.Description)
	}
	return resp, err
}

// SetMockChatMemberFunc sets a mock callback for GetChatMember for testing.
func (b *Bot) SetMockChatMemberFunc(f func(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error)) {
	b.mockChatMemberFunc = f
}

// SetMockSendFunc sets a mock callback for Send for testing.
func (b *Bot) SetMockSendFunc(f func(c tgbotapi.Chattable) (tgbotapi.Message, error)) {
	b.mockSendFunc = f
}

// SetMockRequestFunc sets a mock callback for Request (e.g. DeleteMessage, RestrictChatMember) for testing.
func (b *Bot) SetMockRequestFunc(f func(c tgbotapi.Chattable) (*tgbotapi.APIResponse, error)) {
	b.mockRequestFunc = f
}

// SetMockDownloadFileFunc sets a mock callback for downloading Telegram file bytes by fileID for testing.
func (b *Bot) SetMockDownloadFileFunc(f func(fileID string) ([]byte, error)) {
	b.mockDownloadFileFunc = f
}

// DownloadProfilePhoto downloads the user's profile photo bytes (preferring PhotoFileID, falling back to PhotoSmallFileID).
func (b *Bot) DownloadProfilePhoto(profile *db.UserProfile) ([]byte, error) {
	if profile == nil {
		return nil, fmt.Errorf("profile is nil")
	}
	fileID := profile.PhotoFileID
	if fileID == "" {
		fileID = profile.PhotoSmallFileID
	}
	if fileID == "" {
		return nil, fmt.Errorf("profile has no photo file ID")
	}

	if b.mockDownloadFileFunc != nil {
		return b.mockDownloadFileFunc(fileID)
	}
	if b.api == nil {
		return nil, fmt.Errorf("bot api is not initialized")
	}

	directURL, err := b.api.GetFileDirectURL(fileID)
	if err != nil {
		return nil, fmt.Errorf("failed to get direct URL for file %s: %w", fileID, err)
	}

	client := b.getHTTPClient()
	req, err := http.NewRequestWithContext(b.getLifecycleCtx(), http.MethodGet, directURL, nil)
	if err != nil {
		return nil, fmt.Errorf("failed to create profile photo request: %w", err)
	}
	resp, err := client.Do(req)
	if err != nil || resp == nil {
		return nil, fmt.Errorf("failed to download profile photo: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected HTTP status downloading profile photo: %d", resp.StatusCode)
	}

	const maxPhotoBytes = 5 << 20 // 5 MiB
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPhotoBytes))
	if err != nil {
		return nil, fmt.Errorf("failed to read profile photo body: %w", err)
	}
	return data, nil
}

// GetStickerDirectURL returns the direct Telegram CDN download URL for a sticker file ID.
// This allows downloading sticker image files for multimodal / vision LLM content inspection.
func (b *Bot) GetStickerDirectURL(fileID string) (string, error) {
	if fileID == "" {
		return "", fmt.Errorf("fileID cannot be empty")
	}
	if b.api == nil {
		return "", fmt.Errorf("bot api is not initialized")
	}
	return b.api.GetFileDirectURL(fileID)
}

// SendMessageOptions holds configuration options for sending messages via Bot.
type SendMessageOptions struct {
	ParseMode           string
	DisableNotification bool
	ReplyToMessageID    int
}

// SendMessage sends a text message to the specified chat/group ID.
// It supports Markdown, HTML, and Plain text formatting. When ParseMode is Markdown (or empty),
// it automatically falls back to plain text if the Telegram API rejects the markdown syntax.
// Long messages exceeding 4000 characters are automatically split into chunks and sent sequentially.
func (b *Bot) SendMessage(chatID int64, text string, opts SendMessageOptions) ([]tgbotapi.Message, error) {
	text = strings.ToValidUTF8(text, "")
	if strings.TrimSpace(text) == "" {
		return nil, fmt.Errorf("message text cannot be empty")
	}

	runes := []rune(text)
	const maxRunes = 4000
	var chunks []string

	for len(runes) > maxRunes {
		sub := string(runes[:maxRunes])
		splitIdx := strings.LastIndex(sub, "\n")
		var chunk string
		if splitIdx != -1 {
			chunk = sub[:splitIdx]
			runes = runes[len([]rune(chunk))+1:]
		} else {
			chunk = sub
			runes = runes[maxRunes:]
		}
		chunks = append(chunks, chunk)
	}
	if len(runes) > 0 {
		chunks = append(chunks, string(runes))
	}

	var sentMsgs []tgbotapi.Message

	for i, chunk := range chunks {
		msg := tgbotapi.NewMessage(chatID, chunk)
		msg.DisableNotification = opts.DisableNotification
		if i == 0 && opts.ReplyToMessageID > 0 {
			msg.ReplyToMessageID = opts.ReplyToMessageID
		}

		pm := strings.ToLower(opts.ParseMode)
		switch pm {
		case "html":
			msg.ParseMode = tgbotapi.ModeHTML
		case "markdownv2":
			msg.ParseMode = tgbotapi.ModeMarkdownV2
		case "plain", "none", "text":
			msg.ParseMode = ""
		case "markdown", "":
			msg.ParseMode = tgbotapi.ModeMarkdown
		default:
			msg.ParseMode = opts.ParseMode
		}

		sentMsg, err := b.Send(msg)
		if err != nil && (pm == "markdown" || pm == "" || opts.ParseMode == tgbotapi.ModeMarkdown) {
			log.Printf("[Bot] Markdown send failed for chat %d (%v), retrying as plain text...", chatID, err)
			msg.ParseMode = ""
			sentMsg, err = b.Send(msg)
		}

		if err != nil {
			return sentMsgs, fmt.Errorf("failed to send message to chat %d: %w", chatID, err)
		}

		if b.db != nil {
			_ = b.db.SaveMessage(&db.Message{
				ChatID:    chatID,
				MessageID: sentMsg.MessageID,
				UserID:    b.botUser.ID,
				Text:      chunk,
				CreatedAt: time.Now(),
			})
		}

		sentMsgs = append(sentMsgs, sentMsg)
	}

	return sentMsgs, nil
}

// TryStartBanCheck attempts to acquire the lock for running a background ban check. Returns true if acquired.
func (b *Bot) TryStartBanCheck() bool {
	b.banCheckMu.Lock()
	defer b.banCheckMu.Unlock()
	if b.isBanCheckRunning {
		return false
	}
	b.isBanCheckRunning = true
	return true
}

// FinishBanCheck releases the running ban check lock.
func (b *Bot) FinishBanCheck() {
	b.banCheckMu.Lock()
	defer b.banCheckMu.Unlock()
	b.isBanCheckRunning = false
}

// GetChatMember wraps b.api.GetChatMember to echo chat member query calls to standard logs for debugging.
func (b *Bot) GetChatMember(config tgbotapi.GetChatMemberConfig) (tgbotapi.ChatMember, error) {
	log.Printf("[Telegram API Call] GetChatMember -> ChatID: %d | UserID: %d", config.ChatID, config.UserID)
	if b.mockChatMemberFunc != nil {
		return b.mockChatMemberFunc(config)
	}
	if b.api == nil {
		if config.UserID < 0 || config.UserID == 404 || config.UserID == 999999 {
			return tgbotapi.ChatMember{Status: "left"}, nil
		}
		return tgbotapi.ChatMember{Status: "member"}, nil
	}
	cm, err := b.api.GetChatMember(config)
	if err != nil {
		log.Printf("[Telegram API Error] GetChatMember failed: %v", err)
	} else {
		log.Printf("[Telegram API Response] GetChatMember success -> UserID: %d, Status: %s", cm.User.ID, cm.Status)
	}
	return cm, err
}

// GetChat wraps b.api.GetChat to echo chat / user query calls to standard logs for debugging.
func (b *Bot) GetChat(config tgbotapi.ChatInfoConfig) (tgbotapi.Chat, error) {
	log.Printf("[Telegram API Call] GetChat -> ChatID: %d", config.ChatID)
	if b.api == nil {
		if config.ChatID < 0 || config.ChatID == 404 || config.ChatID == 999999 {
			//lint:ignore ST1005 matches Telegram API error literal
			return tgbotapi.Chat{}, fmt.Errorf("Bad Request: chat not found") //nolint:staticcheck // matches Telegram API error literal
		}
		mockBio := "Mock bio description"
		mockUsername := "mockuser"
		mockFirstName := "Mock"
		mockLastName := "User"
		if b.db != nil {
			if existing, err := b.db.GetUserProfile(config.ChatID); err == nil && existing != nil {
				mockBio = existing.Bio
				mockUsername = existing.Username
				mockFirstName = existing.FirstName
				mockLastName = existing.LastName
			}
		}
		return tgbotapi.Chat{
			ID:        config.ChatID,
			Type:      "private",
			FirstName: mockFirstName,
			LastName:  mockLastName,
			UserName:  mockUsername,
			Bio:       mockBio,
		}, nil
	}
	chat, err := b.api.GetChat(config)
	if err != nil {
		log.Printf("[Telegram API Error] GetChat failed for %d: %v", config.ChatID, err)
	} else {
		log.Printf("[Telegram API Response] GetChat success -> ID: %d, UserName: @%s, Bio: %q", chat.ID, chat.UserName, chat.Bio)
	}
	return chat, err
}

// TelegramChatFullInfo represents the Telegram Bot API 7.0+ ChatFullInfo response object.
type TelegramChatFullInfo struct {
	ID                       int64  `json:"id"`
	Type                     string `json:"type"`
	Title                    string `json:"title,omitempty"`
	Username                 string `json:"username,omitempty"`
	FirstName                string `json:"first_name,omitempty"`
	LastName                 string `json:"last_name,omitempty"`
	Bio                      string `json:"bio,omitempty"`
	Description              string `json:"description,omitempty"`
	HasPrivateForwards       bool   `json:"has_private_forwards,omitempty"`
	IsPremium                bool   `json:"is_premium,omitempty"`
	EmojiStatusCustomEmojiID string `json:"emoji_status_custom_emoji_id,omitempty"`
	PersonalChat             *struct {
		ID       int64  `json:"id"`
		Title    string `json:"title"`
		Username string `json:"username"`
		Type     string `json:"type"`
	} `json:"personal_chat,omitempty"`
	BusinessIntro *struct {
		Title   string `json:"title"`
		Message string `json:"message"`
	} `json:"business_intro,omitempty"`
	Photo *struct {
		SmallFileID       string `json:"small_file_id"`
		SmallFileUniqueID string `json:"small_file_unique_id"`
		BigFileID         string `json:"big_file_id"`
		BigFileUniqueID   string `json:"big_file_unique_id"`
	} `json:"photo,omitempty"`
}

// GetChatFullInfo queries Telegram's getChat API for a user's private chat and returns the full ChatFullInfo including personal_chat.
func (b *Bot) GetChatFullInfo(userID int64) (*TelegramChatFullInfo, string, error) {
	log.Printf("[Telegram API Call] GetChatFullInfo (getChat) -> UserID: %d", userID)
	if b.api == nil {
		// Mock handling for unit testing
		chat, err := b.GetChat(tgbotapi.ChatInfoConfig{ChatConfig: tgbotapi.ChatConfig{ChatID: userID}})
		if err != nil {
			return nil, "", err
		}
		info := &TelegramChatFullInfo{
			ID:                 chat.ID,
			Type:               chat.Type,
			Username:           chat.UserName,
			FirstName:          chat.FirstName,
			LastName:           chat.LastName,
			Bio:                chat.Bio,
			Description:        chat.Description,
			HasPrivateForwards: chat.HasPrivateForwards,
		}
		return info, "", nil
	}

	resp, err := b.api.Request(tgbotapi.ChatInfoConfig{
		ChatConfig: tgbotapi.ChatConfig{
			ChatID: userID,
		},
	})
	if err != nil {
		log.Printf("[Telegram API Error] getChat failed for %d: %v", userID, err)
		return nil, "", err
	}
	if !resp.Ok {
		log.Printf("[Telegram API Error] getChat not ok for %d: %s (code %d)", userID, resp.Description, resp.ErrorCode)
		return nil, "", fmt.Errorf("telegram API error %d: %s", resp.ErrorCode, resp.Description)
	}

	rawJSON := string(resp.Result)
	var fullInfo TelegramChatFullInfo
	if err := json.Unmarshal(resp.Result, &fullInfo); err != nil {
		log.Printf("[Telegram API Error] Failed to unmarshal ChatFullInfo for %d: %v", userID, err)
		return nil, rawJSON, err
	}

	log.Printf("[Telegram API Response] getChat success -> ID: %d, UserName: @%s, Bio: %q, PersonalChat: %+v",
		fullInfo.ID, fullInfo.Username, fullInfo.Bio, fullInfo.PersonalChat)

	return &fullInfo, rawJSON, nil
}

// GetUserProfilePhotos wraps b.api.GetUserProfilePhotos to echo query calls to standard logs for debugging.
func (b *Bot) GetUserProfilePhotos(config tgbotapi.UserProfilePhotosConfig) (tgbotapi.UserProfilePhotos, error) {
	log.Printf("[Telegram API Call] GetUserProfilePhotos -> UserID: %d, Offset: %d, Limit: %d", config.UserID, config.Offset, config.Limit)
	if b.api == nil {
		if config.UserID < 0 || config.UserID == 404 || config.UserID == 999999 {
			//lint:ignore ST1005 matches Telegram API error literal
			return tgbotapi.UserProfilePhotos{}, fmt.Errorf("Bad Request: user not found") //nolint:staticcheck // matches Telegram API error literal
		}
		return tgbotapi.UserProfilePhotos{
			TotalCount: 1,
			Photos: [][]tgbotapi.PhotoSize{
				{
					{FileID: "mock_small_file_id", FileUniqueID: "mock_small_unique_id", Width: 160, Height: 160, FileSize: 1024},
					{FileID: "mock_big_file_id", FileUniqueID: "mock_big_unique_id", Width: 640, Height: 640, FileSize: 4096},
				},
			},
		}, nil
	}
	photos, err := b.api.GetUserProfilePhotos(config)
	if err != nil {
		log.Printf("[Telegram API Error] GetUserProfilePhotos failed for %d: %v", config.UserID, err)
	} else {
		log.Printf("[Telegram API Response] GetUserProfilePhotos success -> UserID: %d, TotalCount: %d", config.UserID, photos.TotalCount)
	}
	return photos, err
}

// FetchUserProfile retrieves the latest profile (bio, personal_chat channel, profile picture) for a user from Telegram API and saves it to user_profiles table.
// If the profile cannot be found on Telegram, it is saved with NotFound = true so subsequent backfills skip it.
func (b *Bot) FetchUserProfile(userID int64) (*db.UserProfile, error) {
	if userID == 0 {
		return nil, fmt.Errorf("invalid user ID 0")
	}

	profile := &db.UserProfile{
		UserID:    userID,
		FetchedAt: time.Now(),
	}

	// 1 & 2. Fetch ChatFullInfo and UserProfilePhotos concurrently
	var (
		fullInfo  *TelegramChatFullInfo
		rawJSON   string
		errChat   error
		photos    tgbotapi.UserProfilePhotos
		errPhotos error
		wg        sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		fullInfo, rawJSON, errChat = b.GetChatFullInfo(userID)
	}()
	go func() {
		defer wg.Done()
		photos, errPhotos = b.GetUserProfilePhotos(tgbotapi.UserProfilePhotosConfig{
			UserID: userID,
			Offset: 0,
			Limit:  1,
		})
	}()
	wg.Wait()

	if errChat == nil && fullInfo != nil {
		profile.Username = fullInfo.Username
		profile.FirstName = fullInfo.FirstName
		profile.LastName = fullInfo.LastName
		profile.Bio = fullInfo.Bio
		profile.HasPrivateForwards = fullInfo.HasPrivateForwards
		profile.RawJSON = rawJSON
		if fullInfo.IsPremium {
			profile.IsPremium = true
		}

		if fullInfo.Description != "" && profile.Bio == "" {
			profile.Bio = fullInfo.Description
		}
		if fullInfo.PersonalChat != nil {
			profile.PersonalChatTitle = fullInfo.PersonalChat.Title
			profile.PersonalChatUsername = fullInfo.PersonalChat.Username
		}
		if fullInfo.BusinessIntro != nil {
			intro := fullInfo.BusinessIntro.Title
			if fullInfo.BusinessIntro.Message != "" {
				if intro != "" {
					intro += " - " + fullInfo.BusinessIntro.Message
				} else {
					intro = fullInfo.BusinessIntro.Message
				}
			}
			profile.BusinessIntro = intro
		}
		if fullInfo.Photo != nil {
			profile.HasPhoto = true
			profile.PhotoSmallFileID = fullInfo.Photo.SmallFileID
			profile.PhotoSmallFileUniqueID = fullInfo.Photo.SmallFileUniqueID
			profile.PhotoFileID = fullInfo.Photo.BigFileID
			profile.PhotoFileUniqueID = fullInfo.Photo.BigFileUniqueID
		}
	} else {
		log.Printf("[Bot] Warning: GetChatFullInfo failed for user %d: %v", userID, errChat)
	}

	if errPhotos == nil {
		profile.PhotoCount = photos.TotalCount
		if photos.TotalCount > 0 && len(photos.Photos) > 0 && len(photos.Photos[0]) > 0 {
			profile.HasPhoto = true
			sizes := photos.Photos[0]
			if profile.PhotoSmallFileID == "" {
				profile.PhotoSmallFileID = sizes[0].FileID
				profile.PhotoSmallFileUniqueID = sizes[0].FileUniqueID
			}
			largest := sizes[len(sizes)-1]
			if profile.PhotoFileID == "" || profile.PhotoFileID == profile.PhotoSmallFileID {
				profile.PhotoFileID = largest.FileID
				profile.PhotoFileUniqueID = largest.FileUniqueID
			}
		}
	} else {
		log.Printf("[Bot] Warning: GetUserProfilePhotos failed for user %d: %v", userID, errPhotos)
	}

	// Fallback names/username/language from DB user record if Telegram GetChat failed
	if dbUser, err := b.db.GetUserByID(userID); err == nil && dbUser != nil {
		if errChat != nil {
			if profile.Username == "" {
				profile.Username = dbUser.Username
			}
			if profile.FirstName == "" {
				profile.FirstName = dbUser.FirstName
			}
			if profile.LastName == "" {
				profile.LastName = dbUser.LastName
			}
		}
		if profile.LanguageCode == "" {
			profile.LanguageCode = dbUser.LanguageCode
		}
		if !profile.IsPremium {
			profile.IsPremium = dbUser.IsPremium
		}
	}

	// Fallback to existing cached profile in DB when GetChatFullInfo failed,
	// or when the cached profile was just populated (<10s, e.g. rapid re-checks/tests),
	// so cleared bios or unlinked channels are still reflected over time.
	existing, existErr := b.db.GetUserProfile(userID)
	if existErr == nil && existing != nil && (errChat != nil || time.Since(existing.FetchedAt) < 10*time.Second) {
		if profile.Bio == "" {
			profile.Bio = existing.Bio
		}
		if profile.PersonalChatTitle == "" {
			profile.PersonalChatTitle = existing.PersonalChatTitle
		}
		if profile.PersonalChatUsername == "" {
			profile.PersonalChatUsername = existing.PersonalChatUsername
		}
		if profile.BusinessIntro == "" {
			profile.BusinessIntro = existing.BusinessIntro
		}
		if profile.LanguageCode == "" {
			profile.LanguageCode = existing.LanguageCode
		}
		if !profile.IsPremium {
			profile.IsPremium = existing.IsPremium
		}
		if !profile.HasPrivateForwards {
			profile.HasPrivateForwards = existing.HasPrivateForwards
		}
	}

	if errChat != nil && errPhotos != nil {
		// If we already have a cached profile in DB with bio/photo, return it rather than overwriting with empty
		if existErr == nil && existing != nil && (existing.Bio != "" || existing.PersonalChatTitle != "" || existing.BusinessIntro != "" || existing.HasPhoto) {
			return existing, fmt.Errorf("user profile not found on Telegram: returning cached profile (chat err: %v, photos err: %v)", errChat, errPhotos)
		}
		profile.NotFound = true
		if saveErr := b.db.SaveUserProfile(profile); saveErr != nil {
			log.Printf("[Bot] Warning: failed to save not_found user profile for %d: %v", userID, saveErr)
		}
		return profile, fmt.Errorf("user profile not found on Telegram (chat err: %v, photos err: %v)", errChat, errPhotos)
	}

	profile.NotFound = false
	if err := b.db.SaveUserProfile(profile); err != nil {
		return profile, fmt.Errorf("failed to save user profile to database: %w", err)
	}

	return profile, nil
}

// BackfillUserProfiles iterates over tracked users and fetches their latest profile from Telegram API with rate limiting.
func (b *Bot) BackfillUserProfiles(ctx context.Context, delay time.Duration, force bool, progressCb func(current, total int, user *db.User, profile *db.UserProfile, err error)) (int, int, error) {
	var users []db.User
	var err error

	if force {
		users, err = b.db.GetAllUsers(0)
	} else {
		users, err = b.db.GetUsersWithoutProfile(0)
	}
	if err != nil {
		return 0, 0, fmt.Errorf("failed to query users for profile backfill: %w", err)
	}

	if delay <= 0 {
		delay = 100 * time.Millisecond
	}

	total := len(users)
	successCount := 0
	errorCount := 0

	for i, u := range users {
		select {
		case <-ctx.Done():
			return successCount, errorCount, ctx.Err()
		default:
		}

		profile, err := b.FetchUserProfile(u.UserID)
		if err != nil {
			errorCount++
			if profile != nil && profile.NotFound {
				log.Printf("[Profile Backfill] (%d/%d) User %d (@%s) not found on Telegram (marked as not found)", i+1, total, u.UserID, u.Username)
			} else {
				log.Printf("[Profile Backfill] (%d/%d) Error fetching user %d (@%s): %v", i+1, total, u.UserID, u.Username, err)
			}
		} else {
			successCount++
			log.Printf("[Profile Backfill] (%d/%d) Fetched user %d (@%s) -> Bio: %q, Photos: %d", i+1, total, u.UserID, u.Username, profile.Bio, profile.PhotoCount)
		}

		if progressCb != nil {
			userCopy := u
			progressCb(i+1, total, &userCopy, profile, err)
		}

		if i < total-1 {
			timer := time.NewTimer(delay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return successCount, errorCount, ctx.Err()
			case <-timer.C:
			}
		}
	}

	return successCount, errorCount, nil
}

func (b *Bot) SetCfgPath(path string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if path != "" {
		b.cfgPath = path
	}
}

func (b *Bot) SaveConfig() error {
	b.mu.Lock()
	defer b.mu.Unlock()
	path := b.cfgPath
	if path == "" {
		path = "config.yaml"
	}
	return config.SaveConfig(path, b.cfg)
}

func (b *Bot) Start(ctx context.Context) error {
	b.mu.Lock()
	b.lifecycleCtx = ctx
	b.mu.Unlock()

	// Start background maintenance and moderation workers.
	b.bgWg.Add(5)
	go func() {
		defer b.bgWg.Done()
		b.watchJoinDeletes(ctx)
	}()
	go func() {
		defer b.bgWg.Done()
		b.cleaner.Start(ctx)
	}()
	go func() {
		defer b.bgWg.Done()
		b.StartSleeperRescanLoop(ctx)
	}()
	go func() {
		defer b.bgWg.Done()
		b.StartJoinMessageCleanupLoop(ctx)
	}()
	go func() {
		defer b.bgWg.Done()
		b.StartPhotoCacheLoop(ctx)
	}()

	u := tgbotapi.NewUpdate(0)
	u.Timeout = 60
	u.AllowedUpdates = []string{"message", "edited_message", "channel_post", "edited_channel_post", "callback_query", "chat_member", "my_chat_member", "chat_join_request"}

	updates := b.pollUpdates(ctx, u)

	log.Println("[Bot] Started listening for Telegram updates...")

	for {
		select {
		case <-ctx.Done():
			log.Println("[Bot] Stopping update handler (context done)...")
			b.bgWg.Wait()
			return nil
		case update, ok := <-updates:
			if !ok {
				log.Println("[Bot] Updates channel closed.")
				b.bgWg.Wait()
				return nil
			}
			b.handleTelegramUpdate(update)
		}
	}
}

func (b *Bot) API() *tgbotapi.BotAPI {
	return b.api
}

func (b *Bot) Config() *config.Config {
	return b.cfg
}

func (b *Bot) superAdminID() int64 {
	b.mu.RLock()
	id := b.cfg.SuperAdminID
	b.mu.RUnlock()
	return id
}

func (b *Bot) moderationGroupID() int64 {
	b.mu.RLock()
	id := b.cfg.ModerationGroupID
	b.mu.RUnlock()
	return id
}

func (b *Bot) DB() *db.DB {
	return b.db
}

func (b *Bot) BotUser() tgbotapi.User {
	return b.botUser
}

func (b *Bot) Detector() *detector.Detector {
	b.mu.RLock()
	det := b.detector
	b.mu.RUnlock()
	if det != nil {
		return det
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	if b.detector == nil {
		b.detector = BuildDetector(b.cfg, b.db)
	}
	return b.detector
}

func (b *Bot) getHTTPClient() *http.Client {
	b.mu.RLock()
	c := b.httpClient
	b.mu.RUnlock()
	if c != nil {
		return c
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.httpClient == nil {
		b.httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return b.httpClient
}

func (b *Bot) getLifecycleCtx() context.Context {
	b.mu.RLock()
	ctx := b.lifecycleCtx
	b.mu.RUnlock()
	if ctx != nil {
		return ctx
	}
	return context.Background()
}

// RefreshDetector rebuilds the detector pipeline (retraining statistical_profile from DB).
func (b *Bot) RefreshDetector() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.detector = BuildDetector(b.cfg, b.db)
}

// ValidateRulesAgainstHighRepUsers validates all registered detector rules against users with reputation > minRep (default 40).
func (b *Bot) ValidateRulesAgainstHighRepUsers(minRep int) ([]detector.RuleMatchViolation, error) {
	if b.db == nil {
		return nil, fmt.Errorf("bot database is nil")
	}
	return b.Detector().ValidateAgainstHighRepUsers(b.db, minRep)
}

// ValidateRulesAgainstKnownData validates all registered detector rules against known good and bad datasets.
func (b *Bot) ValidateRulesAgainstKnownData() (*detector.KnownDataValidationReport, error) {
	if b.db == nil {
		return nil, fmt.Errorf("bot database is nil")
	}
	return b.Detector().ValidateAgainstKnownGoodAndBad(b.db)
}

// BuildDetector constructs and registers all enabled triggers configured in Config.
func BuildDetector(cfg *config.Config, database *db.DB) *detector.Detector {
	det := detector.NewDetector()
	if cfg == nil || !cfg.Detector.Enabled {
		return det
	}

	if cfg.Detector.ProxyHiring.Enabled && database != nil {
		snippets, err := database.GetAllSpamSnippets()
		if err != nil {
			log.Printf("[Proxy Hiring] Could not load signal data: %v", err)
		} else if matcher := detector.NewProxyHiringMatcher(snippets); matcher.Ready() {
			det.SetProxyHiringMatcher(matcher)
			log.Println("[Proxy Hiring] Loaded structured signal data")
		} else {
			log.Println("[Proxy Hiring] Signal data is incomplete")
		}
	}

	if cfg.Detector.NewUserCJK.Enabled {
		det.RegisterTrigger(detector.NewNewUserCJKTrigger(cfg.Detector.NewUserCJK))
	}

	if cfg.Detector.NewUserRussian.Enabled {
		det.RegisterTrigger(detector.NewNewUserRussianTrigger(cfg.Detector.NewUserRussian))
	}

	if cfg.Detector.NewUserSpamBio.Enabled {
		spamBioCfg := cfg.Detector.NewUserSpamBio
		var kws []string
		kws = append(kws, cfg.AutoFlag.BlockedKeywords...)
		if database != nil {
			dbKws, _ := database.GetSpamSnippetStrings()
			kws = append(kws, dbKws...)
		}
		det.RegisterTrigger(detector.NewNewUserSpamBioTriggerWithKeywords(spamBioCfg, kws...))
	}

	if cfg.Detector.RedPacketName.Enabled {
		det.RegisterTrigger(detector.NewRedPacketNameTrigger(cfg.Detector.RedPacketName))
	}

	if cfg.Detector.UsernameAnomaly.Enabled {
		det.RegisterTrigger(detector.NewUsernameAnomalyTrigger(cfg.Detector.UsernameAnomaly))
	}

	if cfg.Detector.ProfileNameKeywordBan.Enabled {
		pnCfg := cfg.Detector.ProfileNameKeywordBan
		if database != nil {
			if snippets, err := database.GetAllSpamSnippets(); err == nil {
				for _, s := range snippets {
					if s.Category == "zero_tolerance" && strings.TrimSpace(s.Snippet) != "" {
						pnCfg.ZeroToleranceKeywords = append(pnCfg.ZeroToleranceKeywords, s.Snippet)
					}
				}
			}
		}
		det.RegisterTrigger(detector.NewProfileNameKeywordBanTrigger(pnCfg))
	}

	if cfg.Detector.NonsenseBio.Enabled {
		det.RegisterTrigger(detector.NewNonsenseBioTrigger(cfg.Detector.NonsenseBio))
	}

	if cfg.Detector.SecondaryGroup.Enabled {
		det.RegisterTrigger(detector.NewSecondaryGroupTrigger(cfg.Detector.SecondaryGroup))
	}

	if cfg.Detector.CustomSticker.Enabled {
		det.RegisterTrigger(detector.NewCustomStickerTrigger(cfg.Detector.CustomSticker))
	}

	if cfg.Detector.NewUserMention.Enabled {
		det.RegisterTrigger(detector.NewNewUserMentionTrigger(cfg.Detector.NewUserMention))
	}

	if cfg.Detector.StatisticalProfile.Enabled && database != nil {
		if model := trainStatisticalProfileModelFromDB(database, cfg.Detector.StatisticalProfile.MinDF); model != nil {
			det.RegisterTrigger(detector.NewStatisticalProfileTrigger(cfg.Detector.StatisticalProfile, model))
		}
	}

	if cfg.Detector.ProfileRisk.Enabled {
		det.RegisterFallbackTrigger(detector.NewProfileRiskTrigger(cfg.Detector.ProfileRisk))
	}

	return det
}

func trainStatisticalProfileModelFromDB(database *db.DB, minDF int) *detector.StatisticalProfileModel {
	photoByUID := make(map[int64]*detector.PhotoAnalysis)
	if cached, err := database.ListCachedPhotos("", "", 2000); err == nil {
		for _, cp := range cached {
			if cp.UserID == 0 {
				continue
			}
			if _, exists := photoByUID[cp.UserID]; !exists {
				photoByUID[cp.UserID] = &detector.PhotoAnalysis{
					Analyzed:          true,
					Width:             cp.Width,
					Height:            cp.Height,
					EdgeDensity:       cp.EdgeDensity,
					UniformRatio:      cp.UniformRatio,
					IsGraphicOrBanner: cp.IsGraphicOrBanner,
				}
			}
		}
	}

	var samples []detector.ProfileSample
	seenGood := make(map[int64]bool)

	if kgUsers, err := database.GetKnownGoodUsers(); err == nil {
		for _, kg := range kgUsers {
			seenGood[kg.UserID] = true
			samples = append(samples, detector.ProfileSample{
				Username:             kg.Username,
				DisplayName:          kg.DisplayName(),
				Bio:                  kg.Bio,
				PersonalChatTitle:    kg.PersonalChatTitle,
				PersonalChatUsername: kg.PersonalChatUsername,
				BusinessIntro:        kg.BusinessIntro,
				HasPhoto:             kg.HasPhoto,
				PhotoCount:           kg.PhotoCount,
				Photo:                photoByUID[kg.UserID],
				IsBad:                false,
			})
		}
	}
	if estUsers, err := database.GetUsersWithReputationAbove(5); err == nil {
		for _, u := range estUsers {
			if u.IsBanned || seenGood[u.UserID] {
				continue
			}
			seenGood[u.UserID] = true
			var bio, pct, pcu, bi string
			var hasPhoto bool
			var photoCount int
			if p, err := database.GetUserProfile(u.UserID); err == nil && p != nil {
				bio = p.Bio
				pct = p.PersonalChatTitle
				pcu = p.PersonalChatUsername
				bi = p.BusinessIntro
				hasPhoto = p.HasPhoto
				photoCount = p.PhotoCount
			}
			samples = append(samples, detector.ProfileSample{
				Username:             u.Username,
				DisplayName:          u.DisplayName(),
				Bio:                  bio,
				PersonalChatTitle:    pct,
				PersonalChatUsername: pcu,
				BusinessIntro:        bi,
				HasPhoto:             hasPhoto,
				PhotoCount:           photoCount,
				Photo:                photoByUID[u.UserID],
				IsBad:                false,
			})
		}
	}
	if kbUsers, err := database.GetKnownBadUsers(); err == nil {
		for _, kb := range kbUsers {
			samples = append(samples, detector.ProfileSample{
				Username:             kb.Username,
				DisplayName:          kb.DisplayName(),
				Bio:                  kb.Bio,
				PersonalChatTitle:    kb.PersonalChatTitle,
				PersonalChatUsername: kb.PersonalChatUsername,
				BusinessIntro:        kb.BusinessIntro,
				HasPhoto:             kb.HasPhoto,
				PhotoCount:           kb.PhotoCount,
				Photo:                photoByUID[kb.UserID],
				IsBad:                true,
			})
		}
	}
	return detector.TrainStatisticalProfileModel(samples, minDF)
}

// CheckSecondaryGroupAndPrimaryMembership verifies if the given chat is a secondary group,
// and if so, whether the user is an active member in any configured primary group.
func (b *Bot) CheckSecondaryGroupAndPrimaryMembership(chatID int64, userID int64) (isSecondary bool, isMemberOfPrimary bool, primaryNames string) {
	if modGroupID := b.moderationGroupID(); chatID == 0 || (modGroupID != 0 && chatID == modGroupID) {
		return false, false, ""
	}
	if b.db == nil {
		return false, false, ""
	}
	grp, err := b.db.GetGroup(chatID)
	if err != nil || grp == nil || grp.IsPrimary || !grp.IsMonitored {
		return false, false, ""
	}
	primaryGroups, err := b.db.GetPrimaryGroups()
	if err != nil || len(primaryGroups) == 0 {
		return false, false, ""
	}
	isSecondary = true
	var names []string
	useCache := b.mockChatMemberFunc == nil && b.api != nil
	for _, pg := range primaryGroups {
		names = append(names, fmt.Sprintf("'%s' (%d)", pg.Title, pg.ChatID))
		if useCache {
			if cached, ok := b.getCachedPrimaryMember(pg.ChatID, userID); ok {
				if cached {
					isMemberOfPrimary = true
					break
				}
				continue
			}
		}
		cm, err := b.GetChatMember(tgbotapi.GetChatMemberConfig{
			ChatConfigWithUser: tgbotapi.ChatConfigWithUser{
				ChatID: pg.ChatID,
				UserID: userID,
			},
		})
		if err != nil {
			// Fail open on transient Telegram API errors so primary members are never banned on lookup failures.
			return false, true, ""
		}
		isMem := cm.Status == "member" || cm.Status == "administrator" || cm.Status == "creator" || cm.Status == "restricted"
		if useCache {
			b.setCachedPrimaryMember(pg.ChatID, userID, isMem)
		}
		if isMem {
			isMemberOfPrimary = true
			break
		}
	}
	primaryNames = strings.Join(names, ", ")
	return isSecondary, isMemberOfPrimary, primaryNames
}

func (b *Bot) getCachedPrimaryMember(chatID, userID int64) (bool, bool) {
	return b.primaryMemberCache.get(chatID, userID)
}

func (b *Bot) setCachedPrimaryMember(chatID, userID int64, isMember bool) {
	b.primaryMemberCache.set(chatID, userID, isMember)
}

func (b *Bot) invalidatePrimaryMemberCache(chatID, userID int64) {
	b.primaryMemberCache.invalidate(chatID, userID)
}
