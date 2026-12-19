package db

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/bits"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	_ "modernc.org/sqlite"
)

var (
	// ErrAlreadyFlagged indicates a message already has a pending moderation review flag.
	ErrAlreadyFlagged = errors.New("message is already flagged for moderation review")
	// ErrFlagAlreadyResolved indicates a flagged post was already resolved concurrently or earlier.
	ErrFlagAlreadyResolved = errors.New("flag is already resolved")
)

type badDHashEntry struct {
	dhash        uint64
	fileUniqueID string
	userID       int64
	sha256       string
	dhashHex     string
	label        string
	status       string
	auditReason  string
}

type DB struct {
	*sql.DB
	readDB         *sql.DB
	path           string
	badDHashMu     sync.RWMutex
	badDHashLoaded bool
	badDHashCache  []badDHashEntry
}

type User struct {
	UserID       int64     `json:"user_id"`
	Username     string    `json:"username"`
	FirstName    string    `json:"first_name"`
	LastName     string    `json:"last_name"`
	LanguageCode string    `json:"language_code,omitempty"`
	IsPremium    bool      `json:"is_premium,omitempty"`
	Reputation   int       `json:"reputation"`
	WarnCount    int       `json:"warn_count"`
	IsBanned     bool      `json:"is_banned"`
	IsAdmin      bool      `json:"is_admin"`
	IsBot        bool      `json:"is_bot,omitempty"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`
}

// DisplayName returns the trimmed combined FirstName and LastName for the user.
func (u *User) DisplayName() string {
	if u == nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimSpace(u.FirstName) + " " + strings.TrimSpace(u.LastName))
}

type Group struct {
	ChatID      int64     `json:"chat_id"`
	Title       string    `json:"title"`
	Type        string    `json:"type"`
	IsMonitored bool      `json:"is_monitored"`
	IsPrimary   bool      `json:"is_primary"`
	AddedAt     time.Time `json:"added_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// StickerInfo captures metadata about a sticker for moderation signals and future vision model inspection.
type StickerInfo struct {
	SetName      string `json:"set_name,omitempty"`
	FileID       string `json:"file_id,omitempty"`
	FileUniqueID string `json:"file_unique_id,omitempty"`
	Emoji        string `json:"emoji,omitempty"`
	Width        int    `json:"width,omitempty"`
	Height       int    `json:"height,omitempty"`
	FileSize     int    `json:"file_size,omitempty"`
	IsAnimated   bool   `json:"is_animated,omitempty"`
	IsVideo      bool   `json:"is_video,omitempty"`
}

type Message struct {
	ID        int64        `json:"id"`
	ChatID    int64        `json:"chat_id"`
	MessageID int          `json:"message_id"`
	UserID    int64        `json:"user_id"`
	Text      string       `json:"text"`
	HasMedia  bool         `json:"has_media"`
	HasLinks  bool         `json:"has_links"`
	CreatedAt time.Time    `json:"created_at"`
	Sticker   *StickerInfo `json:"sticker,omitempty"`
	// Forward metadata
	IsForward         bool   `json:"is_forward,omitempty"`
	ForwardFromChatID int64  `json:"forward_from_chat_id,omitempty"`
	ForwardFromMsgID  int    `json:"forward_from_msg_id,omitempty"`
	ForwardFromUserID int64  `json:"forward_from_user_id,omitempty"`
	ForwardSenderName string `json:"forward_sender_name,omitempty"`
}

type FlaggedPost struct {
	ID                int64      `json:"id"`
	GroupChatID       int64      `json:"group_chat_id"`
	GroupMessageID    int        `json:"group_message_id"`
	ModGroupMessageID int        `json:"mod_group_message_id"`
	UserID            int64      `json:"user_id"`
	Reason            string     `json:"reason"`
	Status            string     `json:"status"`
	FlaggedAt         time.Time  `json:"flagged_at"`
	ResolvedAt        *time.Time `json:"resolved_at,omitempty"`
	ResolvedBy        int64      `json:"resolved_by"`
}

type RepLog struct {
	ID           int64     `json:"id"`
	UserID       int64     `json:"user_id"`
	ChangeAmount int       `json:"change_amount"`
	Reason       string    `json:"reason"`
	ByUserID     int64     `json:"by_user_id"`
	CreatedAt    time.Time `json:"created_at"`
}

type UserProfile struct {
	UserID                 int64     `json:"user_id"`
	Username               string    `json:"username"`
	FirstName              string    `json:"first_name"`
	LastName               string    `json:"last_name"`
	LanguageCode           string    `json:"language_code,omitempty"`
	IsPremium              bool      `json:"is_premium,omitempty"`
	Bio                    string    `json:"bio"`
	HasPrivateForwards     bool      `json:"has_private_forwards,omitempty"`
	PersonalChatTitle      string    `json:"personal_chat_title,omitempty"`
	PersonalChatUsername   string    `json:"personal_chat_username,omitempty"`
	BusinessIntro          string    `json:"business_intro,omitempty"`
	PhotoFileID            string    `json:"photo_file_id"`
	PhotoFileUniqueID      string    `json:"photo_file_unique_id"`
	PhotoSmallFileID       string    `json:"photo_small_file_id"`
	PhotoSmallFileUniqueID string    `json:"photo_small_file_unique_id"`
	PhotoCount             int       `json:"photo_count"`
	HasPhoto               bool      `json:"has_photo"`
	NotFound               bool      `json:"not_found"`
	RawJSON                string    `json:"raw_json,omitempty"`
	FetchedAt              time.Time `json:"fetched_at"`
	UpdatedAt              time.Time `json:"updated_at"`
}

type SpamSnippet struct {
	ID        int64     `json:"id"`
	Snippet   string    `json:"snippet"`
	Category  string    `json:"category"`
	CreatedAt time.Time `json:"created_at"`
}

type UserJoin struct {
	ID             int64     `json:"id"`
	UserID         int64     `json:"user_id"`
	ChatID         int64     `json:"chat_id"`
	ChatTitle      string    `json:"chat_title"`
	ChatType       string    `json:"chat_type,omitempty"`
	JoinMessageID  int64     `json:"join_message_id,omitempty"`
	JoinMsgCleaned bool      `json:"join_msg_cleaned,omitempty"`
	JoinedAt       time.Time `json:"joined_at"`
}

// JoinMessageCleanupCandidate holds a join message pending moderation cleanup.
type JoinMessageCleanupCandidate struct {
	UserJoin
	MsgCount         int
	FlaggedCount     int
	IsBanned         bool
	HasCleanActivity bool
}

// ShieldyMessage represents a recorded Shieldy captcha challenge message in a chat.
type ShieldyMessage struct {
	ID             int64     `json:"id"`
	ChatID         int64     `json:"chat_id"`
	MessageID      int       `json:"message_id"`
	TargetUserID   int64     `json:"target_user_id"`
	TargetUsername string    `json:"target_username"`
	Text           string    `json:"text"`
	CreatedAt      time.Time `json:"created_at"`
}

// KnownGoodUser represents an established, verified community member with reputation >= 50.
type KnownGoodUser struct {
	ID                   int64     `json:"id"`
	UserID               int64     `json:"user_id"`
	Username             string    `json:"username"`
	FirstName            string    `json:"first_name"`
	LastName             string    `json:"last_name"`
	LanguageCode         string    `json:"language_code,omitempty"`
	IsPremium            bool      `json:"is_premium,omitempty"`
	Reputation           int       `json:"reputation"`
	Bio                  string    `json:"bio,omitempty"`
	HasPrivateForwards   bool      `json:"has_private_forwards,omitempty"`
	PersonalChatTitle    string    `json:"personal_chat_title,omitempty"`
	PersonalChatUsername string    `json:"personal_chat_username,omitempty"`
	BusinessIntro        string    `json:"business_intro,omitempty"`
	PhotoCount           int       `json:"photo_count"`
	HasPhoto             bool      `json:"has_photo"`
	SampleMessages       []string  `json:"sample_messages,omitempty"`
	Source               string    `json:"source"`
	AddedAt              time.Time `json:"added_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// DisplayName returns the trimmed combined first and last name.
func (u *KnownGoodUser) DisplayName() string {
	if u == nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimSpace(u.FirstName) + " " + strings.TrimSpace(u.LastName))
}

// KnownBadUser represents a confirmed spammer or malicious pattern.
type KnownBadUser struct {
	ID                   int64     `json:"id"`
	UserID               int64     `json:"user_id"`
	Username             string    `json:"username"`
	FirstName            string    `json:"first_name"`
	LastName             string    `json:"last_name"`
	LanguageCode         string    `json:"language_code,omitempty"`
	IsPremium            bool      `json:"is_premium,omitempty"`
	Reputation           int       `json:"reputation"`
	Bio                  string    `json:"bio,omitempty"`
	HasPrivateForwards   bool      `json:"has_private_forwards,omitempty"`
	PersonalChatTitle    string    `json:"personal_chat_title,omitempty"`
	PersonalChatUsername string    `json:"personal_chat_username,omitempty"`
	BusinessIntro        string    `json:"business_intro,omitempty"`
	PhotoCount           int       `json:"photo_count"`
	HasPhoto             bool      `json:"has_photo"`
	Pattern              string    `json:"pattern,omitempty"`
	BanReason            string    `json:"ban_reason,omitempty"`
	SampleMessages       []string  `json:"sample_messages,omitempty"`
	Source               string    `json:"source"`
	AddedAt              time.Time `json:"added_at"`
	UpdatedAt            time.Time `json:"updated_at"`
}

// DisplayName returns the trimmed combined first and last name.
func (u *KnownBadUser) DisplayName() string {
	if u == nil {
		return ""
	}
	return strings.TrimSpace(strings.TrimSpace(u.FirstName) + " " + strings.TrimSpace(u.LastName))
}

// DryRunGate tracks the completion and validity window of a dry-run preview before live mass operations.
type DryRunGate struct {
	ID               int64     `json:"id"`
	ActionType       string    `json:"action_type"` // e.g. "rescan_users"
	ExecutedAt       time.Time `json:"executed_at"`
	ExpiresAt        time.Time `json:"expires_at"`
	CandidateCount   int       `json:"candidate_count"`
	MatchCount       int       `json:"match_count"`
	RuleHash         string    `json:"rule_hash"`
	PassedValidation bool      `json:"passed_validation"`
	Details          string    `json:"details"`
}

func OpenDB(dbPath string) (*DB, error) {
	dir := filepath.Dir(dbPath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return nil, fmt.Errorf("failed to create database directory '%s': %w\n-> Action: Ensure parent directory '%s' is writable", dir, err, dir)
		}
	}

	// SQLite connection string with WAL mode for performance
	dsn := fmt.Sprintf("%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)", dbPath)
	sqliteDB, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("failed to open SQLite database at '%s': %w\n-> Action: Check file access permissions for '%s'", dbPath, err, dbPath)
	}
	sqliteDB.SetMaxOpenConns(1)

	if err := sqliteDB.Ping(); err != nil {
		_ = sqliteDB.Close()
		return nil, fmt.Errorf("failed to connect to SQLite database at '%s': %w\n-> Action: Verify SQLite file is not corrupted or locked by another process", dbPath, err)
	}

	database := &DB{DB: sqliteDB, path: dbPath}
	if err := database.AutoMigrate(); err != nil {
		_ = sqliteDB.Close()
		return nil, fmt.Errorf("failed to initialize SQLite database schema: %w\n-> Action: Ensure database path '%s' is writable", err, dbPath)
	}

	if dbPath != ":memory:" && !strings.HasPrefix(dbPath, "file::memory:") {
		roDSN := fmt.Sprintf("%s?mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(1)", dbPath)
		if roDB, err := sql.Open("sqlite", roDSN); err == nil {
			roDB.SetMaxOpenConns(4)
			if err := roDB.Ping(); err == nil {
				database.readDB = roDB
			} else {
				_ = roDB.Close()
			}
		}
	}

	return database, nil
}

// Close closes both the read-only pool (if initialized) and the primary SQLite connection.
func (d *DB) Close() error {
	if d == nil {
		return nil
	}
	var roErr error
	if d.readDB != nil {
		roErr = d.readDB.Close()
	}
	if d.DB != nil {
		if err := d.DB.Close(); err != nil {
			return err
		}
	}
	return roErr
}

func (d *DB) readConn() *sql.DB {
	if d.readDB != nil {
		return d.readDB
	}
	return d.DB
}

// Path returns the SQLite database file path.
func (d *DB) Path() string {
	return d.path
}

// BackupTo creates a consistent, standalone SQLite database backup file at the specified destination path.
func (d *DB) BackupTo(destPath string) error {
	// First checkpoint WAL journal to flush pending commits
	_, _ = d.Exec(`PRAGMA wal_checkpoint(PASSIVE);`)

	// Remove destination file if it already exists, as VACUUM INTO requires target file to NOT exist
	_ = os.Remove(destPath)

	_, err := d.Exec(`VACUUM INTO ?;`, destPath)
	if err == nil {
		return nil
	}

	// Fallback: checkpoint WAL with TRUNCATE and perform direct file copy if VACUUM INTO fails
	_, _ = d.Exec(`PRAGMA wal_checkpoint(TRUNCATE);`)
	if d.path != "" {
		srcFile, errSrc := os.Open(d.path)
		if errSrc == nil {
			defer func() { _ = srcFile.Close() }()
			dstFile, errDst := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
			if errDst == nil {
				defer func() { _ = dstFile.Close() }()
				if _, errCopy := io.Copy(dstFile, srcFile); errCopy == nil {
					return nil
				}
			}
		}
	}

	return fmt.Errorf("failed to backup database: %w", err)
}

func (d *DB) AutoMigrate() error {
	if err := d.InitSchema(); err != nil {
		return err
	}

	// Schema evolution migrations
	migrations := []string{
		`ALTER TABLE users ADD COLUMN is_admin BOOLEAN NOT NULL DEFAULT 0;`,
		`ALTER TABLE users ADD COLUMN language_code TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE users ADD COLUMN is_premium BOOLEAN NOT NULL DEFAULT 0;`,
		`CREATE TABLE IF NOT EXISTS user_profiles (
			user_id INTEGER PRIMARY KEY,
			username TEXT NOT NULL DEFAULT '',
			first_name TEXT NOT NULL DEFAULT '',
			last_name TEXT NOT NULL DEFAULT '',
			language_code TEXT NOT NULL DEFAULT '',
			is_premium BOOLEAN NOT NULL DEFAULT 0,
			bio TEXT NOT NULL DEFAULT '',
			has_private_forwards BOOLEAN NOT NULL DEFAULT 0,
			personal_chat_title TEXT NOT NULL DEFAULT '',
			personal_chat_username TEXT NOT NULL DEFAULT '',
			business_intro TEXT NOT NULL DEFAULT '',
			photo_file_id TEXT NOT NULL DEFAULT '',
			photo_file_unique_id TEXT NOT NULL DEFAULT '',
			photo_small_file_id TEXT NOT NULL DEFAULT '',
			photo_small_file_unique_id TEXT NOT NULL DEFAULT '',
			photo_count INTEGER NOT NULL DEFAULT 0,
			has_photo BOOLEAN NOT NULL DEFAULT 0,
			not_found BOOLEAN NOT NULL DEFAULT 0,
			raw_json TEXT NOT NULL DEFAULT '',
			fetched_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_profiles_updated ON user_profiles(updated_at);`,
		`ALTER TABLE user_profiles ADD COLUMN not_found BOOLEAN NOT NULL DEFAULT 0;`,
		`ALTER TABLE user_profiles ADD COLUMN language_code TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE user_profiles ADD COLUMN is_premium BOOLEAN NOT NULL DEFAULT 0;`,
		`ALTER TABLE user_profiles ADD COLUMN has_private_forwards BOOLEAN NOT NULL DEFAULT 0;`,
		`ALTER TABLE user_profiles ADD COLUMN personal_chat_title TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE user_profiles ADD COLUMN personal_chat_username TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE user_profiles ADD COLUMN business_intro TEXT NOT NULL DEFAULT '';`,
		`CREATE TABLE IF NOT EXISTS spam_snippets (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			snippet TEXT NOT NULL UNIQUE,
			category TEXT NOT NULL DEFAULT 'spam',
			created_at DATETIME NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_spam_snippets_snippet ON spam_snippets(snippet);`,
		`CREATE TABLE IF NOT EXISTS user_joins (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			chat_id INTEGER NOT NULL,
			chat_title TEXT NOT NULL DEFAULT '',
			chat_type TEXT NOT NULL DEFAULT '',
			joined_at DATETIME NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_joins_user_joined ON user_joins(user_id, joined_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_user_joins_chat_joined ON user_joins(chat_id, joined_at DESC);`,
		`ALTER TABLE user_joins ADD COLUMN join_message_id INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE user_joins ADD COLUMN join_msg_cleaned BOOLEAN NOT NULL DEFAULT 0;`,
		`CREATE TABLE IF NOT EXISTS shieldy_messages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			chat_id INTEGER NOT NULL,
			message_id INTEGER NOT NULL,
			target_user_id INTEGER NOT NULL DEFAULT 0,
			target_username TEXT NOT NULL DEFAULT '',
			text TEXT NOT NULL DEFAULT '',
			created_at DATETIME NOT NULL,
			UNIQUE(chat_id, message_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_shieldy_messages_chat_user ON shieldy_messages(chat_id, target_user_id, created_at DESC);`,
		`CREATE INDEX IF NOT EXISTS idx_shieldy_messages_created ON shieldy_messages(created_at);`,
		`ALTER TABLE groups ADD COLUMN is_primary BOOLEAN NOT NULL DEFAULT 0;`,
		`CREATE TABLE IF NOT EXISTS known_good_data (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL UNIQUE,
			username TEXT NOT NULL DEFAULT '',
			first_name TEXT NOT NULL DEFAULT '',
			last_name TEXT NOT NULL DEFAULT '',
			language_code TEXT NOT NULL DEFAULT '',
			is_premium BOOLEAN NOT NULL DEFAULT 0,
			reputation INTEGER NOT NULL DEFAULT 0,
			bio TEXT NOT NULL DEFAULT '',
			has_private_forwards BOOLEAN NOT NULL DEFAULT 0,
			personal_chat_title TEXT NOT NULL DEFAULT '',
			personal_chat_username TEXT NOT NULL DEFAULT '',
			business_intro TEXT NOT NULL DEFAULT '',
			photo_count INTEGER NOT NULL DEFAULT 0,
			has_photo BOOLEAN NOT NULL DEFAULT 0,
			sample_messages TEXT NOT NULL DEFAULT '[]',
			source TEXT NOT NULL DEFAULT 'auto_reputation',
			added_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_known_good_user_id ON known_good_data(user_id);`,
		`CREATE TABLE IF NOT EXISTS known_bad_data (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL DEFAULT 0,
			username TEXT NOT NULL DEFAULT '',
			first_name TEXT NOT NULL DEFAULT '',
			last_name TEXT NOT NULL DEFAULT '',
			language_code TEXT NOT NULL DEFAULT '',
			is_premium BOOLEAN NOT NULL DEFAULT 0,
			reputation INTEGER NOT NULL DEFAULT 0,
			bio TEXT NOT NULL DEFAULT '',
			has_private_forwards BOOLEAN NOT NULL DEFAULT 0,
			personal_chat_title TEXT NOT NULL DEFAULT '',
			personal_chat_username TEXT NOT NULL DEFAULT '',
			business_intro TEXT NOT NULL DEFAULT '',
			photo_count INTEGER NOT NULL DEFAULT 0,
			has_photo BOOLEAN NOT NULL DEFAULT 0,
			pattern TEXT NOT NULL DEFAULT '',
			ban_reason TEXT NOT NULL DEFAULT '',
			sample_messages TEXT NOT NULL DEFAULT '[]',
			source TEXT NOT NULL DEFAULT 'banned_user',
			added_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_known_bad_user_id ON known_bad_data(user_id);`,
		`CREATE INDEX IF NOT EXISTS idx_known_bad_pattern ON known_bad_data(pattern);`,
		`CREATE TABLE IF NOT EXISTS dryrun_gates (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			action_type TEXT NOT NULL,
			executed_at DATETIME NOT NULL,
			expires_at DATETIME NOT NULL,
			candidate_count INTEGER NOT NULL DEFAULT 0,
			match_count INTEGER NOT NULL DEFAULT 0,
			rule_hash TEXT NOT NULL DEFAULT '',
			passed_validation BOOLEAN NOT NULL DEFAULT 1,
			details TEXT NOT NULL DEFAULT ''
		);`,
		`CREATE INDEX IF NOT EXISTS idx_dryrun_gates_type ON dryrun_gates(action_type, executed_at DESC);`,
		`ALTER TABLE messages ADD COLUMN sticker_json TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE users ADD COLUMN is_bot BOOLEAN NOT NULL DEFAULT 0;`,
		`CREATE TABLE IF NOT EXISTS user_invites (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			inviter_user_id INTEGER NOT NULL,
			invited_user_id INTEGER NOT NULL,
			chat_id INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL,
			UNIQUE(inviter_user_id, invited_user_id, chat_id)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_user_invites_inviter ON user_invites(inviter_user_id);`,
		`CREATE INDEX IF NOT EXISTS idx_user_invites_invited ON user_invites(invited_user_id);`,
		`ALTER TABLE messages ADD COLUMN is_forward BOOLEAN NOT NULL DEFAULT 0;`,
		`ALTER TABLE messages ADD COLUMN forward_from_chat_id INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE messages ADD COLUMN forward_from_msg_id INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE messages ADD COLUMN forward_from_user_id INTEGER NOT NULL DEFAULT 0;`,
		`ALTER TABLE messages ADD COLUMN forward_sender_name TEXT NOT NULL DEFAULT '';`,
		`CREATE TABLE IF NOT EXISTS banned_usernames (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			username TEXT NOT NULL COLLATE NOCASE,
			user_id INTEGER NOT NULL DEFAULT 0,
			banned_by_user_id INTEGER NOT NULL DEFAULT 0,
			chat_id INTEGER NOT NULL DEFAULT 0,
			reason TEXT NOT NULL DEFAULT '',
			is_bot BOOLEAN NOT NULL DEFAULT 1,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			UNIQUE(username)
		);`,
		`CREATE INDEX IF NOT EXISTS idx_banned_usernames_user_id ON banned_usernames(user_id);`,
		`CREATE INDEX IF NOT EXISTS idx_banned_usernames_username ON banned_usernames(username);`,
		`CREATE TABLE IF NOT EXISTS cached_photos (
			file_unique_id TEXT PRIMARY KEY,
			user_id INTEGER NOT NULL DEFAULT 0,
			file_id TEXT NOT NULL DEFAULT '',
			local_path TEXT NOT NULL DEFAULT '',
			format TEXT NOT NULL DEFAULT '',
			byte_size INTEGER NOT NULL DEFAULT 0,
			sha256 TEXT NOT NULL DEFAULT '',
			width INTEGER NOT NULL DEFAULT 0,
			height INTEGER NOT NULL DEFAULT 0,
			edge_density REAL NOT NULL DEFAULT 0,
			uniform_ratio REAL NOT NULL DEFAULT 0,
			is_graphic_or_banner BOOLEAN NOT NULL DEFAULT 0,
			risk_score INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'cached',
			error TEXT NOT NULL DEFAULT '',
			fetched_at DATETIME NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_cached_photos_sha256 ON cached_photos(sha256);`,
		`CREATE INDEX IF NOT EXISTS idx_cached_photos_user_id ON cached_photos(user_id);`,
		`ALTER TABLE cached_photos ADD COLUMN dhash TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE cached_photos ADD COLUMN label TEXT NOT NULL DEFAULT 'clean';`,
		`ALTER TABLE cached_photos ADD COLUMN audit_reason TEXT NOT NULL DEFAULT '';`,
		`ALTER TABLE cached_photos ADD COLUMN purged_at DATETIME;`,
		`CREATE INDEX IF NOT EXISTS idx_cached_photos_dhash ON cached_photos(dhash);`,
		`CREATE TABLE IF NOT EXISTS latency_events (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_type TEXT NOT NULL,
			trigger_id TEXT NOT NULL DEFAULT '',
			chat_id INTEGER NOT NULL DEFAULT 0,
			user_id INTEGER NOT NULL DEFAULT 0,
			is_action_taken BOOLEAN NOT NULL DEFAULT 0,
			detect_ms INTEGER NOT NULL DEFAULT 0,
			action_ms INTEGER NOT NULL DEFAULT 0,
			total_ms INTEGER NOT NULL DEFAULT 0,
			tg_lag_ms INTEGER NOT NULL DEFAULT 0,
			created_at DATETIME NOT NULL
		);`,
		`CREATE INDEX IF NOT EXISTS idx_latency_events_created ON latency_events(created_at);`,
		`CREATE INDEX IF NOT EXISTS idx_users_username_nocase ON users(username COLLATE NOCASE);`,
		`CREATE INDEX IF NOT EXISTS idx_user_profiles_username_nocase ON user_profiles(username COLLATE NOCASE);`,
		`CREATE INDEX IF NOT EXISTS idx_flagged_posts_user_status ON flagged_posts(user_id, status);`,
	}

	var userVersion int
	if err := d.QueryRow(`PRAGMA user_version`).Scan(&userVersion); err != nil {
		return fmt.Errorf("read user_version: %w", err)
	}
	if userVersion >= 5 {
		return nil
	}

	if userVersion < 3 {
		for _, stmt := range migrations {
			if _, err := d.Exec(stmt); err != nil {
				if strings.HasPrefix(strings.TrimSpace(strings.ToUpper(stmt)), "ALTER TABLE") &&
					strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
					continue
				}
				return fmt.Errorf("migration statement failed: %w", err)
			}
		}
	}

	if userVersion < 1 {
		if err := d.EnsureKnownDataSeeded(); err != nil {
			return fmt.Errorf("seed known data: %w", err)
		}
		if err := d.backfillBannedBotMentions(); err != nil {
			return fmt.Errorf("backfill banned bot mentions: %w", err)
		}
	}
	if userVersion < 4 {
		if _, err := d.Exec(`ALTER TABLE user_joins ADD COLUMN join_msg_deleted BOOLEAN NOT NULL DEFAULT 0`); err != nil &&
			!strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
			return fmt.Errorf("add join message deletion status: %w", err)
		}
	}
	if _, err := d.Exec(`ALTER TABLE user_joins ADD COLUMN telegram_join BOOLEAN NOT NULL DEFAULT 0`); err != nil && !strings.Contains(strings.ToLower(err.Error()), "duplicate column name") {
		return fmt.Errorf("add telegram join source: %w", err)
	}
	if _, err := d.Exec(`PRAGMA user_version = 5`); err != nil {
		return fmt.Errorf("set user_version: %w", err)
	}
	return nil
}

func (d *DB) InitSchema() error {
	schema := `
	CREATE TABLE IF NOT EXISTS users (
		user_id INTEGER PRIMARY KEY,
		username TEXT NOT NULL DEFAULT '',
		first_name TEXT NOT NULL DEFAULT '',
		last_name TEXT NOT NULL DEFAULT '',
		language_code TEXT NOT NULL DEFAULT '',
		is_premium BOOLEAN NOT NULL DEFAULT 0,
		reputation INTEGER NOT NULL DEFAULT 0,
		warn_count INTEGER NOT NULL DEFAULT 0,
		is_banned BOOLEAN NOT NULL DEFAULT 0,
		is_admin BOOLEAN NOT NULL DEFAULT 0,
		is_bot BOOLEAN NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS groups (
		chat_id INTEGER PRIMARY KEY,
		title TEXT NOT NULL DEFAULT '',
		type TEXT NOT NULL DEFAULT '',
		is_monitored BOOLEAN NOT NULL DEFAULT 1,
		is_primary BOOLEAN NOT NULL DEFAULT 0,
		added_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		chat_id INTEGER NOT NULL,
		message_id INTEGER NOT NULL,
		user_id INTEGER NOT NULL,
		text TEXT NOT NULL DEFAULT '',
		has_media BOOLEAN NOT NULL DEFAULT 0,
		has_links BOOLEAN NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL,
		sticker_json TEXT NOT NULL DEFAULT '',
		is_forward BOOLEAN NOT NULL DEFAULT 0,
		forward_from_chat_id INTEGER NOT NULL DEFAULT 0,
		forward_from_msg_id INTEGER NOT NULL DEFAULT 0,
		forward_from_user_id INTEGER NOT NULL DEFAULT 0,
		forward_sender_name TEXT NOT NULL DEFAULT '',
		UNIQUE(chat_id, message_id)
	);

	CREATE INDEX IF NOT EXISTS idx_messages_user_created ON messages(user_id, created_at DESC);
	CREATE INDEX IF NOT EXISTS idx_messages_chat_created ON messages(chat_id, created_at DESC);
	CREATE INDEX IF NOT EXISTS idx_messages_created ON messages(created_at);

	CREATE TABLE IF NOT EXISTS banned_usernames (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		username TEXT NOT NULL COLLATE NOCASE,
		user_id INTEGER NOT NULL DEFAULT 0,
		banned_by_user_id INTEGER NOT NULL DEFAULT 0,
		chat_id INTEGER NOT NULL DEFAULT 0,
		reason TEXT NOT NULL DEFAULT '',
		is_bot BOOLEAN NOT NULL DEFAULT 1,
		created_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL,
		UNIQUE(username)
	);

	CREATE INDEX IF NOT EXISTS idx_banned_usernames_user_id ON banned_usernames(user_id);
	CREATE INDEX IF NOT EXISTS idx_banned_usernames_username ON banned_usernames(username);

	CREATE TABLE IF NOT EXISTS user_invites (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		inviter_user_id INTEGER NOT NULL,
		invited_user_id INTEGER NOT NULL,
		chat_id INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL,
		UNIQUE(inviter_user_id, invited_user_id, chat_id)
	);

	CREATE INDEX IF NOT EXISTS idx_user_invites_inviter ON user_invites(inviter_user_id);
	CREATE INDEX IF NOT EXISTS idx_user_invites_invited ON user_invites(invited_user_id);

	CREATE TABLE IF NOT EXISTS flagged_posts (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		group_chat_id INTEGER NOT NULL,
		group_message_id INTEGER NOT NULL,
		mod_group_message_id INTEGER NOT NULL DEFAULT 0,
		user_id INTEGER NOT NULL,
		reason TEXT NOT NULL DEFAULT '',
		status TEXT NOT NULL DEFAULT 'pending',
		flagged_at DATETIME NOT NULL,
		resolved_at DATETIME,
		resolved_by INTEGER NOT NULL DEFAULT 0
	);

	CREATE INDEX IF NOT EXISTS idx_flagged_posts_status ON flagged_posts(status);
	CREATE INDEX IF NOT EXISTS idx_flagged_posts_chat_msg ON flagged_posts(group_chat_id, group_message_id);
	CREATE INDEX IF NOT EXISTS idx_flagged_posts_user_status ON flagged_posts(user_id, status);

	CREATE TABLE IF NOT EXISTS reputation_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL,
		change_amount INTEGER NOT NULL,
		reason TEXT NOT NULL DEFAULT '',
		by_user_id INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL
	);

	CREATE TABLE IF NOT EXISTS user_profiles (
		user_id INTEGER PRIMARY KEY,
		username TEXT NOT NULL DEFAULT '',
		first_name TEXT NOT NULL DEFAULT '',
		last_name TEXT NOT NULL DEFAULT '',
		language_code TEXT NOT NULL DEFAULT '',
		is_premium BOOLEAN NOT NULL DEFAULT 0,
		bio TEXT NOT NULL DEFAULT '',
		has_private_forwards BOOLEAN NOT NULL DEFAULT 0,
		personal_chat_title TEXT NOT NULL DEFAULT '',
		personal_chat_username TEXT NOT NULL DEFAULT '',
		business_intro TEXT NOT NULL DEFAULT '',
		photo_file_id TEXT NOT NULL DEFAULT '',
		photo_file_unique_id TEXT NOT NULL DEFAULT '',
		photo_small_file_id TEXT NOT NULL DEFAULT '',
		photo_small_file_unique_id TEXT NOT NULL DEFAULT '',
		photo_count INTEGER NOT NULL DEFAULT 0,
		has_photo BOOLEAN NOT NULL DEFAULT 0,
		not_found BOOLEAN NOT NULL DEFAULT 0,
		raw_json TEXT NOT NULL DEFAULT '',
		fetched_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_user_profiles_updated ON user_profiles(updated_at);

	CREATE TABLE IF NOT EXISTS spam_snippets (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		snippet TEXT NOT NULL UNIQUE,
		category TEXT NOT NULL DEFAULT 'spam',
		created_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_spam_snippets_snippet ON spam_snippets(snippet);

	CREATE TABLE IF NOT EXISTS user_joins (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL,
		chat_id INTEGER NOT NULL,
		chat_title TEXT NOT NULL DEFAULT '',
		chat_type TEXT NOT NULL DEFAULT '',
		joined_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_user_joins_user_joined ON user_joins(user_id, joined_at DESC);
	CREATE INDEX IF NOT EXISTS idx_user_joins_chat_joined ON user_joins(chat_id, joined_at DESC);

	CREATE TABLE IF NOT EXISTS shieldy_messages (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		chat_id INTEGER NOT NULL,
		message_id INTEGER NOT NULL,
		target_user_id INTEGER NOT NULL DEFAULT 0,
		target_username TEXT NOT NULL DEFAULT '',
		text TEXT NOT NULL DEFAULT '',
		created_at DATETIME NOT NULL,
		UNIQUE(chat_id, message_id)
	);

	CREATE INDEX IF NOT EXISTS idx_shieldy_messages_chat_user ON shieldy_messages(chat_id, target_user_id, created_at DESC);
	CREATE INDEX IF NOT EXISTS idx_shieldy_messages_created ON shieldy_messages(created_at);

	CREATE TABLE IF NOT EXISTS known_good_data (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL UNIQUE,
		username TEXT NOT NULL DEFAULT '',
		first_name TEXT NOT NULL DEFAULT '',
		last_name TEXT NOT NULL DEFAULT '',
		language_code TEXT NOT NULL DEFAULT '',
		is_premium BOOLEAN NOT NULL DEFAULT 0,
		reputation INTEGER NOT NULL DEFAULT 0,
		bio TEXT NOT NULL DEFAULT '',
		has_private_forwards BOOLEAN NOT NULL DEFAULT 0,
		personal_chat_title TEXT NOT NULL DEFAULT '',
		personal_chat_username TEXT NOT NULL DEFAULT '',
		business_intro TEXT NOT NULL DEFAULT '',
		photo_count INTEGER NOT NULL DEFAULT 0,
		has_photo BOOLEAN NOT NULL DEFAULT 0,
		sample_messages TEXT NOT NULL DEFAULT '[]',
		source TEXT NOT NULL DEFAULT 'auto_reputation',
		added_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_known_good_user_id ON known_good_data(user_id);

	CREATE TABLE IF NOT EXISTS known_bad_data (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL DEFAULT 0,
		username TEXT NOT NULL DEFAULT '',
		first_name TEXT NOT NULL DEFAULT '',
		last_name TEXT NOT NULL DEFAULT '',
		language_code TEXT NOT NULL DEFAULT '',
		is_premium BOOLEAN NOT NULL DEFAULT 0,
		reputation INTEGER NOT NULL DEFAULT 0,
		bio TEXT NOT NULL DEFAULT '',
		has_private_forwards BOOLEAN NOT NULL DEFAULT 0,
		personal_chat_title TEXT NOT NULL DEFAULT '',
		personal_chat_username TEXT NOT NULL DEFAULT '',
		business_intro TEXT NOT NULL DEFAULT '',
		photo_count INTEGER NOT NULL DEFAULT 0,
		has_photo BOOLEAN NOT NULL DEFAULT 0,
		pattern TEXT NOT NULL DEFAULT '',
		ban_reason TEXT NOT NULL DEFAULT '',
		sample_messages TEXT NOT NULL DEFAULT '[]',
		source TEXT NOT NULL DEFAULT 'banned_user',
		added_at DATETIME NOT NULL,
		updated_at DATETIME NOT NULL
	);

	CREATE INDEX IF NOT EXISTS idx_known_bad_user_id ON known_bad_data(user_id);
	CREATE INDEX IF NOT EXISTS idx_known_bad_pattern ON known_bad_data(pattern);

	CREATE TABLE IF NOT EXISTS dryrun_gates (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		action_type TEXT NOT NULL,
		executed_at DATETIME NOT NULL,
		expires_at DATETIME NOT NULL,
		candidate_count INTEGER NOT NULL DEFAULT 0,
		match_count INTEGER NOT NULL DEFAULT 0,
		rule_hash TEXT NOT NULL DEFAULT '',
		passed_validation BOOLEAN NOT NULL DEFAULT 1,
		details TEXT NOT NULL DEFAULT ''
	);

	CREATE INDEX IF NOT EXISTS idx_dryrun_gates_type ON dryrun_gates(action_type, executed_at DESC);

	CREATE TABLE IF NOT EXISTS latency_events (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		event_type TEXT NOT NULL,
		trigger_id TEXT NOT NULL DEFAULT '',
		chat_id INTEGER NOT NULL DEFAULT 0,
		user_id INTEGER NOT NULL DEFAULT 0,
		is_action_taken BOOLEAN NOT NULL DEFAULT 0,
		detect_ms INTEGER NOT NULL DEFAULT 0,
		action_ms INTEGER NOT NULL DEFAULT 0,
		total_ms INTEGER NOT NULL DEFAULT 0,
		tg_lag_ms INTEGER NOT NULL DEFAULT 0,
		created_at DATETIME NOT NULL
	);
	CREATE INDEX IF NOT EXISTS idx_latency_events_created ON latency_events(created_at);
	CREATE INDEX IF NOT EXISTS idx_users_username_nocase ON users(username COLLATE NOCASE);
	CREATE INDEX IF NOT EXISTS idx_user_profiles_username_nocase ON user_profiles(username COLLATE NOCASE);
	`
	_, err := d.Exec(schema)
	if err != nil {
		return err
	}

	// Auto-migration: ensure columns exist for pre-existing databases
	_, _ = d.Exec(`ALTER TABLE users ADD COLUMN is_admin BOOLEAN NOT NULL DEFAULT 0;`)
	_, _ = d.Exec(`ALTER TABLE users ADD COLUMN language_code TEXT NOT NULL DEFAULT '';`)
	_, _ = d.Exec(`ALTER TABLE users ADD COLUMN is_premium BOOLEAN NOT NULL DEFAULT 0;`)
	return nil
}

// User Methods

func (d *DB) GetOrCreateUser(userID int64, username, firstName, lastName string, defaultRep int) (*User, bool, error) {
	now := time.Now()

	// Check if this username is in the ban list
	isPreBanned := false
	if username != "" {
		if banned, bRec, _ := d.IsUsernameBanned(username); banned {
			isPreBanned = true
			if bRec != nil && bRec.UserID == 0 {
				_ = d.UpdateBannedUsernameUserID(username, userID)
			}
			if bRec != nil && bRec.BannedByUserID != 0 {
				_ = d.RecordUserInvite(bRec.BannedByUserID, userID, bRec.ChatID)
			}
		}
	}

	var user User
	err := d.QueryRow(`
		SELECT user_id, username, first_name, last_name, language_code, is_premium, reputation, warn_count, is_banned, is_admin, is_bot, created_at, updated_at
		FROM users WHERE user_id = ?
	`, userID).Scan(&user.UserID, &user.Username, &user.FirstName, &user.LastName, &user.LanguageCode, &user.IsPremium, &user.Reputation, &user.WarnCount, &user.IsBanned, &user.IsAdmin, &user.IsBot, &user.CreatedAt, &user.UpdatedAt)

	if err == sql.ErrNoRows {
		user = User{
			UserID:       userID,
			Username:     username,
			FirstName:    firstName,
			LastName:     lastName,
			LanguageCode: "",
			IsPremium:    false,
			Reputation:   defaultRep,
			WarnCount:    0,
			IsBanned:     isPreBanned,
			IsAdmin:      false,
			IsBot:        false,
			CreatedAt:    now,
			UpdatedAt:    now,
		}
		_, err := d.Exec(`
			INSERT INTO users (user_id, username, first_name, last_name, language_code, is_premium, reputation, warn_count, is_banned, is_admin, is_bot, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		`, user.UserID, user.Username, user.FirstName, user.LastName, user.LanguageCode, user.IsPremium, user.Reputation, user.WarnCount, user.IsBanned, user.IsAdmin, user.IsBot, user.CreatedAt, user.UpdatedAt)
		if err != nil {
			return nil, false, err
		}
		return &user, true, nil
	} else if err != nil {
		return nil, false, err
	}

	if isPreBanned && !user.IsBanned {
		user.IsBanned = true
		_ = d.SetUserBanned(userID, true)
	}

	// Update names/username if changed
	if user.Username != username || user.FirstName != firstName || user.LastName != lastName {
		user.Username = username
		user.FirstName = firstName
		user.LastName = lastName
		user.UpdatedAt = now
		_, _ = d.Exec(`UPDATE users SET username = ?, first_name = ?, last_name = ?, updated_at = ? WHERE user_id = ?`,
			username, firstName, lastName, now, userID)
	}

	return &user, false, nil
}

// UpdateUserMetadata updates the user's client app language code and Telegram Premium status.
func (d *DB) UpdateUserMetadata(userID int64, lang string, isPremium bool) error {
	now := time.Now()
	_, err := d.Exec(`
		UPDATE users 
		SET language_code = CASE WHEN ? != '' THEN ? ELSE language_code END,
		    is_premium = CASE WHEN ? = 1 THEN 1 ELSE is_premium END,
		    updated_at = ?
		WHERE user_id = ?
	`, lang, lang, isPremium, now, userID)
	return err
}

// UpdateUserIsBot updates the user's is_bot flag.
func (d *DB) UpdateUserIsBot(userID int64, isBot bool) error {
	now := time.Now()
	_, err := d.Exec(`UPDATE users SET is_bot = ?, updated_at = ? WHERE user_id = ?`, isBot, now, userID)
	return err
}

// UpdateUserName updates a user's username, first name, and last name.
func (d *DB) UpdateUserName(userID int64, username, firstName, lastName string) error {
	now := time.Now()
	_, err := d.Exec(`UPDATE users SET username = ?, first_name = ?, last_name = ?, updated_at = ? WHERE user_id = ?`,
		username, firstName, lastName, now, userID)
	return err
}

func (d *DB) GetUserByID(userID int64) (*User, error) {
	u, err := scanUser(d.QueryRow(`SELECT `+userSelectCols+` FROM users WHERE user_id = ?`, userID))
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (d *DB) GetUserByUsername(username string) (*User, error) {
	username = strings.TrimLeft(strings.TrimSpace(username), "@ ")
	if username == "" {
		return nil, sql.ErrNoRows
	}
	u, err := scanUser(d.readConn().QueryRow(`SELECT `+userSelectCols+` FROM users WHERE username = ? COLLATE NOCASE`, username))
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func (d *DB) GetAllUsers(limit int) ([]User, error) {
	if limit <= 0 {
		limit = 100
	}
	return d.queryUsers(`SELECT `+userSelectCols+` FROM users ORDER BY reputation DESC, created_at DESC LIMIT ?`, limit)
}

// GetBannedUsers returns all users marked as banned (is_banned = 1) in the database.
func (d *DB) GetBannedUsers() ([]User, error) {
	return d.queryUsers(`SELECT ` + userSelectCols + ` FROM users WHERE is_banned = 1 ORDER BY updated_at DESC, user_id ASC`)
}

// GetUsersWithReputationAbove returns all users with reputation strictly greater than minRep.
func (d *DB) GetUsersWithReputationAbove(minRep int) ([]User, error) {
	return d.queryUsers(`SELECT `+userSelectCols+` FROM users WHERE reputation > ? ORDER BY reputation DESC, user_id ASC`, minRep)
}

func (d *DB) AdjustReputation(userID int64, delta int, reason string, byUserID int64) (int, error) {
	now := time.Now()
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var newRep int
	err = tx.QueryRow(`
		UPDATE users 
		SET reputation = reputation + ?, updated_at = ? 
		WHERE user_id = ? 
		RETURNING reputation
	`, delta, now, userID).Scan(&newRep)
	if err != nil {
		return 0, err
	}

	_, err = tx.Exec(`
		INSERT INTO reputation_logs (user_id, change_amount, reason, by_user_id, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, userID, delta, reason, byUserID, now)
	if err != nil {
		return 0, err
	}

	return newRep, tx.Commit()
}

func (d *DB) AdjustReputationWithCap(userID int64, delta int, maxCap int, reason string, byUserID int64) (int, error) {
	now := time.Now()
	tx, err := d.Begin()
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback() }()

	var currentRep int
	err = tx.QueryRow(`SELECT reputation FROM users WHERE user_id = ?`, userID).Scan(&currentRep)
	if err != nil {
		return 0, err
	}

	newRep := currentRep + delta
	if maxCap > 0 && newRep > maxCap {
		newRep = maxCap
	}
	actualDelta := newRep - currentRep
	if actualDelta == 0 {
		return currentRep, nil
	}

	_, err = tx.Exec(`UPDATE users SET reputation = ?, updated_at = ? WHERE user_id = ?`, newRep, now, userID)
	if err != nil {
		return 0, err
	}

	_, err = tx.Exec(`
		INSERT INTO reputation_logs (user_id, change_amount, reason, by_user_id, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, userID, actualDelta, reason, byUserID, now)
	if err != nil {
		return 0, err
	}

	return newRep, tx.Commit()
}

func (d *DB) HasReceivedDailyRepBump(userID int64, reasonPrefix string) (bool, error) {
	now := time.Now()
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var count int
	err := d.QueryRow(`
		SELECT COUNT(*) FROM reputation_logs
		WHERE user_id = ? AND reason LIKE ? AND created_at >= ?
	`, userID, reasonPrefix+"%", startOfDay).Scan(&count)
	return count > 0, err
}

func (d *DB) HasReceivedRepBonus(userID int64, reasonPrefix string) (bool, error) {
	var count int
	err := d.QueryRow(`
		SELECT COUNT(*) FROM reputation_logs
		WHERE user_id = ? AND reason LIKE ?
	`, userID, reasonPrefix+"%").Scan(&count)
	return count > 0, err
}

func (d *DB) SetReputation(userID int64, targetRep int, reason string, byUserID int64) error {
	now := time.Now()
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var currentRep int
	err = tx.QueryRow(`SELECT reputation FROM users WHERE user_id = ?`, userID).Scan(&currentRep)
	if err != nil {
		return err
	}

	delta := targetRep - currentRep
	if delta == 0 {
		return nil
	}

	_, err = tx.Exec(`UPDATE users SET reputation = ?, updated_at = ? WHERE user_id = ?`, targetRep, now, userID)
	if err != nil {
		return err
	}

	_, err = tx.Exec(`
		INSERT INTO reputation_logs (user_id, change_amount, reason, by_user_id, created_at)
		VALUES (?, ?, ?, ?, ?)
	`, userID, delta, reason, byUserID, now)
	if err != nil {
		return err
	}

	return tx.Commit()
}

func (d *DB) IncrementWarning(userID int64) (int, error) {
	now := time.Now()
	var newWarns int
	err := d.QueryRow(`
		UPDATE users 
		SET warn_count = warn_count + 1, updated_at = ? 
		WHERE user_id = ? 
		RETURNING warn_count
	`, now, userID).Scan(&newWarns)
	return newWarns, err
}

func (d *DB) ResetWarnings(userID int64) error {
	now := time.Now()
	_, err := d.Exec(`UPDATE users SET warn_count = 0, updated_at = ? WHERE user_id = ?`, now, userID)
	return err
}

func (d *DB) SetUserBanned(userID int64, banned bool) error {
	now := time.Now()
	_, err := d.Exec(`UPDATE users SET is_banned = ?, updated_at = ? WHERE user_id = ?`, banned, now, userID)
	return err
}

// BannedUsernameRecord represents a pre-banned or banned username tracked in the ban list.
type BannedUsernameRecord struct {
	ID             int64     `json:"id"`
	Username       string    `json:"username"`
	UserID         int64     `json:"user_id"`
	BannedByUserID int64     `json:"banned_by_user_id"`
	ChatID         int64     `json:"chat_id"`
	Reason         string    `json:"reason"`
	IsBot          bool      `json:"is_bot"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

// CleanUsername normalizes a Telegram username by trimming whitespace, leading '@', and converting to lowercase.
func CleanUsername(u string) string {
	u = strings.TrimSpace(u)
	u = strings.TrimPrefix(u, "@")
	return strings.ToLower(u)
}

// AddBannedUsername adds or updates a username in the ban list.
func (d *DB) AddBannedUsername(username string, userID int64, bannedByUserID int64, chatID int64, reason string, isBot bool) error {
	uname := CleanUsername(username)
	if uname == "" {
		return errors.New("empty username")
	}
	now := time.Now()
	_, err := d.Exec(`
		INSERT INTO banned_usernames (username, user_id, banned_by_user_id, chat_id, reason, is_bot, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(username) DO UPDATE SET
			user_id = CASE WHEN excluded.user_id != 0 THEN excluded.user_id ELSE banned_usernames.user_id END,
			banned_by_user_id = CASE WHEN excluded.banned_by_user_id != 0 THEN excluded.banned_by_user_id ELSE banned_usernames.banned_by_user_id END,
			chat_id = CASE WHEN excluded.chat_id != 0 THEN excluded.chat_id ELSE banned_usernames.chat_id END,
			reason = CASE WHEN excluded.reason != '' THEN excluded.reason ELSE banned_usernames.reason END,
			is_bot = excluded.is_bot,
			updated_at = excluded.updated_at
	`, uname, userID, bannedByUserID, chatID, reason, isBot, now, now)
	return err
}

// IsUsernameBanned checks whether a username is listed in banned_usernames or marked banned in users.
func (d *DB) IsUsernameBanned(username string) (bool, *BannedUsernameRecord, error) {
	uname := CleanUsername(username)
	if uname == "" {
		return false, nil, nil
	}
	var rec BannedUsernameRecord
	err := d.QueryRow(`
		SELECT id, username, user_id, banned_by_user_id, chat_id, reason, is_bot, created_at, updated_at
		FROM banned_usernames
		WHERE username = ? COLLATE NOCASE
	`, uname).Scan(&rec.ID, &rec.Username, &rec.UserID, &rec.BannedByUserID, &rec.ChatID, &rec.Reason, &rec.IsBot, &rec.CreatedAt, &rec.UpdatedAt)
	if err == nil {
		return true, &rec, nil
	}
	if err != sql.ErrNoRows {
		return false, nil, err
	}

	// Also check if user exists in users table and is_banned == 1
	var u User
	err = d.QueryRow(`
		SELECT user_id, username, is_banned, is_bot, created_at, updated_at
		FROM users
		WHERE username = ? COLLATE NOCASE AND is_banned = 1
	`, uname).Scan(&u.UserID, &u.Username, &u.IsBanned, &u.IsBot, &u.CreatedAt, &u.UpdatedAt)
	if err == nil {
		return true, &BannedUsernameRecord{
			Username:  u.Username,
			UserID:    u.UserID,
			Reason:    "Banned user in database",
			IsBot:     u.IsBot,
			CreatedAt: u.CreatedAt,
			UpdatedAt: u.UpdatedAt,
		}, nil
	}
	if err != sql.ErrNoRows {
		return false, nil, err
	}

	return false, nil, nil
}

// IsUserIDBannedInBanList checks whether a user ID is listed in banned_usernames.
func (d *DB) IsUserIDBannedInBanList(userID int64) (bool, *BannedUsernameRecord, error) {
	if userID == 0 {
		return false, nil, nil
	}
	var rec BannedUsernameRecord
	err := d.QueryRow(`
		SELECT id, username, user_id, banned_by_user_id, chat_id, reason, is_bot, created_at, updated_at
		FROM banned_usernames
		WHERE user_id = ?
		LIMIT 1
	`, userID).Scan(&rec.ID, &rec.Username, &rec.UserID, &rec.BannedByUserID, &rec.ChatID, &rec.Reason, &rec.IsBot, &rec.CreatedAt, &rec.UpdatedAt)
	if err == nil {
		return true, &rec, nil
	}
	if err != sql.ErrNoRows {
		return false, nil, err
	}
	return false, nil, nil
}

// IsInvitedByBannedUser checks if this user was invited by a user who is currently banned in DB.
func (d *DB) IsInvitedByBannedUser(userID int64) (bool, int64, error) {
	if userID == 0 {
		return false, 0, nil
	}
	var inviterID int64
	err := d.QueryRow(`
		SELECT ui.inviter_user_id
		FROM user_invites ui
		JOIN users u ON ui.inviter_user_id = u.user_id
		WHERE ui.invited_user_id = ? AND u.is_banned = 1
		LIMIT 1
	`, userID).Scan(&inviterID)
	if err == nil {
		return true, inviterID, nil
	}
	if err != sql.ErrNoRows {
		return false, 0, err
	}

	// Also check banned_usernames table
	err = d.QueryRow(`
		SELECT bu.banned_by_user_id
		FROM banned_usernames bu
		JOIN users u ON bu.banned_by_user_id = u.user_id
		WHERE bu.user_id = ? AND u.is_banned = 1
		LIMIT 1
	`, userID).Scan(&inviterID)
	if err == nil {
		return true, inviterID, nil
	}
	if err != sql.ErrNoRows {
		return false, 0, err
	}

	return false, 0, nil
}

// GetBannedUsernames returns all records in banned_usernames ordered by created_at DESC.
func (d *DB) GetBannedUsernames() ([]*BannedUsernameRecord, error) {
	rows, err := d.Query(`
		SELECT id, username, user_id, banned_by_user_id, chat_id, reason, is_bot, created_at, updated_at
		FROM banned_usernames
		ORDER BY created_at DESC
	`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var records []*BannedUsernameRecord
	for rows.Next() {
		var rec BannedUsernameRecord
		if err := rows.Scan(&rec.ID, &rec.Username, &rec.UserID, &rec.BannedByUserID, &rec.ChatID, &rec.Reason, &rec.IsBot, &rec.CreatedAt, &rec.UpdatedAt); err != nil {
			return nil, err
		}
		records = append(records, &rec)
	}
	return records, rows.Err()
}

// GetBannedUsername returns a single banned username record by username, or nil if not found.
func (d *DB) GetBannedUsername(username string) (*BannedUsernameRecord, error) {
	uname := CleanUsername(username)
	if uname == "" {
		return nil, nil
	}
	var rec BannedUsernameRecord
	err := d.QueryRow(`
		SELECT id, username, user_id, banned_by_user_id, chat_id, reason, is_bot, created_at, updated_at
		FROM banned_usernames
		WHERE username = ? COLLATE NOCASE
	`, uname).Scan(&rec.ID, &rec.Username, &rec.UserID, &rec.BannedByUserID, &rec.ChatID, &rec.Reason, &rec.IsBot, &rec.CreatedAt, &rec.UpdatedAt)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &rec, nil
}

// UpdateBannedUsernameUserID updates the Telegram user ID for a banned username record once known.
func (d *DB) UpdateBannedUsernameUserID(username string, userID int64) error {
	uname := CleanUsername(username)
	if uname == "" || userID == 0 {
		return nil
	}
	now := time.Now()
	_, err := d.Exec(`
		UPDATE banned_usernames
		SET user_id = ?, updated_at = ?
		WHERE username = ? COLLATE NOCASE
	`, userID, now, uname)
	return err
}

// RemoveBannedUsername removes a username from banned_usernames.
func (d *DB) RemoveBannedUsername(username string) error {
	uname := CleanUsername(username)
	if uname == "" {
		return nil
	}
	_, err := d.Exec(`DELETE FROM banned_usernames WHERE username = ? COLLATE NOCASE`, uname)
	return err
}

// backfillBannedBotMentions parses historical messages from banned users containing bot mentions
// and automatically populates banned_usernames so they are pre-banned on join.
func (d *DB) backfillBannedBotMentions() error {
	rows, err := d.Query(`
		SELECT m.user_id, m.chat_id, m.text, u.username
		FROM messages m
		JOIN users u ON m.user_id = u.user_id
		WHERE u.is_banned = 1 AND m.text LIKE '%bot%'
	`)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	type mentionItem struct {
		userID   int64
		chatID   int64
		text     string
		username string
	}
	var items []mentionItem
	for rows.Next() {
		var it mentionItem
		if err := rows.Scan(&it.userID, &it.chatID, &it.text, &it.username); err == nil {
			items = append(items, it)
		}
	}

	botRe := regexp.MustCompile(`(?i)@([a-zA-Z0-9_]{3,32}bot)\b`)
	for _, it := range items {
		matches := botRe.FindAllStringSubmatch(it.text, -1)
		for _, m := range matches {
			if len(m) > 1 {
				botUname := m[1]
				_ = d.AddBannedUsername(botUname, 0, it.userID, it.chatID, fmt.Sprintf("Mentioned by banned user %d (@%s)", it.userID, it.username), true)
			}
		}
	}
	return nil
}

func (d *DB) SetUserAdmin(userID int64, isAdmin bool) error {
	now := time.Now()
	_, err := d.Exec(`UPDATE users SET is_admin = ?, updated_at = ? WHERE user_id = ?`, isAdmin, now, userID)
	return err
}

// Group Methods

func (d *DB) SaveGroup(chatID int64, title, groupType string) error {
	now := time.Now()
	_, err := d.Exec(`
		INSERT INTO groups (chat_id, title, type, is_monitored, is_primary, added_at, updated_at)
		VALUES (?, ?, ?, 1, 0, ?, ?)
		ON CONFLICT(chat_id) DO UPDATE SET
			title = excluded.title,
			type = excluded.type,
			updated_at = excluded.updated_at
	`, chatID, title, groupType, now, now)
	return err
}

func (d *DB) SaveGroupWithPrimary(chatID int64, title, groupType string, isPrimary bool) error {
	now := time.Now()
	_, err := d.Exec(`
		INSERT INTO groups (chat_id, title, type, is_monitored, is_primary, added_at, updated_at)
		VALUES (?, ?, ?, 1, ?, ?, ?)
		ON CONFLICT(chat_id) DO UPDATE SET
			title = excluded.title,
			type = excluded.type,
			is_primary = excluded.is_primary,
			updated_at = excluded.updated_at
	`, chatID, title, groupType, isPrimary, now, now)
	return err
}

func (d *DB) SetGroupMonitored(chatID int64, monitored bool) error {
	now := time.Now()
	_, err := d.Exec(`UPDATE groups SET is_monitored = ?, updated_at = ? WHERE chat_id = ?`, monitored, now, chatID)
	return err
}

func (d *DB) SetGroupPrimary(chatID int64, isPrimary bool) error {
	now := time.Now()
	_, err := d.Exec(`UPDATE groups SET is_primary = ?, updated_at = ? WHERE chat_id = ?`, isPrimary, now, chatID)
	return err
}

func (d *DB) SetPrimaryGroup(chatID int64) error {
	return d.SetGroupPrimary(chatID, true)
}

func (d *DB) GetMonitoredGroups() ([]Group, error) {
	return d.queryGroups(`is_monitored = 1`)
}

func (d *DB) GetAllGroups() ([]Group, error) {
	return d.queryGroups(``)
}

func (d *DB) GetPrimaryGroups() ([]Group, error) {
	return d.queryGroups(`is_monitored = 1 AND is_primary = 1`)
}

func (d *DB) GetSecondaryGroups() ([]Group, error) {
	return d.queryGroups(`is_monitored = 1 AND is_primary = 0`)
}

func (d *DB) GetGroup(chatID int64) (*Group, error) {
	g, err := scanGroup(d.QueryRow(`SELECT `+groupSelectCols+` FROM groups WHERE chat_id = ?`, chatID))
	if err != nil {
		return nil, err
	}
	return &g, nil
}

func (d *DB) IsPrimaryGroup(chatID int64) (bool, error) {
	var isPrimary bool
	err := d.QueryRow(`SELECT is_primary FROM groups WHERE chat_id = ?`, chatID).Scan(&isPrimary)
	if err != nil {
		return false, err
	}
	return isPrimary, nil
}

// Message Methods

func (d *DB) SaveMessage(msg *Message) error {
	var stickerJSON string
	if msg.Sticker != nil {
		if b, err := json.Marshal(msg.Sticker); err == nil {
			stickerJSON = string(b)
		}
	}
	_, err := d.Exec(`
		INSERT INTO messages (
			chat_id, message_id, user_id, text, has_media, has_links, created_at, sticker_json,
			is_forward, forward_from_chat_id, forward_from_msg_id, forward_from_user_id, forward_sender_name
		)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(chat_id, message_id) DO UPDATE SET
			text = excluded.text,
			has_media = excluded.has_media,
			has_links = excluded.has_links,
			sticker_json = excluded.sticker_json,
			is_forward = excluded.is_forward,
			forward_from_chat_id = excluded.forward_from_chat_id,
			forward_from_msg_id = excluded.forward_from_msg_id,
			forward_from_user_id = excluded.forward_from_user_id,
			forward_sender_name = excluded.forward_sender_name
	`, msg.ChatID, msg.MessageID, msg.UserID, msg.Text, msg.HasMedia, msg.HasLinks, msg.CreatedAt, stickerJSON,
		msg.IsForward, msg.ForwardFromChatID, msg.ForwardFromMsgID, msg.ForwardFromUserID, msg.ForwardSenderName)
	return err
}

func (d *DB) GetUserMessageCount(userID int64) (int, error) {
	var count int
	err := d.QueryRow(`SELECT COUNT(*) FROM messages WHERE user_id = ?`, userID).Scan(&count)
	return count, err
}

func (d *DB) GetRecentUserMessages(userID int64, limit int) ([]Message, error) {
	return d.getUserMessages(userID, limit)
}

// GetAllUserMessages retrieves all messages sent by a user, ordered newest to oldest.
func (d *DB) GetAllUserMessages(userID int64) ([]Message, error) {
	return d.getUserMessages(userID, 0)
}

func (d *DB) getUserMessages(userID int64, limit int) ([]Message, error) {
	q := `SELECT ` + messageSelectCols + ` FROM messages WHERE user_id = ? ORDER BY created_at DESC`
	var args []any
	args = append(args, userID)
	if limit > 0 {
		q += ` LIMIT ?`
		args = append(args, limit)
	}
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var msgs []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

// GetMessage retrieves a single message by chat ID and message ID.
func (d *DB) GetMessage(chatID int64, messageID int) (*Message, error) {
	m, err := scanMessage(d.QueryRow(`SELECT `+messageSelectCols+` FROM messages WHERE chat_id = ? AND message_id = ?`, chatID, messageID))
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// Flagged Posts Methods

func (d *DB) CreateFlaggedPost(chatID int64, messageID int, userID int64, reason string) (*FlaggedPost, error) {
	if messageID > 0 {
		var existingID int64
		err := d.QueryRow(`
			SELECT id FROM flagged_posts 
			WHERE group_chat_id = ? AND group_message_id = ? AND status = 'pending' 
			LIMIT 1
		`, chatID, messageID).Scan(&existingID)
		if err == nil {
			return nil, ErrAlreadyFlagged
		} else if err != sql.ErrNoRows {
			return nil, err
		}
	} else if userID > 0 {
		var existingID int64
		err := d.QueryRow(`
			SELECT id FROM flagged_posts
			WHERE group_chat_id = ? AND user_id = ? AND group_message_id = 0 AND status = 'pending'
			LIMIT 1
		`, chatID, userID).Scan(&existingID)
		if err == nil {
			return nil, ErrAlreadyFlagged
		} else if err != sql.ErrNoRows {
			return nil, err
		}
	}

	now := time.Now()
	res, err := d.Exec(`
		INSERT INTO flagged_posts (group_chat_id, group_message_id, user_id, reason, status, flagged_at)
		VALUES (?, ?, ?, ?, 'pending', ?)
	`, chatID, messageID, userID, reason, now)
	if err != nil {
		return nil, err
	}

	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}

	return &FlaggedPost{
		ID:             id,
		GroupChatID:    chatID,
		GroupMessageID: messageID,
		UserID:         userID,
		Reason:         reason,
		Status:         "pending",
		FlaggedAt:      now,
	}, nil
}

// HasPendingFlag checks whether a specific message in a chat currently has a pending moderation review flag.
func (d *DB) HasPendingFlag(chatID int64, messageID int) (bool, error) {
	if messageID == 0 {
		return false, nil
	}
	var count int
	err := d.QueryRow(`SELECT COUNT(*) FROM flagged_posts WHERE group_chat_id = ? AND group_message_id = ? AND status = 'pending'`, chatID, messageID).Scan(&count)
	return count > 0, err
}

// HasApprovedFlag checks whether a specific message in a chat was previously reviewed and approved.
func (d *DB) HasApprovedFlag(chatID int64, messageID int) (bool, error) {
	if messageID == 0 {
		return false, nil
	}
	var count int
	err := d.QueryRow(`SELECT COUNT(*) FROM flagged_posts WHERE group_chat_id = ? AND group_message_id = ? AND status = 'approved'`, chatID, messageID).Scan(&count)
	return count > 0, err
}

// GetPendingFlaggedPost retrieves the pending flagged post for a specific chat message, if any.
func (d *DB) GetPendingFlaggedPost(chatID int64, messageID int) (*FlaggedPost, error) {
	if messageID == 0 {
		return nil, nil
	}
	var fp FlaggedPost
	var resolvedAt sql.NullTime
	err := d.QueryRow(`
		SELECT id, group_chat_id, group_message_id, mod_group_message_id, user_id, reason, status, flagged_at, resolved_at, resolved_by
		FROM flagged_posts 
		WHERE group_chat_id = ? AND group_message_id = ? AND status = 'pending'
		ORDER BY id DESC LIMIT 1
	`, chatID, messageID).Scan(&fp.ID, &fp.GroupChatID, &fp.GroupMessageID, &fp.ModGroupMessageID, &fp.UserID, &fp.Reason, &fp.Status, &fp.FlaggedAt, &resolvedAt, &fp.ResolvedBy)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if resolvedAt.Valid {
		fp.ResolvedAt = &resolvedAt.Time
	}
	return &fp, nil
}

// GetLatestFlaggedPost retrieves the latest flagged post record for a specific chat message, if any.
func (d *DB) GetLatestFlaggedPost(chatID int64, messageID int) (*FlaggedPost, error) {
	if messageID == 0 {
		return nil, nil
	}
	var fp FlaggedPost
	var resolvedAt sql.NullTime
	err := d.QueryRow(`
		SELECT id, group_chat_id, group_message_id, mod_group_message_id, user_id, reason, status, flagged_at, resolved_at, resolved_by
		FROM flagged_posts 
		WHERE group_chat_id = ? AND group_message_id = ?
		ORDER BY id DESC LIMIT 1
	`, chatID, messageID).Scan(&fp.ID, &fp.GroupChatID, &fp.GroupMessageID, &fp.ModGroupMessageID, &fp.UserID, &fp.Reason, &fp.Status, &fp.FlaggedAt, &resolvedAt, &fp.ResolvedBy)
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if resolvedAt.Valid {
		fp.ResolvedAt = &resolvedAt.Time
	}
	return &fp, nil
}

func (d *DB) CreateResolvedFlaggedPost(chatID int64, messageID int, userID int64, reason string, status string, resolvedBy int64) (*FlaggedPost, error) {
	now := time.Now()
	res, err := d.Exec(`
		INSERT INTO flagged_posts (group_chat_id, group_message_id, user_id, reason, status, flagged_at, resolved_at, resolved_by)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, chatID, messageID, userID, reason, status, now, now, resolvedBy)
	if err != nil {
		return nil, err
	}

	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}

	return &FlaggedPost{
		ID:             id,
		GroupChatID:    chatID,
		GroupMessageID: messageID,
		UserID:         userID,
		Reason:         reason,
		Status:         status,
		FlaggedAt:      now,
		ResolvedAt:     &now,
		ResolvedBy:     resolvedBy,
	}, nil
}

func (d *DB) UpdateFlagModMessageID(flagID int64, modMsgID int) error {
	_, err := d.Exec(`UPDATE flagged_posts SET mod_group_message_id = ? WHERE id = ?`, modMsgID, flagID)
	return err
}

func (d *DB) ResolveFlaggedPost(flagID int64, status string, resolvedBy int64) error {
	now := time.Now()
	res, err := d.Exec(`
		UPDATE flagged_posts 
		SET status = ?, resolved_at = ?, resolved_by = ? 
		WHERE id = ? AND status = 'pending'
	`, status, now, resolvedBy, flagID)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n == 0 {
		return ErrFlagAlreadyResolved
	}
	return nil
}

func (d *DB) GetFlaggedPost(flagID int64) (*FlaggedPost, error) {
	var fp FlaggedPost
	var resolvedAt sql.NullTime
	err := d.QueryRow(`
		SELECT id, group_chat_id, group_message_id, mod_group_message_id, user_id, reason, status, flagged_at, resolved_at, resolved_by
		FROM flagged_posts WHERE id = ?
	`, flagID).Scan(&fp.ID, &fp.GroupChatID, &fp.GroupMessageID, &fp.ModGroupMessageID, &fp.UserID, &fp.Reason, &fp.Status, &fp.FlaggedAt, &resolvedAt, &fp.ResolvedBy)
	if err != nil {
		return nil, err
	}
	if resolvedAt.Valid {
		fp.ResolvedAt = &resolvedAt.Time
	}
	return &fp, nil
}

func (d *DB) GetPendingFlagsCount() (int, error) {
	var count int
	err := d.QueryRow(`SELECT COUNT(*) FROM flagged_posts WHERE status = 'pending'`).Scan(&count)
	return count, err
}

// Retention & Cleanup Methods

func (d *DB) PruneOldMessages(days int) (int64, error) {
	cutoff := time.Now().AddDate(0, 0, -days)
	res, err := d.Exec(`DELETE FROM messages WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func (d *DB) PruneUserPostHistory(maxPostsPerUser int) (int64, error) {
	// Keep latest maxPostsPerUser posts per user across all groups using SQLite window function
	query := `
	DELETE FROM messages
	WHERE id IN (
		SELECT id FROM (
			SELECT id, ROW_NUMBER() OVER (PARTITION BY user_id ORDER BY created_at DESC) as rnum
			FROM messages
		) WHERE rnum > ?
	)
	`
	res, err := d.Exec(query, maxPostsPerUser)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// User Invites Methods

func (d *DB) RecordUserInvite(inviterUserID, invitedUserID, chatID int64) error {
	if inviterUserID == 0 || invitedUserID == 0 || inviterUserID == invitedUserID {
		return nil
	}
	_, err := d.Exec(`
		INSERT INTO user_invites (inviter_user_id, invited_user_id, chat_id, created_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT(inviter_user_id, invited_user_id, chat_id) DO UPDATE SET
			created_at = excluded.created_at
	`, inviterUserID, invitedUserID, chatID, time.Now())
	return err
}

func (d *DB) GetInvitedUserIDs(inviterUserID int64) ([]int64, error) {
	rows, err := d.Query(`SELECT DISTINCT invited_user_id FROM user_invites WHERE inviter_user_id = ?`, inviterUserID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

func (d *DB) GetInviterUserIDs(invitedUserID int64) ([]int64, error) {
	rows, err := d.Query(`SELECT DISTINCT inviter_user_id FROM user_invites WHERE invited_user_id = ?`, invitedUserID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err == nil {
			ids = append(ids, id)
		}
	}
	return ids, nil
}

// GetRecursiveAssociatedUserIDs returns all user IDs associated with rootUserID through the invite graph
// (including invited users/bots, inviters, and sibling invitees).
func (d *DB) GetRecursiveAssociatedUserIDs(rootUserID int64) ([]int64, error) {
	if rootUserID == 0 {
		return nil, nil
	}
	rows, err := d.Query(`
		WITH RECURSIVE assoc(uid) AS (
			SELECT ?
			UNION
			SELECT ui.invited_user_id FROM user_invites ui JOIN assoc a ON ui.inviter_user_id = a.uid WHERE ui.invited_user_id != 0
			UNION
			SELECT ui.inviter_user_id FROM user_invites ui JOIN assoc a ON ui.invited_user_id = a.uid WHERE ui.inviter_user_id != 0
			UNION
			SELECT bu.user_id FROM banned_usernames bu JOIN assoc a ON bu.banned_by_user_id = a.uid WHERE bu.user_id != 0
			UNION
			SELECT bu.banned_by_user_id FROM banned_usernames bu JOIN assoc a ON bu.user_id = a.uid WHERE bu.banned_by_user_id != 0
		)
		SELECT uid FROM assoc WHERE uid != 0
	`, rootUserID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	var result []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		result = append(result, id)
	}
	return result, rows.Err()
}

// Stats

type Stats struct {
	TotalUsers        int `json:"total_users"`
	TotalGroups       int `json:"total_groups"`
	TotalMessages     int `json:"total_messages"`
	PendingFlags      int `json:"pending_flags"`
	ResolvedFlags     int `json:"resolved_flags"`
	TotalUserProfiles int `json:"total_user_profiles"`
}

func (d *DB) GetStats() (*Stats, error) {
	var s Stats
	if err := d.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&s.TotalUsers); err != nil {
		return nil, err
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM groups WHERE is_monitored = 1`).Scan(&s.TotalGroups); err != nil {
		return nil, err
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&s.TotalMessages); err != nil {
		return nil, err
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM flagged_posts WHERE status = 'pending'`).Scan(&s.PendingFlags); err != nil {
		return nil, err
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM flagged_posts WHERE status != 'pending'`).Scan(&s.ResolvedFlags); err != nil {
		return nil, err
	}
	if err := d.QueryRow(`SELECT COUNT(*) FROM user_profiles`).Scan(&s.TotalUserProfiles); err != nil {
		return nil, err
	}
	return &s, nil
}

// User Profile Methods

func (d *DB) SaveUserProfile(p *UserProfile) error {
	now := time.Now()
	if p.FetchedAt.IsZero() {
		p.FetchedAt = now
	}
	p.UpdatedAt = now

	_, err := d.Exec(`
		INSERT INTO user_profiles (
			user_id, username, first_name, last_name, language_code, is_premium, bio,
			has_private_forwards, personal_chat_title, personal_chat_username, business_intro,
			photo_file_id, photo_file_unique_id, photo_small_file_id, photo_small_file_unique_id,
			photo_count, has_photo, not_found, raw_json, fetched_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			username = excluded.username,
			first_name = excluded.first_name,
			last_name = excluded.last_name,
			language_code = CASE WHEN excluded.language_code != '' THEN excluded.language_code ELSE user_profiles.language_code END,
			is_premium = CASE WHEN excluded.is_premium = 1 THEN 1 ELSE user_profiles.is_premium END,
			bio = excluded.bio,
			has_private_forwards = excluded.has_private_forwards,
			personal_chat_title = excluded.personal_chat_title,
			personal_chat_username = excluded.personal_chat_username,
			business_intro = excluded.business_intro,
			photo_file_id = excluded.photo_file_id,
			photo_file_unique_id = excluded.photo_file_unique_id,
			photo_small_file_id = excluded.photo_small_file_id,
			photo_small_file_unique_id = excluded.photo_small_file_unique_id,
			photo_count = excluded.photo_count,
			has_photo = excluded.has_photo,
			not_found = excluded.not_found,
			raw_json = excluded.raw_json,
			fetched_at = excluded.fetched_at,
			updated_at = excluded.updated_at
	`, p.UserID, p.Username, p.FirstName, p.LastName, p.LanguageCode, p.IsPremium, p.Bio,
		p.HasPrivateForwards, p.PersonalChatTitle, p.PersonalChatUsername, p.BusinessIntro,
		p.PhotoFileID, p.PhotoFileUniqueID, p.PhotoSmallFileID, p.PhotoSmallFileUniqueID,
		p.PhotoCount, p.HasPhoto, p.NotFound, p.RawJSON, p.FetchedAt, p.UpdatedAt)
	return err
}

func (d *DB) GetUserProfile(userID int64) (*UserProfile, error) {
	p, err := scanUserProfile(d.QueryRow(`SELECT `+userProfileSelectCols+` FROM user_profiles WHERE user_id = ?`, userID))
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// GetUserProfileByUsername retrieves the cached UserProfile matching the given username.
func (d *DB) GetUserProfileByUsername(username string) (*UserProfile, error) {
	username = strings.TrimLeft(strings.TrimSpace(username), "@ ")
	if username == "" {
		return nil, fmt.Errorf("empty username")
	}
	p, err := scanUserProfile(d.readConn().QueryRow(`SELECT `+userProfileSelectCols+` FROM user_profiles WHERE username = ? COLLATE NOCASE ORDER BY updated_at DESC LIMIT 1`, username))
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// ReputationLog represents a single reputation adjustment audit log entry.
type ReputationLog struct {
	ID           int64     `json:"id"`
	UserID       int64     `json:"user_id"`
	ChangeAmount int       `json:"change_amount"`
	Reason       string    `json:"reason"`
	ByUserID     int64     `json:"by_user_id"`
	CreatedAt    time.Time `json:"created_at"`
}

// GetUserReputationLogs returns the audit history of reputation adjustments for a user.
func (d *DB) GetUserReputationLogs(userID int64, limit int) ([]ReputationLog, error) {
	query := `
		SELECT id, user_id, change_amount, reason, by_user_id, created_at
		FROM reputation_logs
		WHERE user_id = ?
		ORDER BY created_at DESC
	`
	args := []any{userID}
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var logs []ReputationLog
	for rows.Next() {
		var rl ReputationLog
		if err := rows.Scan(&rl.ID, &rl.UserID, &rl.ChangeAmount, &rl.Reason, &rl.ByUserID, &rl.CreatedAt); err != nil {
			return nil, err
		}
		logs = append(logs, rl)
	}
	return logs, rows.Err()
}

// GetUserFlaggedPosts returns the moderation and trigger ban history for a user.
func (d *DB) GetUserFlaggedPosts(userID int64, limit int) ([]FlaggedPost, error) {
	query := `
		SELECT id, group_chat_id, group_message_id, mod_group_message_id, user_id, reason, status, flagged_at, resolved_at, resolved_by
		FROM flagged_posts
		WHERE user_id = ?
		ORDER BY flagged_at DESC
	`
	args := []any{userID}
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var posts []FlaggedPost
	for rows.Next() {
		var fp FlaggedPost
		var resolvedAt sql.NullTime
		if err := rows.Scan(&fp.ID, &fp.GroupChatID, &fp.GroupMessageID, &fp.ModGroupMessageID, &fp.UserID, &fp.Reason, &fp.Status, &fp.FlaggedAt, &resolvedAt, &fp.ResolvedBy); err != nil {
			return nil, err
		}
		if resolvedAt.Valid {
			fp.ResolvedAt = &resolvedAt.Time
		}
		posts = append(posts, fp)
	}
	return posts, rows.Err()
}

// User Join Methods

// LogUserJoin records a channel or group join event for a user.
func (d *DB) LogUserJoin(userID int64, chatID int64, chatTitle, chatType string) error {
	return d.LogUserJoinWithTime(userID, chatID, chatTitle, chatType, time.Now())
}

// LogUserJoinWithTime records a channel or group join event for a user at a specific timestamp.
func (d *DB) LogUserJoinWithTime(userID int64, chatID int64, chatTitle, chatType string, joinedAt time.Time) error {
	return d.LogUserJoinWithMessage(userID, chatID, chatTitle, chatType, 0, joinedAt)
}

// LogUserJoinWithMessage records a join event along with the Telegram join service message ID.
func (d *DB) LogUserJoinWithMessage(userID int64, chatID int64, chatTitle, chatType string, joinMsgID int64, joinedAt time.Time) error {
	return d.logJoin(userID, chatID, chatTitle, chatType, joinMsgID, joinedAt, false)
}

// LogTelegramJoin distinguishes timestamped Telegram updates from imported
// membership snapshots, which do not establish when someone actually joined.
func (d *DB) LogTelegramJoin(userID, chatID int64, chatTitle, chatType string, joinMsgID int64, joinedAt time.Time) error {
	return d.logJoin(userID, chatID, chatTitle, chatType, joinMsgID, joinedAt, true)
}

func (d *DB) logJoin(userID, chatID int64, chatTitle, chatType string, joinMsgID int64, joinedAt time.Time, telegramJoin bool) error {
	if joinedAt.IsZero() {
		joinedAt = time.Now()
	}
	_, err := d.Exec(`
		INSERT INTO user_joins (user_id, chat_id, chat_title, chat_type, join_message_id, joined_at, telegram_join)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, userID, chatID, chatTitle, chatType, joinMsgID, joinedAt, telegramJoin)
	return err
}

// GetPendingJoinMessageCleanups returns join messages ready for inactivity or ban cleanup.
func (d *DB) GetPendingJoinMessageCleanups(now time.Time, minAge, maxAge time.Duration) ([]JoinMessageCleanupCandidate, error) {
	if minAge <= 0 {
		minAge = 6 * time.Hour
	}
	return d.getJoinMessageCleanups(now, minAge, maxAge, 0)
}

// GetUserJoinMessageCleanups returns the join messages eligible for immediate deletion during a ban.
func (d *DB) GetUserJoinMessageCleanups(now time.Time, maxAge time.Duration, userID int64) ([]JoinMessageCleanupCandidate, error) {
	if userID <= 0 {
		return nil, nil
	}
	return d.getJoinMessageCleanups(now, 0, maxAge, userID)
}

func (d *DB) getJoinMessageCleanups(now time.Time, minAge, maxAge time.Duration, userID int64) ([]JoinMessageCleanupCandidate, error) {
	if maxAge <= 0 {
		maxAge = 7 * 24 * time.Hour
	}

	// Stored timestamps can carry different offsets. Use a coarse date cutoff before
	// computing activity, then check the exact deletion window after parsing each timestamp.
	oldestDate := now.UTC().Add(-maxAge).AddDate(0, 0, -1).Format(time.DateOnly)

	query := `
		WITH join_activity AS (
			SELECT uj.id, uj.user_id, uj.chat_id, uj.chat_title, uj.chat_type, uj.join_message_id, uj.joined_at,
			       (SELECT COUNT(*) FROM messages m WHERE m.user_id = uj.user_id AND m.chat_id = uj.chat_id AND m.message_id > uj.join_message_id) AS msg_count,
			       (SELECT COUNT(*) FROM flagged_posts fp WHERE fp.user_id = uj.user_id AND fp.group_chat_id = uj.chat_id
			          AND fp.group_message_id >= uj.join_message_id AND fp.status <> 'approved') AS flagged_count,
			       COALESCE(u.is_banned, 0) AS is_banned, uj.join_msg_cleaned
			FROM user_joins uj
			LEFT JOIN users u ON uj.user_id = u.user_id
			WHERE uj.chat_id < 0 AND uj.join_message_id > 0 AND uj.join_msg_deleted = 0 AND uj.joined_at >= ?
	`
	args := []any{oldestDate}
	if userID != 0 {
		query += ` AND uj.user_id = ?`
		args = append(args, userID)
	}
	query += `
		), notice_activity AS (
			SELECT *, MAX(msg_count > 0 AND flagged_count = 0 AND is_banned = 0)
			          OVER (PARTITION BY chat_id, join_message_id) AS has_clean_activity
			FROM join_activity
		)
		SELECT id, user_id, chat_id, chat_title, chat_type, join_message_id, joined_at,
		       msg_count, flagged_count, is_banned, has_clean_activity
		FROM notice_activity
	`
	if userID == 0 {
		query += ` WHERE join_msg_cleaned = 0 OR is_banned = 1`
	}
	query += ` ORDER BY is_banned DESC, joined_at ASC, id ASC`

	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []JoinMessageCleanupCandidate
	for rows.Next() {
		var c JoinMessageCleanupCandidate
		var rawJoined any
		if err := rows.Scan(
			&c.ID, &c.UserID, &c.ChatID, &c.ChatTitle, &c.ChatType, &c.JoinMessageID, &rawJoined,
			&c.MsgCount, &c.FlaggedCount, &c.IsBanned, &c.HasCleanActivity,
		); err != nil {
			return nil, err
		}
		c.JoinedAt = parseTime(rawJoined)
		if c.JoinedAt.IsZero() {
			continue
		}
		age := now.Sub(c.JoinedAt)
		if age < 0 || age >= maxAge || (!c.IsBanned && age < minAge) {
			continue
		}
		out = append(out, c)
		if userID == 0 && len(out) == 2000 {
			break
		}
	}
	return out, rows.Err()
}

// MarkJoinMessageCleaned records that the inactivity check chose to keep the join message.
func (d *DB) MarkJoinMessageCleaned(id int64) error {
	_, err := d.Exec(`UPDATE user_joins SET join_msg_cleaned = 1 WHERE id = ?`, id)
	return err
}

// MarkJoinMessageDeleted records that the service message is gone for every member listed in it.
func (d *DB) MarkJoinMessageDeleted(chatID int64, messageID int) error {
	_, err := d.Exec(`
		UPDATE user_joins SET join_msg_cleaned = 1, join_msg_deleted = 1
		WHERE chat_id = ? AND join_message_id = ?
	`, chatID, messageID)
	return err
}

// EnsureUserJoin records a channel or group join event for a user if one does not already exist for that (userID, chatID).
func (d *DB) EnsureUserJoin(userID int64, chatID int64, chatTitle, chatType string) error {
	var count int
	err := d.QueryRow(`SELECT COUNT(*) FROM user_joins WHERE user_id = ? AND chat_id = ?`, userID, chatID).Scan(&count)
	if err != nil {
		return err
	}
	if count > 0 {
		return nil
	}
	return d.LogUserJoin(userID, chatID, chatTitle, chatType)
}

// GetUserJoins retrieves recent channel/group joins for a user, ordered from most recent to oldest.
func (d *DB) GetUserJoins(userID int64, limit int) ([]UserJoin, error) {
	query := `
		SELECT id, user_id, chat_id, chat_title, chat_type, joined_at
		FROM user_joins
		WHERE user_id = ?
		ORDER BY joined_at DESC
	`
	args := []any{userID}
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}
	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var joins []UserJoin
	for rows.Next() {
		var uj UserJoin
		var rawJoined any
		if err := rows.Scan(&uj.ID, &uj.UserID, &uj.ChatID, &uj.ChatTitle, &uj.ChatType, &rawJoined); err != nil {
			return nil, err
		}
		uj.JoinedAt = parseTime(rawJoined)
		joins = append(joins, uj)
	}
	return joins, rows.Err()
}

// GetUserJoinCount returns the total number of channel/group joins logged for a user.
func (d *DB) GetUserJoinCount(userID int64) (int, error) {
	var count int
	err := d.QueryRow(`SELECT COUNT(*) FROM user_joins WHERE user_id = ?`, userID).Scan(&count)
	return count, err
}

// PruneOldUserJoins prunes join records older than retentionDays.
func (d *DB) PruneOldUserJoins(days int) (int64, error) {
	cutoff := time.Now().AddDate(0, 0, -days)
	res, err := d.Exec(`DELETE FROM user_joins WHERE joined_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// GetRecentChatJoins retrieves recent user join records in a specific chat within the specified duration.
func (d *DB) GetRecentChatJoins(chatID int64, since time.Duration) ([]UserJoin, error) {
	cutoff := time.Now().Add(-since)
	rows, err := d.Query(`
		SELECT id, user_id, chat_id, chat_title, chat_type, joined_at
		FROM user_joins
		WHERE chat_id = ? AND joined_at >= ?
		ORDER BY joined_at DESC
	`, chatID, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var joins []UserJoin
	for rows.Next() {
		var uj UserJoin
		var rawJoined any
		if err := rows.Scan(&uj.ID, &uj.UserID, &uj.ChatID, &uj.ChatTitle, &uj.ChatType, &rawJoined); err != nil {
			return nil, err
		}
		uj.JoinedAt = parseTime(rawJoined)
		joins = append(joins, uj)
	}
	return joins, nil
}

// Shieldy Message Methods

// SaveShieldyMessage records or updates a Shieldy captcha challenge message in the database.
func (d *DB) SaveShieldyMessage(chatID int64, messageID int, targetUserID int64, targetUsername string, text string, createdAt time.Time) error {
	if createdAt.IsZero() {
		createdAt = time.Now()
	}
	cleanUsername := strings.TrimPrefix(strings.TrimSpace(targetUsername), "@")
	_, err := d.Exec(`
		INSERT INTO shieldy_messages (chat_id, message_id, target_user_id, target_username, text, created_at)
		VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(chat_id, message_id) DO UPDATE SET
			target_user_id = CASE WHEN excluded.target_user_id != 0 THEN excluded.target_user_id ELSE shieldy_messages.target_user_id END,
			target_username = CASE WHEN excluded.target_username != '' THEN excluded.target_username ELSE shieldy_messages.target_username END,
			text = excluded.text
	`, chatID, messageID, targetUserID, cleanUsername, text, createdAt)
	return err
}

// GetShieldyMessagesForUser returns all remembered Shieldy captcha challenge messages for a given user.
// If chatID != 0, it filters specifically for that chat; if chatID == 0, it returns messages across all chats.
func (d *DB) GetShieldyMessagesForUser(chatID int64, userID int64, username string) ([]ShieldyMessage, error) {
	cleanUsername := strings.TrimPrefix(strings.TrimSpace(username), "@")
	var query string
	var args []interface{}

	if chatID != 0 {
		if userID != 0 && cleanUsername != "" {
			query = `SELECT id, chat_id, message_id, target_user_id, target_username, text, created_at
			         FROM shieldy_messages
			         WHERE chat_id = ? AND (target_user_id = ? OR (target_username != '' AND LOWER(target_username) = LOWER(?)))
			         ORDER BY created_at DESC`
			args = []interface{}{chatID, userID, cleanUsername}
		} else if userID != 0 {
			query = `SELECT id, chat_id, message_id, target_user_id, target_username, text, created_at
			         FROM shieldy_messages
			         WHERE chat_id = ? AND target_user_id = ?
			         ORDER BY created_at DESC`
			args = []interface{}{chatID, userID}
		} else if cleanUsername != "" {
			query = `SELECT id, chat_id, message_id, target_user_id, target_username, text, created_at
			         FROM shieldy_messages
			         WHERE chat_id = ? AND target_username != '' AND LOWER(target_username) = LOWER(?)
			         ORDER BY created_at DESC`
			args = []interface{}{chatID, cleanUsername}
		} else {
			return nil, nil
		}
	} else {
		if userID != 0 && cleanUsername != "" {
			query = `SELECT id, chat_id, message_id, target_user_id, target_username, text, created_at
			         FROM shieldy_messages
			         WHERE target_user_id = ? OR (target_username != '' AND LOWER(target_username) = LOWER(?))
			         ORDER BY created_at DESC`
			args = []interface{}{userID, cleanUsername}
		} else if userID != 0 {
			query = `SELECT id, chat_id, message_id, target_user_id, target_username, text, created_at
			         FROM shieldy_messages
			         WHERE target_user_id = ?
			         ORDER BY created_at DESC`
			args = []interface{}{userID}
		} else if cleanUsername != "" {
			query = `SELECT id, chat_id, message_id, target_user_id, target_username, text, created_at
			         FROM shieldy_messages
			         WHERE target_username != '' AND LOWER(target_username) = LOWER(?)
			         ORDER BY created_at DESC`
			args = []interface{}{cleanUsername}
		} else {
			return nil, nil
		}
	}

	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []ShieldyMessage
	for rows.Next() {
		var sm ShieldyMessage
		if err := rows.Scan(&sm.ID, &sm.ChatID, &sm.MessageID, &sm.TargetUserID, &sm.TargetUsername, &sm.Text, &sm.CreatedAt); err != nil {
			return nil, err
		}
		msgs = append(msgs, sm)
	}
	return msgs, nil
}

// GetRecentShieldyMessages returns recent Shieldy captcha challenge messages in a chat within the specified duration.
func (d *DB) GetRecentShieldyMessages(chatID int64, within time.Duration) ([]ShieldyMessage, error) {
	cutoff := time.Now().Add(-within)
	var query string
	var args []interface{}
	if chatID != 0 {
		query = `SELECT id, chat_id, message_id, target_user_id, target_username, text, created_at
		         FROM shieldy_messages
		         WHERE chat_id = ? AND created_at >= ?
		         ORDER BY created_at DESC`
		args = []interface{}{chatID, cutoff}
	} else {
		query = `SELECT id, chat_id, message_id, target_user_id, target_username, text, created_at
		         FROM shieldy_messages
		         WHERE created_at >= ?
		         ORDER BY created_at DESC`
		args = []interface{}{cutoff}
	}

	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var msgs []ShieldyMessage
	for rows.Next() {
		var sm ShieldyMessage
		if err := rows.Scan(&sm.ID, &sm.ChatID, &sm.MessageID, &sm.TargetUserID, &sm.TargetUsername, &sm.Text, &sm.CreatedAt); err != nil {
			return nil, err
		}
		msgs = append(msgs, sm)
	}
	return msgs, nil
}

// GetShieldyMessage retrieves a specific Shieldy message by chat ID and message ID.
func (d *DB) GetShieldyMessage(chatID int64, messageID int) (*ShieldyMessage, error) {
	var sm ShieldyMessage
	err := d.QueryRow(`
		SELECT id, chat_id, message_id, target_user_id, target_username, text, created_at
		FROM shieldy_messages
		WHERE chat_id = ? AND message_id = ?
	`, chatID, messageID).Scan(&sm.ID, &sm.ChatID, &sm.MessageID, &sm.TargetUserID, &sm.TargetUsername, &sm.Text, &sm.CreatedAt)
	if err != nil {
		return nil, err
	}
	return &sm, nil
}

// DeleteShieldyMessage removes a single Shieldy message from the database.
func (d *DB) DeleteShieldyMessage(chatID int64, messageID int) error {
	_, err := d.Exec(`DELETE FROM shieldy_messages WHERE chat_id = ? AND message_id = ?`, chatID, messageID)
	return err
}

// DeleteShieldyMessagesForUser removes all remembered Shieldy messages for a given user.
func (d *DB) DeleteShieldyMessagesForUser(chatID int64, userID int64, username string) error {
	cleanUsername := strings.TrimPrefix(strings.TrimSpace(username), "@")
	if chatID != 0 {
		_, err := d.Exec(`
			DELETE FROM shieldy_messages 
			WHERE chat_id = ? AND (target_user_id = ? OR (target_username != '' AND LOWER(target_username) = LOWER(?)))
		`, chatID, userID, cleanUsername)
		return err
	}
	_, err := d.Exec(`
		DELETE FROM shieldy_messages 
		WHERE target_user_id = ? OR (target_username != '' AND LOWER(target_username) = LOWER(?))
	`, userID, cleanUsername)
	return err
}

// PruneOldShieldyMessages deletes Shieldy messages older than retentionDays.
func (d *DB) PruneOldShieldyMessages(days int) (int64, error) {
	cutoff := time.Now().AddDate(0, 0, -days)
	res, err := d.Exec(`DELETE FROM shieldy_messages WHERE created_at < ?`, cutoff)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// UserFullDump contains comprehensive information about a single Telegram user.
type UserFullDump struct {
	User           *User           `json:"user"`
	Profile        *UserProfile    `json:"profile,omitempty"`
	MessageCount   int             `json:"message_count"`
	RecentMessages []Message       `json:"recent_messages,omitempty"`
	ReputationLogs []ReputationLog `json:"reputation_logs,omitempty"`
	FlaggedPosts   []FlaggedPost   `json:"flagged_posts,omitempty"`
	IsSpamBioMatch bool            `json:"is_spam_bio_match"`
	MatchedBioKws  []string        `json:"matched_bio_keywords,omitempty"`
	IsSuperAdmin   bool            `json:"is_super_admin"`
	ChannelJoins   []UserJoin      `json:"channel_joins,omitempty"`
}

// GetUserFullDump searches for a user by numeric user ID or @username, aggregating all known records.
func (d *DB) GetUserFullDump(identifier string, superAdminID int64, extraKeywords ...string) (*UserFullDump, error) {
	rawIdentifier := identifier
	identifier = strings.TrimSpace(identifier)
	if identifier == "" {
		return nil, fmt.Errorf("user identifier cannot be empty")
	}

	var user *User
	var profile *UserProfile

	// 1. Try parsing as numeric Telegram user ID
	if id, err := strconv.ParseInt(strings.TrimPrefix(identifier, "@"), 10, 64); err == nil && id != 0 {
		u, errUser := d.GetUserByID(id)
		if errUser == nil && u != nil {
			user = u
		}
		p, errProf := d.GetUserProfile(id)
		if errProf == nil && p != nil {
			profile = p
		}
	}

	// 2. If not found by numeric ID, try username lookup
	if user == nil && profile == nil {
		cleanUsername := strings.TrimPrefix(identifier, "@")
		u, errUser := d.GetUserByUsername(cleanUsername)
		if errUser == nil && u != nil {
			user = u
		}
		p, errProf := d.GetUserProfileByUsername(cleanUsername)
		if errProf == nil && p != nil {
			profile = p
		}
	}

	// If we found a profile but no user row yet, check user by profile.UserID
	if user == nil && profile != nil {
		u, errUser := d.GetUserByID(profile.UserID)
		if errUser == nil && u != nil {
			user = u
		}
	}

	// If we found a user row but no profile row yet, check profile by user.UserID
	if user != nil && profile == nil {
		p, errProf := d.GetUserProfile(user.UserID)
		if errProf == nil && p != nil {
			profile = p
		}
	}

	if user == nil && profile == nil {
		return nil, fmt.Errorf("user %q not found in database", rawIdentifier)
	}

	var targetID int64
	if user != nil {
		targetID = user.UserID
	} else if profile != nil {
		targetID = profile.UserID
	}

	// Fallback stub user if user table didn't have record but profile existed
	if user == nil && profile != nil {
		user = &User{
			UserID:    profile.UserID,
			Username:  profile.Username,
			FirstName: profile.FirstName,
			LastName:  profile.LastName,
			CreatedAt: profile.FetchedAt,
			UpdatedAt: profile.UpdatedAt,
		}
	}

	msgCount, _ := d.GetUserMessageCount(targetID)
	recentMsgs, _ := d.GetRecentUserMessages(targetID, 20)
	repLogs, _ := d.GetUserReputationLogs(targetID, 50)
	flaggedPosts, _ := d.GetUserFlaggedPosts(targetID, 50)
	channelJoins, _ := d.GetUserJoins(targetID, 50)

	var isSpamMatch bool
	var matchedKws []string
	if profile != nil {
		dbSnippets, _ := d.GetSpamSnippetStrings()
		allKws := append([]string{}, extraKeywords...)
		allKws = append(allKws, dbSnippets...)
		isSpamMatch, matchedKws = MatchSpamBioProfile(profile, allKws...)
	}

	isSuperAdmin := (superAdminID != 0 && targetID == superAdminID)

	return &UserFullDump{
		User:           user,
		Profile:        profile,
		MessageCount:   msgCount,
		RecentMessages: recentMsgs,
		ReputationLogs: repLogs,
		FlaggedPosts:   flaggedPosts,
		IsSpamBioMatch: isSpamMatch,
		MatchedBioKws:  matchedKws,
		IsSuperAdmin:   isSuperAdmin,
		ChannelJoins:   channelJoins,
	}, nil
}

// MatchSpamBioProfile checks all text fields of a user profile (bio, personal channel title/username, business intro) for spam keywords,
// and checks personal_chat.username against spammy username patterns (starts with letters, ends with digits with delimiters removed).
func MatchSpamBioProfile(p *UserProfile, additionalKeywords ...string) (bool, []string) {
	if p == nil {
		return false, nil
	}
	var texts []string
	if strings.TrimSpace(p.Bio) != "" {
		texts = append(texts, p.Bio)
	}
	if strings.TrimSpace(p.PersonalChatTitle) != "" {
		texts = append(texts, p.PersonalChatTitle)
	}
	if strings.TrimSpace(p.PersonalChatUsername) != "" {
		texts = append(texts, p.PersonalChatUsername)
	}
	if strings.TrimSpace(p.BusinessIntro) != "" {
		texts = append(texts, p.BusinessIntro)
	}

	var matchedKeywords []string
	if len(texts) > 0 {
		combined := strings.Join(texts, " | ")
		isSpam, matched := MatchSpamBioAll(combined, additionalKeywords...)
		if isSpam {
			matchedKeywords = append(matchedKeywords, matched...)
		}
	}

	// Check if personal channel username matches spammy username patterns
	if p.PersonalChatUsername != "" && IsSpammyUsername(p.PersonalChatUsername) {
		cleanHandle := strings.TrimPrefix(strings.TrimSpace(p.PersonalChatUsername), "@")
		matchedKeywords = append(matchedKeywords, fmt.Sprintf("spammy_channel_username:@%s", cleanHandle))
	}

	return len(matchedKeywords) > 0, matchedKeywords
}

// FormatUserDump formats a UserFullDump into a detailed Markdown report.
func FormatUserDump(dump *UserFullDump) string {
	if dump == nil || dump.User == nil {
		return "*(No user data)*\n"
	}

	var sb strings.Builder
	u := dump.User

	handleStr := "-"
	if u.Username != "" {
		handleStr = "@" + u.Username
	}
	fullName := strings.TrimSpace(u.FirstName + " " + u.LastName)
	if fullName == "" {
		fullName = "-"
	}

	role := "Regular User"
	if dump.IsSuperAdmin {
		role = "👑 Super Admin"
	} else if u.IsAdmin {
		role = "🛡️ Bot Administrator"
	}

	status := "🟢 Active / Unbanned"
	if u.IsBanned {
		status = "🚫 Banned"
	}

	langStr := "-"
	if u.LanguageCode != "" {
		langStr = fmt.Sprintf("`%s`", u.LanguageCode)
	}
	premiumStr := "❌ No"
	if u.IsPremium {
		premiumStr = "⭐ Yes (Telegram Premium)"
	}

	sb.WriteString(fmt.Sprintf("# 👤 Telegram User Dossier: %s (ID: `%d`)\n\n", handleStr, u.UserID))

	sb.WriteString("## 📌 Account Overview\n")
	sb.WriteString(fmt.Sprintf("- **User ID**: `%d`\n", u.UserID))
	sb.WriteString(fmt.Sprintf("- **Username**: %s\n", handleStr))
	sb.WriteString(fmt.Sprintf("- **Display Name**: %s\n", fullName))
	sb.WriteString(fmt.Sprintf("- **Reputation**: `%d`\n", u.Reputation))
	sb.WriteString(fmt.Sprintf("- **Warnings**: `%d`\n", u.WarnCount))
	sb.WriteString(fmt.Sprintf("- **Language Code**: %s\n", langStr))
	sb.WriteString(fmt.Sprintf("- **Telegram Premium**: %s\n", premiumStr))
	sb.WriteString(fmt.Sprintf("- **Role**: %s\n", role))
	sb.WriteString(fmt.Sprintf("- **Status**: %s\n", status))
	sb.WriteString(fmt.Sprintf("- **First Seen (Created At)**: %s\n", u.CreatedAt.Format("2006-01-02 15:04:05 MST")))
	sb.WriteString(fmt.Sprintf("- **Last Active (Updated At)**: %s\n\n", u.UpdatedAt.Format("2006-01-02 15:04:05 MST")))

	sb.WriteString("## 📋 Telegram Profile & Bio\n")
	if dump.Profile == nil {
		sb.WriteString("*(No profile cached in database - use `/fetchprofile` or `gogcbot backfill-profiles`)*\n\n")
	} else if dump.Profile.NotFound {
		sb.WriteString("⚠️ **Profile Status**: Not found on Telegram (marked to skip redundant re-fetching)\n")
		sb.WriteString(fmt.Sprintf("- **Last Attempted**: %s\n\n", dump.Profile.FetchedAt.Format("2006-01-02 15:04:05 MST")))
	} else {
		p := dump.Profile
		sb.WriteString("✅ **Profile Status**: Cached in Database\n")
		photoStr := "❌ No photo"
		if p.HasPhoto {
			photoStr = fmt.Sprintf("✅ Yes (%d photos)", p.PhotoCount)
		}
		sb.WriteString(fmt.Sprintf("- **Profile Photo**: %s\n", photoStr))
		if p.PhotoFileID != "" {
			sb.WriteString(fmt.Sprintf("- **Photo File ID (Large)**: `%s`\n", p.PhotoFileID))
		}
		if p.PhotoSmallFileID != "" {
			sb.WriteString(fmt.Sprintf("- **Photo File ID (Small)**: `%s`\n", p.PhotoSmallFileID))
		}
		if p.HasPrivateForwards {
			sb.WriteString("- **Private Forwards**: 🔒 Restricted by user\n")
		}
		if p.PersonalChatTitle != "" || p.PersonalChatUsername != "" {
			chatTitle := p.PersonalChatTitle
			if chatTitle == "" {
				chatTitle = "Personal Channel"
			}
			chatHandle := ""
			if p.PersonalChatUsername != "" {
				chatHandle = fmt.Sprintf(" (@%s)", p.PersonalChatUsername)
			}
			sb.WriteString(fmt.Sprintf("- **Personal Channel**: `%s`%s\n", chatTitle, chatHandle))
		}
		if p.BusinessIntro != "" {
			sb.WriteString(fmt.Sprintf("- **Business Intro**: `%s`\n", escapeMarkdownCell(p.BusinessIntro)))
		}
		sb.WriteString(fmt.Sprintf("- **Last Fetched**: %s\n", p.FetchedAt.Format("2006-01-02 15:04:05 MST")))

		spamFilterStr := "🟢 Clean"
		if dump.IsSpamBioMatch || len(dump.MatchedBioKws) > 0 {
			spamFilterStr = fmt.Sprintf("🚨 Spam Match [Matched: `%s`]", strings.Join(dump.MatchedBioKws, ", "))
		}
		sb.WriteString(fmt.Sprintf("- **Spam Profile Filter**: %s\n", spamFilterStr))

		if strings.TrimSpace(p.Bio) != "" {
			sb.WriteString("- **Bio**:\n```\n")
			sb.WriteString(p.Bio)
			sb.WriteString("\n```\n\n")
		}

		if strings.TrimSpace(p.RawJSON) != "" {
			var prettyJSON bytes.Buffer
			if err := json.Indent(&prettyJSON, []byte(p.RawJSON), "", "  "); err == nil {
				sb.WriteString("- **Raw Telegram Profile JSON**:\n```json\n")
				sb.WriteString(prettyJSON.String())
				sb.WriteString("\n```\n\n")
			} else {
				sb.WriteString("- **Raw Telegram Profile JSON**:\n```json\n")
				sb.WriteString(p.RawJSON)
				sb.WriteString("\n```\n\n")
			}
		}
	}

	// Channel & Group Joins
	sb.WriteString(fmt.Sprintf("## 🚪 Channel & Group Joins (Total Logs: %d)\n", len(dump.ChannelJoins)))
	if len(dump.ChannelJoins) == 0 {
		sb.WriteString("*(No channel joins recorded for this user)*\n\n")
	} else {
		sb.WriteString("| # | Chat ID | Chat Title | Type | Timestamp |\n")
		sb.WriteString("|---|---|---|---|---|\n")
		for i, j := range dump.ChannelJoins {
			typeStr := j.ChatType
			if typeStr == "" {
				typeStr = "-"
			}
			titleStr := escapeMarkdownCell(j.ChatTitle)
			if titleStr == "" {
				titleStr = "-"
			}
			sb.WriteString(fmt.Sprintf("| %d | `%d` | %s | %s | `%s` |\n",
				i+1, j.ChatID, titleStr, typeStr, j.JoinedAt.Format("2006-01-02 15:04:05 MST")))
		}
		sb.WriteString("\n")
	}

	// Messages
	sb.WriteString(fmt.Sprintf("## 💬 Activity & Messages (Total Logged: %d)\n", dump.MessageCount))
	if len(dump.RecentMessages) == 0 {
		sb.WriteString("*(No logged messages for this user)*\n\n")
	} else {
		sb.WriteString("| # | Chat ID | Message ID | Media | Links | Timestamp | Message Content |\n")
		sb.WriteString("|---|---|---|---|---|---|---|\n")
		for i, m := range dump.RecentMessages {
			mediaStr := "No"
			if m.HasMedia {
				mediaStr = "Yes"
			}
			linkStr := "No"
			if m.HasLinks {
				linkStr = "Yes"
			}
			msgText := escapeMarkdownCell(truncateString(m.Text, 80))
			sb.WriteString(fmt.Sprintf("| %d | `%d` | `%d` | %s | %s | `%s` | %s |\n",
				i+1, m.ChatID, m.MessageID, mediaStr, linkStr, m.CreatedAt.Format("2006-01-02 15:04:05 MST"), msgText))
		}
		sb.WriteString("\n")
	}

	// Reputation Logs
	sb.WriteString(fmt.Sprintf("## ⭐ Reputation Audit Trail (Total Logs: %d)\n", len(dump.ReputationLogs)))
	if len(dump.ReputationLogs) == 0 {
		sb.WriteString("*(No reputation changes recorded for this user)*\n\n")
	} else {
		sb.WriteString("| # | Delta | Reason | Action By | Timestamp |\n")
		sb.WriteString("|---|---|---|---|---|\n")
		for i, rl := range dump.ReputationLogs {
			deltaStr := fmt.Sprintf("%+d", rl.ChangeAmount)
			byUserStr := fmt.Sprintf("`%d`", rl.ByUserID)
			if rl.ByUserID == 0 {
				byUserStr = "System (`0`)"
			}
			reasonStr := escapeMarkdownCell(rl.Reason)
			sb.WriteString(fmt.Sprintf("| %d | `%s` | %s | %s | `%s` |\n",
				i+1, deltaStr, reasonStr, byUserStr, rl.CreatedAt.Format("2006-01-02 15:04:05 MST")))
		}
		sb.WriteString("\n")
	}

	// Flagged Posts & Moderation
	sb.WriteString(fmt.Sprintf("## 🚨 Moderation & Flagged Posts (Total Records: %d)\n", len(dump.FlaggedPosts)))
	if len(dump.FlaggedPosts) == 0 {
		sb.WriteString("*(No moderation flags or trigger bans for this user)*\n\n")
	} else {
		sb.WriteString("| # | Flag ID | Chat ID | Message ID | Status | Reason | Resolved By | Timestamp |\n")
		sb.WriteString("|---|---|---|---|---|---|---|---|\n")
		for i, fp := range dump.FlaggedPosts {
			reasonStr := escapeMarkdownCell(fp.Reason)
			statusStr := fp.Status
			switch statusStr {
			case "banned":
				statusStr = "🚫 banned"
			case "approved":
				statusStr = "✅ approved"
			case "deleted":
				statusStr = "🗑️ deleted"
			}
			resolvedByStr := fmt.Sprintf("`%d`", fp.ResolvedBy)
			sb.WriteString(fmt.Sprintf("| %d | `%d` | `%d` | `%d` | %s | %s | %s | `%s` |\n",
				i+1, fp.ID, fp.GroupChatID, fp.GroupMessageID, statusStr, reasonStr, resolvedByStr, fp.FlaggedAt.Format("2006-01-02 15:04:05 MST")))
		}
		sb.WriteString("\n")
	}

	return sb.String()
}

func (d *DB) GetUsersWithoutProfile(limit int) ([]User, error) {
	query := `
		SELECT u.user_id, u.username, u.first_name, u.last_name, u.language_code, u.is_premium, u.reputation, u.warn_count, u.is_banned, u.is_admin, u.created_at, u.updated_at
		FROM users u
		LEFT JOIN user_profiles p ON u.user_id = p.user_id
		WHERE p.user_id IS NULL
		ORDER BY u.reputation DESC, u.created_at DESC
	`
	var args []any
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.UserID, &u.Username, &u.FirstName, &u.LastName, &u.LanguageCode, &u.IsPremium, &u.Reputation, &u.WarnCount, &u.IsBanned, &u.IsAdmin, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// GetLowRepUsersForRescan queries unbanned, non-admin users with reputation <= maxRep
// whose profile was fetched before cutoff (or never fetched). If cutoff is zero, the time filter is bypassed.
func (d *DB) GetLowRepUsersForRescan(maxRep int, cutoff time.Time, limit int) ([]User, error) {
	var query string
	var args []interface{}

	if cutoff.IsZero() {
		query = `
			SELECT u.user_id, u.username, u.first_name, u.last_name, u.language_code, u.is_premium, u.reputation, u.warn_count, u.is_banned, u.is_admin, u.created_at, u.updated_at
			FROM users u
			LEFT JOIN user_profiles p ON u.user_id = p.user_id
			WHERE u.is_banned = 0 AND u.is_admin = 0 AND u.reputation <= ?
			ORDER BY u.reputation ASC, u.user_id DESC
		`
		args = append(args, maxRep)
	} else {
		query = `
			SELECT DISTINCT u.user_id, u.username, u.first_name, u.last_name, u.language_code, u.is_premium, u.reputation, u.warn_count, u.is_banned, u.is_admin, u.created_at, u.updated_at
			FROM users u
			LEFT JOIN user_profiles p ON u.user_id = p.user_id
			WHERE u.is_banned = 0 AND u.is_admin = 0 AND u.reputation <= ?
			  AND (
			      p.fetched_at IS NULL
			      OR p.fetched_at < ?
			      OR u.user_id IN (
			          SELECT DISTINCT uj.user_id FROM user_joins uj
			          JOIN groups g ON uj.chat_id = g.chat_id
			          WHERE g.is_monitored = 1 AND g.is_primary = 0
			      )
			      OR u.user_id IN (
			          SELECT DISTINCT m.user_id FROM messages m
			          JOIN groups g ON m.chat_id = g.chat_id
			          WHERE g.is_monitored = 1 AND g.is_primary = 0
			      )
			  )
			ORDER BY u.reputation ASC, u.user_id DESC
		`
		args = append(args, maxRep, cutoff)
	}

	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		var u User
		if err := rows.Scan(&u.UserID, &u.Username, &u.FirstName, &u.LastName, &u.LanguageCode, &u.IsPremium, &u.Reputation, &u.WarnCount, &u.IsBanned, &u.IsAdmin, &u.CreatedAt, &u.UpdatedAt); err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

// GetSleeperRescanCandidates returns unbanned, non-admin users with reputation <= maxRep
// who joined within slowWindow (default 24h) and are due for a profile rescan:
//   - within fastWindow (default 1h) of joining: due every fastInterval (default 5m)
//   - between fastWindow and slowWindow: due every slowInterval (default 1h)
func (d *DB) GetSleeperRescanCandidates(maxRep int, now time.Time, fastInterval, fastWindow, slowInterval, slowWindow time.Duration) ([]User, error) {
	if fastInterval <= 0 {
		fastInterval = 5 * time.Minute
	}
	if fastWindow <= 0 {
		fastWindow = 1 * time.Hour
	}
	if slowInterval <= 0 {
		slowInterval = 1 * time.Hour
	}
	if slowWindow <= 0 {
		slowWindow = 24 * time.Hour
	}

	query := `
		SELECT u.user_id, u.username, u.first_name, u.last_name, u.language_code, u.is_premium,
		       u.reputation, u.warn_count, u.is_banned, u.is_admin, u.created_at, u.updated_at,
		       COALESCE((SELECT MAX(uj.joined_at) FROM user_joins uj WHERE uj.user_id = u.user_id), u.created_at) AS joined_at,
		       COALESCE(p.fetched_at, '') AS fetched_at
		FROM users u
		LEFT JOIN user_profiles p ON u.user_id = p.user_id
		WHERE u.is_banned = 0 AND u.is_admin = 0 AND u.reputation <= ?
		ORDER BY u.created_at DESC
		LIMIT 2000
	`
	rows, err := d.Query(query, maxRep)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var candidates []User
	for rows.Next() {
		var u User
		var rawJoinedAt, rawFetchedAt any
		if err := rows.Scan(
			&u.UserID, &u.Username, &u.FirstName, &u.LastName, &u.LanguageCode, &u.IsPremium,
			&u.Reputation, &u.WarnCount, &u.IsBanned, &u.IsAdmin, &u.CreatedAt, &u.UpdatedAt,
			&rawJoinedAt, &rawFetchedAt,
		); err != nil {
			return nil, err
		}

		joinedAt := parseTime(rawJoinedAt)
		if joinedAt.IsZero() {
			joinedAt = u.CreatedAt
		}
		age := now.Sub(joinedAt)
		if age < 0 || age > slowWindow {
			continue
		}

		requiredInterval := slowInterval
		if age <= fastWindow {
			requiredInterval = fastInterval
		}

		fetchedAt := parseTime(rawFetchedAt)
		if fetchedAt.IsZero() || now.Sub(fetchedAt) >= requiredInterval {
			candidates = append(candidates, u)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return candidates, nil
}

func (d *DB) GetAllUserProfiles(limit int) ([]UserProfile, error) {
	query := `SELECT ` + userProfileSelectCols + ` FROM user_profiles ORDER BY updated_at DESC`
	var args []any
	if limit > 0 {
		query += " LIMIT ?"
		args = append(args, limit)
	}

	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var profiles []UserProfile
	for rows.Next() {
		p, err := scanUserProfile(rows)
		if err != nil {
			return nil, err
		}
		profiles = append(profiles, p)
	}
	return profiles, rows.Err()
}

func (d *DB) GetUserProfileCount() (int, error) {
	var count int
	err := d.QueryRow(`SELECT COUNT(*) FROM user_profiles`).Scan(&count)
	return count, err
}

// User Directory Report Types and Methods

// UserReportItem holds comprehensive metadata for good and bad users.
type UserReportItem struct {
	UserID       int64     `json:"user_id"`
	Username     string    `json:"username"`
	FirstName    string    `json:"first_name"`
	LastName     string    `json:"last_name"`
	Reputation   int       `json:"reputation"`
	WarnCount    int       `json:"warn_count"`
	IsBanned     bool      `json:"is_banned"`
	IsAdmin      bool      `json:"is_admin"`
	IsSuperAdmin bool      `json:"is_super_admin"`
	Role         string    `json:"role"`
	MessageCount int       `json:"message_count"`
	CreatedAt    time.Time `json:"created_at"`
	UpdatedAt    time.Time `json:"updated_at"`

	// Ban / Moderation metadata (for bad users)
	IsManualBan  bool       `json:"is_manual_ban"`  // Banned manually by moderator or command
	IsTriggerBan bool       `json:"is_trigger_ban"` // Banned by automated detection trigger
	BanType      string     `json:"ban_type"`       // "Manual (Moderator)", "Manual (Command)", "Automated Trigger", "Banned"
	BannedBy     int64      `json:"banned_by,omitempty"`
	BannedByName string     `json:"banned_by_name,omitempty"`
	BanReason    string     `json:"ban_reason,omitempty"`
	BannedAt     *time.Time `json:"banned_at,omitempty"`
	TriggerName  string     `json:"trigger_name,omitempty"`

	// Good user metadata
	ApprovalCount int    `json:"approval_count"` // Number of moderator approvals received
	ShieldyBonus  bool   `json:"shieldy_bonus"`  // True if received Shieldy verification bonus
	Notes         string `json:"notes,omitempty"`
}

// UserReportOptions configures user directory report generation.
type UserReportOptions struct {
	SuperAdminID   int64  `json:"super_admin_id"`
	GoodOnly       bool   `json:"good_only"`
	BadOnly        bool   `json:"bad_only"`
	ManualBansOnly bool   `json:"manual_bans_only"`
	Limit          int    `json:"limit"`
	DatabaseName   string `json:"database_name"`
}

// GetUserDirectoryReport retrieves and classifies all known users into good and bad users with rich metadata.
func (d *DB) GetUserDirectoryReport(superAdminID int64) ([]UserReportItem, []UserReportItem, error) {
	// 1. Fetch all users
	rows, err := d.readConn().Query(`
		SELECT user_id, username, first_name, last_name, reputation, warn_count, is_banned, is_admin, created_at, updated_at
		FROM users
		ORDER BY reputation DESC, created_at DESC
	`)
	if err != nil {
		return nil, nil, fmt.Errorf("failed to query users: %w", err)
	}
	defer rows.Close()

	goodUsers := make([]UserReportItem, 0)
	badUsers := make([]UserReportItem, 0)

	var allUsers []User
	userMap := make(map[int64]*User)
	for rows.Next() {
		var u User
		var rawCreatedAt, rawUpdatedAt any
		if err := rows.Scan(&u.UserID, &u.Username, &u.FirstName, &u.LastName, &u.Reputation, &u.WarnCount, &u.IsBanned, &u.IsAdmin, &rawCreatedAt, &rawUpdatedAt); err != nil {
			rows.Close()
			return nil, nil, fmt.Errorf("failed to scan user: %w", err)
		}
		u.CreatedAt = parseTime(rawCreatedAt)
		u.UpdatedAt = parseTime(rawUpdatedAt)
		allUsers = append(allUsers, u)
		userCopy := u
		userMap[u.UserID] = &userCopy
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, nil, err
	}
	rows.Close()

	// 2. Fetch message counts per user
	msgCounts := make(map[int64]int)
	msgRows, err := d.readConn().Query(`SELECT user_id, COUNT(*) FROM messages GROUP BY user_id`)
	if err != nil {
		return nil, nil, fmt.Errorf("query message counts: %w", err)
	}
	for msgRows.Next() {
		var uid int64
		var cnt int
		if err := msgRows.Scan(&uid, &cnt); err != nil {
			_ = msgRows.Close()
			return nil, nil, fmt.Errorf("scan message count: %w", err)
		}
		msgCounts[uid] = cnt
	}
	if err := msgRows.Err(); err != nil {
		_ = msgRows.Close()
		return nil, nil, fmt.Errorf("iterate message counts: %w", err)
	}
	_ = msgRows.Close()

	// 3. Fetch flagged posts for ban resolutions
	type flagBanInfo struct {
		reason     string
		resolvedBy int64
		resolvedAt *time.Time
	}
	flagBans := make(map[int64]flagBanInfo)
	fpRows, err := d.readConn().Query(`
		SELECT user_id, reason, status, resolved_by, resolved_at
		FROM flagged_posts
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, nil, fmt.Errorf("query flagged posts: %w", err)
	}
	for fpRows.Next() {
		var uid int64
		var reason, status string
		var resolvedBy int64
		var rawResolvedAt any
		if err := fpRows.Scan(&uid, &reason, &status, &resolvedBy, &rawResolvedAt); err != nil {
			_ = fpRows.Close()
			return nil, nil, fmt.Errorf("scan flagged post: %w", err)
		}
		if status == "banned" {
			var resAt *time.Time
			if t := parseTime(rawResolvedAt); !t.IsZero() {
				resAt = &t
			}
			flagBans[uid] = flagBanInfo{
				reason:     reason,
				resolvedBy: resolvedBy,
				resolvedAt: resAt,
			}
		}
	}
	if err := fpRows.Err(); err != nil {
		_ = fpRows.Close()
		return nil, nil, fmt.Errorf("iterate flagged posts: %w", err)
	}
	_ = fpRows.Close()

	// 4. Fetch reputation logs for approvals, shieldy verification, and ban logs
	approvalCounts := make(map[int64]int)
	shieldyBonus := make(map[int64]bool)
	repBanLogs := make(map[int64]RepLog)

	rlRows, err := d.readConn().Query(`
		SELECT id, user_id, change_amount, reason, by_user_id, created_at
		FROM reputation_logs
		ORDER BY id ASC
	`)
	if err != nil {
		return nil, nil, fmt.Errorf("query reputation logs: %w", err)
	}
	for rlRows.Next() {
		var rl RepLog
		var rawCreatedAt any
		if err := rlRows.Scan(&rl.ID, &rl.UserID, &rl.ChangeAmount, &rl.Reason, &rl.ByUserID, &rawCreatedAt); err != nil {
			_ = rlRows.Close()
			return nil, nil, fmt.Errorf("scan reputation log: %w", err)
		}
		rl.CreatedAt = parseTime(rawCreatedAt)

		if strings.HasPrefix(rl.Reason, "Approved by moderator") {
			approvalCounts[rl.UserID]++
		}
		if strings.HasPrefix(rl.Reason, "Shieldy verification") {
			shieldyBonus[rl.UserID] = true
		}
		if strings.Contains(rl.Reason, "Banned by moderator") ||
			strings.Contains(rl.Reason, "Banned by command") ||
			strings.Contains(rl.Reason, "trigger") ||
			strings.Contains(rl.Reason, "Detection trigger") {
			repBanLogs[rl.UserID] = rl
		}
	}
	if err := rlRows.Err(); err != nil {
		_ = rlRows.Close()
		return nil, nil, fmt.Errorf("iterate reputation logs: %w", err)
	}
	_ = rlRows.Close()

	// 5. Categorize each user into Good or Bad user
	for _, u := range allUsers {
		item := UserReportItem{
			UserID:        u.UserID,
			Username:      u.Username,
			FirstName:     u.FirstName,
			LastName:      u.LastName,
			Reputation:    u.Reputation,
			WarnCount:     u.WarnCount,
			IsBanned:      u.IsBanned,
			IsAdmin:       u.IsAdmin,
			MessageCount:  msgCounts[u.UserID],
			CreatedAt:     u.CreatedAt,
			UpdatedAt:     u.UpdatedAt,
			ApprovalCount: approvalCounts[u.UserID],
			ShieldyBonus:  shieldyBonus[u.UserID],
		}

		if superAdminID != 0 && u.UserID == superAdminID {
			item.IsSuperAdmin = true
			item.Role = "Super Admin 👑"
		} else if u.IsAdmin {
			item.Role = "Bot Admin 🛡️"
		} else if item.ApprovalCount > 0 {
			item.Role = "Approved Member ✅"
		} else if item.ShieldyBonus {
			item.Role = "Verified Member 🛡️"
		} else {
			item.Role = "Member"
		}

		if u.IsBanned {
			// Populate ban metadata
			if fb, ok := flagBans[u.UserID]; ok {
				if fb.resolvedBy == 0 || strings.Contains(fb.reason, "trigger") || strings.Contains(fb.reason, "Detection trigger") {
					item.IsTriggerBan = true
					item.BanType = "Automated Trigger"
					item.BanReason = fb.reason
					item.TriggerName = extractTriggerName(fb.reason)
					item.BannedAt = fb.resolvedAt
				} else {
					item.IsManualBan = true
					item.BanType = "Manual (Moderator)"
					item.BannedBy = fb.resolvedBy
					item.BanReason = fb.reason
					item.BannedAt = fb.resolvedAt
				}
			} else if rl, ok := repBanLogs[u.UserID]; ok {
				if strings.Contains(rl.Reason, "Banned by moderator") {
					item.IsManualBan = true
					item.BanType = "Manual (Moderator)"
					item.BannedBy = rl.ByUserID
					item.BanReason = "Banned by moderator"
					item.BannedAt = &rl.CreatedAt
				} else if strings.Contains(rl.Reason, "Banned by command") {
					item.IsManualBan = true
					item.BanType = "Manual (Command)"
					item.BannedBy = rl.ByUserID
					item.BanReason = "Banned via admin command"
					item.BannedAt = &rl.CreatedAt
				} else if strings.Contains(rl.Reason, "trigger") || strings.Contains(rl.Reason, "Detection trigger") {
					item.IsTriggerBan = true
					item.BanType = "Automated Trigger"
					item.BanReason = rl.Reason
					item.TriggerName = extractTriggerName(rl.Reason)
					item.BannedAt = &rl.CreatedAt
				} else {
					item.BanType = "Banned"
					item.BanReason = rl.Reason
					item.BannedAt = &rl.CreatedAt
				}
			} else {
				item.BanType = "Banned"
				item.BanReason = "Banned"
				item.BannedAt = &u.UpdatedAt
			}

			// Format moderator name if banned by someone
			if item.BannedBy != 0 {
				if mod, ok := userMap[item.BannedBy]; ok {
					if mod.Username != "" {
						item.BannedByName = fmt.Sprintf("@%s (`%d`)", mod.Username, item.BannedBy)
					} else {
						modName := strings.TrimSpace(mod.FirstName + " " + mod.LastName)
						if modName == "" {
							modName = fmt.Sprintf("User %d", item.BannedBy)
						}
						item.BannedByName = fmt.Sprintf("%s (`%d`)", modName, item.BannedBy)
					}
				} else {
					item.BannedByName = fmt.Sprintf("`%d`", item.BannedBy)
				}
			} else if item.IsTriggerBan {
				item.BannedByName = "System / Detector"
			}

			badUsers = append(badUsers, item)
		} else {
			// Good user notes
			var notes []string
			if item.ApprovalCount > 0 {
				notes = append(notes, fmt.Sprintf("Approved by mod (x%d)", item.ApprovalCount))
			}
			if item.ShieldyBonus {
				notes = append(notes, "Shieldy verified")
			}
			if len(notes) > 0 {
				item.Notes = strings.Join(notes, "; ")
			}

			goodUsers = append(goodUsers, item)
		}
	}

	// Include pre-banned bot usernames awaiting join
	bannedRecs, err := d.GetBannedUsernames()
	if err != nil {
		return nil, nil, fmt.Errorf("get banned usernames: %w", err)
	}
	for _, bRec := range bannedRecs {
		if bRec.UserID != 0 && userMap[bRec.UserID] != nil {
			continue
		}
		bannedBy := "System / Detector"
		if bRec.BannedByUserID != 0 {
			if inviter, ok := userMap[bRec.BannedByUserID]; ok && inviter != nil {
				bannedBy = inviter.DisplayName()
			} else {
				bannedBy = fmt.Sprintf("User %d", bRec.BannedByUserID)
			}
		}
		botItem := UserReportItem{
			UserID:       bRec.UserID,
			Username:     bRec.Username,
			FirstName:    "[Pre-banned Bot]",
			LastName:     "",
			Reputation:   0,
			IsBanned:     true,
			IsTriggerBan: true,
			TriggerName:  "new_user_mention",
			BanType:      "Automated Trigger (Pre-ban)",
			BanReason:    bRec.Reason,
			BannedByName: bannedBy,
			BannedAt:     &bRec.CreatedAt,
			CreatedAt:    bRec.CreatedAt,
			UpdatedAt:    bRec.UpdatedAt,
		}
		badUsers = append(badUsers, botItem)
	}

	// Sort good users: SuperAdmin first, then BotAdmin, then Reputation DESC, MessageCount DESC, CreatedAt DESC
	sort.SliceStable(goodUsers, func(i, j int) bool {
		if goodUsers[i].IsSuperAdmin != goodUsers[j].IsSuperAdmin {
			return goodUsers[i].IsSuperAdmin
		}
		if goodUsers[i].IsAdmin != goodUsers[j].IsAdmin {
			return goodUsers[i].IsAdmin
		}
		if goodUsers[i].Reputation != goodUsers[j].Reputation {
			return goodUsers[i].Reputation > goodUsers[j].Reputation
		}
		if goodUsers[i].MessageCount != goodUsers[j].MessageCount {
			return goodUsers[i].MessageCount > goodUsers[j].MessageCount
		}
		return goodUsers[i].CreatedAt.After(goodUsers[j].CreatedAt)
	})

	// Sort bad users: Manual bans first, then Trigger bans; within group, most recently banned first
	sort.SliceStable(badUsers, func(i, j int) bool {
		if badUsers[i].IsManualBan != badUsers[j].IsManualBan {
			return badUsers[i].IsManualBan
		}
		if badUsers[i].IsTriggerBan != badUsers[j].IsTriggerBan {
			return badUsers[i].IsTriggerBan
		}
		var tI, tJ time.Time
		if badUsers[i].BannedAt != nil {
			tI = *badUsers[i].BannedAt
		} else {
			tI = badUsers[i].UpdatedAt
		}
		if badUsers[j].BannedAt != nil {
			tJ = *badUsers[j].BannedAt
		} else {
			tJ = badUsers[j].UpdatedAt
		}
		return tI.After(tJ)
	})

	return goodUsers, badUsers, nil
}

// GenerateUserDirectoryMarkdown formats the user directory report into structured GitHub Flavored Markdown.
func GenerateUserDirectoryMarkdown(goodUsers []UserReportItem, badUsers []UserReportItem, opts UserReportOptions) string {
	var sb strings.Builder

	dbName := opts.DatabaseName
	if dbName == "" {
		dbName = "SQLite Database"
	}

	totalUsers := len(goodUsers) + len(badUsers)

	// Partition bad users for detailed reporting
	var manualBans []UserReportItem
	var triggerBans []UserReportItem
	var otherBans []UserReportItem
	for _, b := range badUsers {
		if b.IsManualBan {
			manualBans = append(manualBans, b)
		} else if b.IsTriggerBan {
			triggerBans = append(triggerBans, b)
		} else {
			otherBans = append(otherBans, b)
		}
	}

	sb.WriteString("# 📋 GoGCBot User Directory\n\n")
	sb.WriteString(fmt.Sprintf("- **Generated At**: %s\n", time.Now().Format("2006-01-02 15:04:05 MST")))
	sb.WriteString(fmt.Sprintf("- **Database**: `%s`\n", dbName))
	sb.WriteString(fmt.Sprintf("- **Total Tracked Users**: %d (%d Known Good, %d Known Bad [%d Manual Moderator Bans, %d Automated Trigger Bans])\n\n",
		totalUsers, len(goodUsers), len(badUsers), len(manualBans), len(triggerBans)))

	// Section 1: Known Good Users
	if !opts.BadOnly && !opts.ManualBansOnly {
		displayGood := goodUsers
		if opts.Limit > 0 && len(displayGood) > opts.Limit {
			displayGood = displayGood[:opts.Limit]
		}

		sb.WriteString(fmt.Sprintf("## 🟢 Known Good Users (%d)\n\n", len(goodUsers)))
		if len(displayGood) == 0 {
			sb.WriteString("*No users in this category.*\n\n")
		} else {
			sb.WriteString("| # | User ID | Username | Display Name | Role | Rep | Warns | Messages | Notes | First Seen | Last Active |\n")
			sb.WriteString("|---|---|---|---|---|---|---|---|---|---|---|\n")
			for i, u := range displayGood {
				username := "-"
				if u.Username != "" {
					username = "@" + escapeMarkdownCell(u.Username)
				}
				name := strings.TrimSpace(u.FirstName + " " + u.LastName)
				if name == "" {
					name = "-"
				}
				notes := u.Notes
				if notes == "" {
					notes = "-"
				}

				firstSeen := "-"
				if !u.CreatedAt.IsZero() {
					firstSeen = u.CreatedAt.Format("2006-01-02 15:04")
				}
				lastActive := "-"
				if !u.UpdatedAt.IsZero() {
					lastActive = u.UpdatedAt.Format("2006-01-02 15:04")
				}

				sb.WriteString(fmt.Sprintf("| %d | `%d` | %s | %s | %s | %d | %d | %d | %s | %s | %s |\n",
					i+1, u.UserID, username, escapeMarkdownCell(name), u.Role, u.Reputation, u.WarnCount, u.MessageCount,
					escapeMarkdownCell(notes), firstSeen, lastActive))
			}
			sb.WriteString("\n")
		}
	}

	// Section 2: Known Bad Users
	if !opts.GoodOnly {
		sb.WriteString(fmt.Sprintf("## 🔴 Known Bad Users (%d)\n\n", len(badUsers)))

		// Sub-section 2a: Manually Banned by Moderators
		displayManual := manualBans
		if opts.Limit > 0 && len(displayManual) > opts.Limit {
			displayManual = displayManual[:opts.Limit]
		}
		sb.WriteString(fmt.Sprintf("### 🔨 Manually Banned by Moderators (%d)\n\n", len(manualBans)))
		sb.WriteString("> Users reviewed and manually banned by moderators or admin commands.\n\n")

		if len(displayManual) == 0 {
			sb.WriteString("*No users in this category.*\n\n")
		} else {
			sb.WriteString("| # | User ID | Username | Display Name | Banned By | Ban Reason | Rep | Warns | Messages | Banned Date |\n")
			sb.WriteString("|---|---|---|---|---|---|---|---|---|---|\n")
			for i, u := range displayManual {
				username := "-"
				if u.Username != "" {
					username = "@" + escapeMarkdownCell(u.Username)
				}
				name := strings.TrimSpace(u.FirstName + " " + u.LastName)
				if name == "" {
					name = "-"
				}
				bannedBy := u.BannedByName
				if bannedBy == "" {
					bannedBy = "-"
				}
				banReason := u.BanReason
				if banReason == "" {
					banReason = "Banned by moderator"
				}
				banDate := "-"
				if u.BannedAt != nil && !u.BannedAt.IsZero() {
					banDate = u.BannedAt.Format("2006-01-02 15:04")
				} else if !u.UpdatedAt.IsZero() {
					banDate = u.UpdatedAt.Format("2006-01-02 15:04")
				}

				sb.WriteString(fmt.Sprintf("| %d | `%d` | %s | %s | %s | %s | %d | %d | %d | %s |\n",
					i+1, u.UserID, username, escapeMarkdownCell(name), bannedBy, escapeMarkdownCell(banReason),
					u.Reputation, u.WarnCount, u.MessageCount, banDate))
			}
			sb.WriteString("\n")
		}

		if !opts.ManualBansOnly {
			// Sub-section 2b: Automatically Banned by Detection Triggers
			displayTrigger := triggerBans
			if opts.Limit > 0 && len(displayTrigger) > opts.Limit {
				displayTrigger = displayTrigger[:opts.Limit]
			}
			sb.WriteString(fmt.Sprintf("### 🤖 Automatically Banned by Detection Triggers (%d)\n\n", len(triggerBans)))
			sb.WriteString("> Users caught and banned by automated spam and detection triggers.\n\n")

			if len(displayTrigger) == 0 {
				sb.WriteString("*No users in this category.*\n\n")
			} else {
				sb.WriteString("| # | User ID | Username | Display Name | Trigger | Reason | Rep | Warns | Messages | Trigger Date |\n")
				sb.WriteString("|---|---|---|---|---|---|---|---|---|---|\n")
				for i, u := range displayTrigger {
					username := "-"
					if u.Username != "" {
						username = "@" + escapeMarkdownCell(u.Username)
					}
					name := strings.TrimSpace(u.FirstName + " " + u.LastName)
					if name == "" {
						name = "-"
					}
					trigger := u.TriggerName
					if trigger == "" {
						trigger = "detector"
					}
					reason := u.BanReason
					if reason == "" {
						reason = "Trigger ban"
					}
					triggerDate := "-"
					if u.BannedAt != nil && !u.BannedAt.IsZero() {
						triggerDate = u.BannedAt.Format("2006-01-02 15:04")
					} else if !u.UpdatedAt.IsZero() {
						triggerDate = u.UpdatedAt.Format("2006-01-02 15:04")
					}

					idStr := fmt.Sprintf("`%d`", u.UserID)
					if u.UserID == 0 {
						idStr = "`awaiting join`"
					}
					sb.WriteString(fmt.Sprintf("| %d | %s | %s | %s | `%s` | %s | %d | %d | %d | %s |\n",
						i+1, idStr, username, escapeMarkdownCell(name), escapeMarkdownCell(trigger), escapeMarkdownCell(reason),
						u.Reputation, u.WarnCount, u.MessageCount, triggerDate))
				}
				sb.WriteString("\n")
			}

			// Sub-section 2c: Other Banned Users (if any)
			if len(otherBans) > 0 {
				displayOther := otherBans
				if opts.Limit > 0 && len(displayOther) > opts.Limit {
					displayOther = displayOther[:opts.Limit]
				}
				sb.WriteString(fmt.Sprintf("### 🚫 Other Banned Users (%d)\n\n", len(otherBans)))
				sb.WriteString("| # | User ID | Username | Display Name | Reason | Rep | Warns | Messages | Date |\n")
				sb.WriteString("|---|---|---|---|---|---|---|---|---|\n")
				for i, u := range displayOther {
					username := "-"
					if u.Username != "" {
						username = "@" + escapeMarkdownCell(u.Username)
					}
					name := strings.TrimSpace(u.FirstName + " " + u.LastName)
					if name == "" {
						name = "-"
					}
					date := "-"
					if u.BannedAt != nil && !u.BannedAt.IsZero() {
						date = u.BannedAt.Format("2006-01-02 15:04")
					} else if !u.UpdatedAt.IsZero() {
						date = u.UpdatedAt.Format("2006-01-02 15:04")
					}

					sb.WriteString(fmt.Sprintf("| %d | `%d` | %s | %s | %s | %d | %d | %d | %s |\n",
						i+1, u.UserID, username, escapeMarkdownCell(name), escapeMarkdownCell(u.BanReason),
						u.Reputation, u.WarnCount, u.MessageCount, date))
				}
				sb.WriteString("\n")
			}
		}
	}

	return sb.String()
}

// Helpers

func parseTime(val any) time.Time {
	if val == nil {
		return time.Time{}
	}
	switch t := val.(type) {
	case time.Time:
		return t
	case *time.Time:
		if t != nil {
			return *t
		}
		return time.Time{}
	case string:
		return parseTimeString(t)
	case []byte:
		return parseTimeString(string(t))
	default:
		return time.Time{}
	}
}

func parseTimeString(s string) time.Time {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}
	}
	if idx := strings.Index(s, " m="); idx != -1 {
		s = s[:idx]
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999 -0700 MST",
		"2006-01-02 15:04:05.999999999 -0700 -0700",
		"2006-01-02 15:04:05.999999999 -0700 -07",
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05 -0700 MST",
		"2006-01-02 15:04:05 -0700 -0700",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func escapeMarkdownCell(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "-"
	}
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	return s
}

func extractTriggerName(reason string) string {
	start := strings.Index(reason, "(")
	end := strings.Index(reason, ")")
	if start != -1 && end != -1 && end > start+1 {
		return reason[start+1 : end]
	}
	if strings.Contains(reason, "cjk") {
		return "new_user_cjk"
	}
	if strings.Contains(reason, "chinese") {
		return "new_user_chinese"
	}
	if strings.Contains(reason, "russian") {
		return "new_user_russian"
	}
	if strings.Contains(reason, "cyrillic") {
		return "new_user_cyrillic"
	}
	return "detection_trigger"
}

// Spam Bio Tracking Types and Methods

// SpamBioKeywords contains common promotional, discount card, gift card, and syndicate scam terms seen in Telegram bio spam.
var SpamBioKeywords = []string{
	"点我",
	"锦鲤代发",
	"代发",
	"油卡",
	"础油卡",
	"加油卡",
	"中石化",
	"中石油",
	"E卡",
	"e卡",
	"京东E卡",
	"京东卡",
	"沃尔玛",
	"永辉",
	"携程",
	"天猫",
	"苹果礼品卡",
	"礼品卡",
	"Steam",
	"steam",
	"6折",
	"7折",
	"8折",
	"9折",
	"折础",
	"慢充",
	"代充",
	"代缴",
	"代付",
	"刷单",
	"兼职",
	"日结",
	"外汇盘",
	"币盘",
	"NFT盘",
	"商城盘",
	"模特视频",
	"六百一天",
	"六佰一天",
	"六栢o壹天",
	"無風險",
	"无风险",
	"演员来",
	"出卡",
	"收卡",
	"跑分",
	"承兑",
	"精准粉",
	"引流",
	"盘口",
	"包赔",
	"日赚",
	"月入",
	"七折",
	"走私",
	"水果机",
	"点这里",
	"小额代收",
}

// IsSpammyUsername checks if a Telegram username matches typical spam syndicate patterns:
// starts with letters, and ends with digits (with delimiters such as _, -, ., @, and whitespace removed).
func IsSpammyUsername(username string) bool {
	clean := strings.TrimPrefix(strings.TrimSpace(username), "@")
	if clean == "" {
		return false
	}

	var stripped strings.Builder
	for _, r := range clean {
		if r == '_' || r == '-' || r == '.' || unicode.IsSpace(r) {
			continue
		}
		stripped.WriteRune(r)
	}
	s := stripped.String()
	if len(s) == 0 {
		return false
	}

	hasLetters := false
	hasDigits := false
	inDigits := false

	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			if inDigits {
				// Letter after digits -> not strictly ending in digits
				return false
			}
			hasLetters = true
		} else if r >= '0' && r <= '9' {
			inDigits = true
			hasDigits = true
		} else {
			return false
		}
	}

	return hasLetters && hasDigits
}

// MatchSpamBio checks if a user bio matches known spam/marketing/syndicate keywords or custom filters.
func MatchSpamBio(bio string, customKeywords ...string) (bool, []string) {
	if strings.TrimSpace(bio) == "" {
		return false, nil
	}

	var matched []string
	seen := make(map[string]bool)

	// If specific custom keywords are provided, match against them
	hasCustom := false
	for _, kw := range customKeywords {
		kw = strings.TrimSpace(kw)
		if kw != "" {
			hasCustom = true
			if containsKeywordMatch(bio, kw) && !seen[strings.ToLower(kw)] {
				matched = append(matched, kw)
				seen[strings.ToLower(kw)] = true
			}
		}
	}
	if hasCustom {
		return len(matched) > 0, matched
	}

	// Match against default spam keywords
	for _, kw := range SpamBioKeywords {
		if containsKeywordMatch(bio, kw) && !seen[strings.ToLower(kw)] {
			matched = append(matched, kw)
			seen[strings.ToLower(kw)] = true
		}
	}

	return len(matched) > 0, matched
}

func isPureASCIIAlpha(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') {
			return false
		}
	}
	return true
}

func foldDBText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Mn, r) {
			continue
		}
		if r >= 0xFF01 && r <= 0xFF5E {
			r -= 0xFEE0
		}
		switch r {
		case 'а':
			r = 'a'
		case 'е':
			r = 'e'
		case 'о', 'О', '〇', '零':
			r = '0'
		case 'р':
			r = 'p'
		case 'с':
			r = 'c'
		case 'х':
			r = 'x'
		case 'у':
			r = 'y'
		}
		b.WriteRune(r)
	}
	return strings.ToLower(b.String())
}

func containsKeywordMatch(text, kw string) bool {
	lowerText := foldDBText(text)
	lowerKw := foldDBText(strings.TrimSpace(kw))
	if lowerKw == "" {
		return false
	}
	asciiWord := isPureASCIIAlpha(lowerKw) && len(lowerKw) >= 3
	start := 0
	for {
		idx := strings.Index(lowerText[start:], lowerKw)
		if idx < 0 {
			break
		}
		actualIdx := start + idx
		// If keyword starts with a domain prefix like "t.me/" or "me/", ensure not preceded by letter (e.g. "about.me/")
		if strings.HasPrefix(lowerKw, "t.me/") || strings.HasPrefix(lowerKw, "me/") {
			if actualIdx > 0 && unicode.IsLetter(rune(lowerText[actualIdx-1])) {
				start = actualIdx + len(lowerKw)
				continue
			}
		}
		if asciiWord {
			leftOK := actualIdx == 0 || !unicode.IsLetter(rune(lowerText[actualIdx-1]))
			end := actualIdx + len(lowerKw)
			rightOK := end >= len(lowerText) || !unicode.IsLetter(rune(lowerText[end]))
			if !leftOK || !rightOK {
				start = actualIdx + len(lowerKw)
				continue
			}
		}
		return true
	}
	// Fallback: strip delimiter/punctuation obfuscation (e.g. "水..果..七...折", "走/私/水/果/机")
	// for non-URL/domain keywords (skip pure short ASCII words to avoid gluing benign words).
	if !strings.ContainsAny(lowerKw, "./") && !asciiWord {
		strippedKw := stripSpamSeparators(lowerKw)
		if strippedKw != "" && strings.Contains(stripSpamSeparators(lowerText), strippedKw) {
			return true
		}
	}
	return false
}

// stripSpamSeparators removes whitespace, punctuation, and symbols so obfuscated
// keywords like "走/私/水/果/机/点/这/里" or "水..果..18.. 七...折" match cleanly.
func stripSpamSeparators(s string) string {
	var b strings.Builder
	for _, r := range s {
		if unicode.IsSpace(r) || unicode.IsPunct(r) || unicode.IsSymbol(r) || unicode.Is(unicode.Cf, r) || unicode.Is(unicode.Mn, r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// MatchSpamBioAll checks if a user bio matches SpamBioKeywords, DB spam snippets, or any additional keywords.
func MatchSpamBioAll(bio string, additionalKeywords ...string) (bool, []string) {
	allKws := append([]string{}, SpamBioKeywords...)
	allKws = append(allKws, additionalKeywords...)
	return MatchSpamBio(bio, allKws...)
}

// UnknownUserItem holds metadata for an unbanned new/unknown user with or without a bio.
type UnknownUserItem struct {
	UserID               int64     `json:"user_id"`
	Username             string    `json:"username"`
	FirstName            string    `json:"first_name"`
	LastName             string    `json:"last_name"`
	LanguageCode         string    `json:"language_code,omitempty"`
	IsPremium            bool      `json:"is_premium,omitempty"`
	Reputation           int       `json:"reputation"`
	WarnCount            int       `json:"warn_count"`
	MessageCount         int       `json:"message_count"`
	Bio                  string    `json:"bio"`
	PersonalChatTitle    string    `json:"personal_chat_title,omitempty"`
	PersonalChatUsername string    `json:"personal_chat_username,omitempty"`
	BusinessIntro        string    `json:"business_intro,omitempty"`
	HasPhoto             bool      `json:"has_photo"`
	PhotoCount           int       `json:"photo_count"`
	CreatedAt            time.Time `json:"created_at"`
	FetchedAt            time.Time `json:"fetched_at"`
	MatchedKeywords      []string  `json:"matched_keywords"`
	IsSpamMatch          bool      `json:"is_spam_match"`
}

// SpamBioUserItem is an alias for UnknownUserItem for backwards compatibility.
type SpamBioUserItem = UnknownUserItem

// DefaultUnknownUserMaxReputation defines the default maximum reputation score (<= 20) for unknown/new users.
const DefaultUnknownUserMaxReputation = 20

// UnknownUserOptions configures filtering for GetUnbannedUnknownUsers.
type UnknownUserOptions struct {
	Keyword            string   `json:"keyword"`
	ConfiguredKeywords []string `json:"configured_keywords"`
	MaxPosts           int      `json:"max_posts"`
	MaxReputation      int      `json:"max_reputation"`
	Limit              int      `json:"limit"`
	DatabaseName       string   `json:"database_name"`
}

// SpamBioOptions is an alias for UnknownUserOptions for backwards compatibility.
type SpamBioOptions = UnknownUserOptions

// GetUnbannedUnknownUsers retrieves unbanned new users (with few or no messages, with or without bios) matching filters.
func (d *DB) GetUnbannedUnknownUsers(opts UnknownUserOptions) ([]UnknownUserItem, error) {
	maxRep := opts.MaxReputation
	if maxRep == 0 {
		maxRep = DefaultUnknownUserMaxReputation
	}

	var allKws []string
	kw := strings.TrimSpace(opts.Keyword)
	if kw == "" {
		dbSnippets, _ := d.GetSpamSnippetStrings()
		allKws = make([]string, 0, len(SpamBioKeywords)+len(dbSnippets)+len(opts.ConfiguredKeywords))
		allKws = append(allKws, SpamBioKeywords...)
		allKws = append(allKws, dbSnippets...)
		allKws = append(allKws, opts.ConfiguredKeywords...)
	}

	query := `
		SELECT u.user_id, u.username, u.first_name, u.last_name, u.language_code, u.is_premium,
		       u.reputation, u.warn_count, u.is_admin, u.created_at,
		       COALESCE(p.bio, ''), COALESCE(p.has_photo, 0), COALESCE(p.photo_count, 0),
		       COALESCE(p.fetched_at, u.created_at),
		       COALESCE(p.personal_chat_title, ''), COALESCE(p.personal_chat_username, ''),
		       COALESCE(p.business_intro, ''),
		       (SELECT COUNT(*) FROM messages m WHERE m.user_id = u.user_id) AS msg_count
		FROM users u
		LEFT JOIN user_profiles p ON u.user_id = p.user_id
		WHERE u.is_banned = 0 AND u.is_admin = 0`
	var args []any
	if maxRep > 0 {
		query += ` AND u.reputation <= ?`
		args = append(args, maxRep)
	}
	query += ` ORDER BY u.created_at DESC`

	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, fmt.Errorf("failed to query unknown users: %w", err)
	}
	defer rows.Close()

	var results []UnknownUserItem
	for rows.Next() {
		var item UnknownUserItem
		var rawCreatedAt, rawFetchedAt any
		var isAdmin bool

		if err := rows.Scan(
			&item.UserID, &item.Username, &item.FirstName, &item.LastName,
			&item.LanguageCode, &item.IsPremium,
			&item.Reputation, &item.WarnCount, &isAdmin, &rawCreatedAt,
			&item.Bio, &item.HasPhoto, &item.PhotoCount, &rawFetchedAt,
			&item.PersonalChatTitle, &item.PersonalChatUsername, &item.BusinessIntro,
			&item.MessageCount,
		); err != nil {
			return nil, fmt.Errorf("failed to scan unknown user item: %w", err)
		}

		// Filter by max posts if specified (> 0)
		if opts.MaxPosts > 0 && item.MessageCount > opts.MaxPosts {
			continue
		}

		item.CreatedAt = parseTime(rawCreatedAt)
		item.FetchedAt = parseTime(rawFetchedAt)

		// Profile context for spam keyword evaluation
		prof := &UserProfile{
			UserID:               item.UserID,
			Username:             item.Username,
			FirstName:            item.FirstName,
			LastName:             item.LastName,
			Bio:                  item.Bio,
			PersonalChatTitle:    item.PersonalChatTitle,
			PersonalChatUsername: item.PersonalChatUsername,
			BusinessIntro:        item.BusinessIntro,
		}

		if kw != "" {
			kwLower := strings.ToLower(kw)
			var targetTexts []string
			if item.Bio != "" {
				targetTexts = append(targetTexts, item.Bio)
			}
			if item.PersonalChatTitle != "" {
				targetTexts = append(targetTexts, item.PersonalChatTitle)
			}
			if item.PersonalChatUsername != "" {
				targetTexts = append(targetTexts, item.PersonalChatUsername)
			}
			if item.BusinessIntro != "" {
				targetTexts = append(targetTexts, item.BusinessIntro)
			}
			if item.Username != "" {
				targetTexts = append(targetTexts, item.Username)
			}
			name := strings.TrimSpace(item.FirstName + " " + item.LastName)
			if name != "" {
				targetTexts = append(targetTexts, name)
			}

			combined := strings.ToLower(strings.Join(targetTexts, " | "))
			if !strings.Contains(combined, kwLower) {
				continue
			}
			item.MatchedKeywords = []string{kw}
		} else {
			_, matched := MatchSpamBioProfile(prof, allKws...)
			item.MatchedKeywords = matched
		}
		item.IsSpamMatch = len(item.MatchedKeywords) > 0

		results = append(results, item)
		if opts.Limit > 0 && len(results) >= opts.Limit {
			break
		}
	}

	return results, rows.Err()
}

// GetUnbannedSpamBioUsers is an alias for GetUnbannedUnknownUsers for backwards compatibility.
func (d *DB) GetUnbannedSpamBioUsers(opts SpamBioOptions) ([]SpamBioUserItem, error) {
	return d.GetUnbannedUnknownUsers(opts)
}

// GenerateUnknownUsersMarkdown formats the list of unbanned unknown users into GitHub Flavored Markdown.
func GenerateUnknownUsersMarkdown(items []UnknownUserItem, opts UnknownUserOptions) string {
	var sb strings.Builder

	dbName := opts.DatabaseName
	if dbName == "" {
		dbName = "SQLite Database"
	}

	sb.WriteString("# 📋 Unbanned Unknown & New Users\n\n")
	sb.WriteString(fmt.Sprintf("- **Generated At**: %s\n", time.Now().Format("2006-01-02 15:04:05 MST")))
	sb.WriteString(fmt.Sprintf("- **Database**: `%s`\n", dbName))
	if opts.Keyword != "" {
		sb.WriteString(fmt.Sprintf("- **Keyword Filter**: `%s`\n", opts.Keyword))
	} else {
		sb.WriteString("- **Keyword Filter**: *(none - matched all unknown/new users)*\n")
	}
	if opts.MaxPosts > 0 {
		sb.WriteString(fmt.Sprintf("- **Max Logged Posts**: `%d`\n", opts.MaxPosts))
	}
	maxRep := opts.MaxReputation
	if maxRep == 0 {
		maxRep = DefaultUnknownUserMaxReputation
	}
	if maxRep > 0 {
		sb.WriteString(fmt.Sprintf("- **Max Reputation**: `%d`\n", maxRep))
	}
	sb.WriteString(fmt.Sprintf("- **Total Matched Users**: %d\n\n", len(items)))

	if len(items) == 0 {
		sb.WriteString("*No unbanned unknown users matching the criteria found.*\n")
		return sb.String()
	}

	sb.WriteString("| # | User ID | Username | Display Name | Rep | Posts | Spam Match | Matched Keywords | Bio / Profile Snippet | Action |\n")
	sb.WriteString("|---|---|---|---|---|---|---|---|---|---|\n")

	for i, u := range items {
		username := "-"
		if u.Username != "" {
			username = "@" + escapeMarkdownCell(u.Username)
		}
		name := strings.TrimSpace(u.FirstName + " " + u.LastName)
		if name == "" {
			name = "-"
		}
		kwStr := "-"
		if len(u.MatchedKeywords) > 0 {
			kwStr = strings.Join(u.MatchedKeywords, ", ")
		}
		spamMatchStr := "No"
		if u.IsSpamMatch || len(u.MatchedKeywords) > 0 {
			spamMatchStr = "⚠️ YES"
		}

		profileSnippet := u.Bio
		if profileSnippet == "" && u.PersonalChatTitle != "" {
			profileSnippet = "[Chan] " + u.PersonalChatTitle
		} else if profileSnippet == "" && u.BusinessIntro != "" {
			profileSnippet = "[Biz] " + u.BusinessIntro
		}
		if profileSnippet == "" {
			profileSnippet = "-"
		}
		bioSnippet := escapeMarkdownCell(truncateString(profileSnippet, 60))

		sb.WriteString(fmt.Sprintf(
			"| %d | `%d` | %s | %s | %d | %d | %s | `%s` | %s | `/ban %d` |\n",
			i+1, u.UserID, username, escapeMarkdownCell(name), u.Reputation, u.MessageCount,
			spamMatchStr, escapeMarkdownCell(kwStr), bioSnippet, u.UserID,
		))
	}

	return sb.String()
}

// GenerateSpamBioMarkdown is an alias for GenerateUnknownUsersMarkdown for backwards compatibility.
func GenerateSpamBioMarkdown(items []SpamBioUserItem, opts SpamBioOptions) string {
	return GenerateUnknownUsersMarkdown(items, opts)
}

func truncateString(s string, maxLen int) string {
	s = strings.ToValidUTF8(s, "")
	runes := []rune(s)
	if maxLen <= 0 || len(runes) <= maxLen {
		return s
	}
	return string(runes[:maxLen]) + "..."
}

// AddSpamSnippet inserts a spam snippet into the spam_snippets table.
func (d *DB) AddSpamSnippet(snippet string, category string) error {
	snippet = strings.TrimSpace(snippet)
	if snippet == "" {
		return fmt.Errorf("snippet cannot be empty")
	}
	if category == "" {
		category = "spam"
	}
	now := time.Now()
	_, err := d.Exec(`
		INSERT INTO spam_snippets (snippet, category, created_at)
		VALUES (?, ?, ?)
		ON CONFLICT(snippet) DO UPDATE SET category = excluded.category;
	`, snippet, category, now)
	if err != nil {
		return fmt.Errorf("failed to add spam snippet '%s': %w", snippet, err)
	}
	return nil
}

// RemoveSpamSnippet deletes a snippet by exact text or ID string.
func (d *DB) RemoveSpamSnippet(snippet string) error {
	snippet = strings.TrimSpace(snippet)
	if snippet == "" {
		return fmt.Errorf("snippet cannot be empty")
	}
	_, err := d.Exec(`DELETE FROM spam_snippets WHERE snippet = ? OR id = ?;`, snippet, snippet)
	if err != nil {
		return fmt.Errorf("failed to remove spam snippet '%s': %w", snippet, err)
	}
	return nil
}

// GetAllSpamSnippets returns all snippets stored in the spam_snippets table.
func (d *DB) GetAllSpamSnippets() ([]SpamSnippet, error) {
	rows, err := d.Query(`SELECT id, snippet, category, created_at FROM spam_snippets ORDER BY id ASC`)
	if err != nil {
		return nil, fmt.Errorf("failed to query spam snippets: %w", err)
	}
	defer rows.Close()

	var snippets []SpamSnippet
	for rows.Next() {
		var s SpamSnippet
		var rawCreatedAt any
		if err := rows.Scan(&s.ID, &s.Snippet, &s.Category, &rawCreatedAt); err != nil {
			return nil, fmt.Errorf("failed to scan spam snippet: %w", err)
		}
		s.CreatedAt = parseTime(rawCreatedAt)
		snippets = append(snippets, s)
	}
	return snippets, nil
}

// JoinReviewCategory entries are private to the admin-log worker.
const JoinReviewCategory = "join_ack"

// ProxyHiringSnippetPrefix reserves snippet categories for the proxy-hiring matcher.
const ProxyHiringSnippetPrefix = "proxy_hiring_"

// GetSpamSnippetStrings returns general-purpose spam strings.
func (d *DB) GetSpamSnippetStrings() ([]string, error) {
	snippets, err := d.GetAllSpamSnippets()
	if err != nil {
		return nil, err
	}
	var res []string
	for _, s := range snippets {
		if s.Category != JoinReviewCategory && !strings.HasPrefix(s.Category, ProxyHiringSnippetPrefix) && strings.TrimSpace(s.Snippet) != "" {
			res = append(res, s.Snippet)
		}
	}
	return res, nil
}

// SyncSpamSnippets syncs and populates a slice of snippet strings into the spam_snippets table in a single transaction.
func (d *DB) SyncSpamSnippets(snippets []string) error {
	tx, err := d.Begin()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	stmt, err := tx.Prepare(`INSERT INTO spam_snippets (snippet, category, created_at) VALUES (?, 'spam', ?) ON CONFLICT(snippet) DO NOTHING`)
	if err != nil {
		return err
	}
	defer func() { _ = stmt.Close() }()

	now := time.Now()
	for _, snip := range snippets {
		snip = strings.TrimSpace(snip)
		if snip != "" {
			if _, err := stmt.Exec(snip, now); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

// EnsureKnownDataSeeded automatically populates known_good_data and known_bad_data if they are empty and data is available.
func (d *DB) EnsureKnownDataSeeded() error {
	goodCnt, err := d.GetKnownGoodCount()
	if err == nil && goodCnt == 0 {
		_, _ = d.PopulateKnownGoodFromUsers(50)
	}

	badCnt, err := d.GetKnownBadCount()
	if err == nil && badCnt == 0 {
		_, _ = d.PopulateKnownBadFromUsers()
	}
	return nil
}

// --- Known Good Data Methods ---

// SaveKnownGoodUser inserts or updates a known good user profile in known_good_data.
func (d *DB) SaveKnownGoodUser(u *KnownGoodUser) error {
	if u == nil {
		return fmt.Errorf("user cannot be nil")
	}
	now := time.Now()
	if u.AddedAt.IsZero() {
		u.AddedAt = now
	}
	u.UpdatedAt = now
	if u.Source == "" {
		u.Source = "manual"
	}
	msgJSON, _ := json.Marshal(u.SampleMessages)
	if len(u.SampleMessages) == 0 {
		msgJSON = []byte("[]")
	}

	_, err := d.Exec(`
		INSERT INTO known_good_data (
			user_id, username, first_name, last_name, language_code, is_premium, reputation,
			bio, has_private_forwards, personal_chat_title, personal_chat_username, business_intro,
			photo_count, has_photo, sample_messages, source, added_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			username = excluded.username,
			first_name = excluded.first_name,
			last_name = excluded.last_name,
			language_code = excluded.language_code,
			is_premium = excluded.is_premium,
			reputation = excluded.reputation,
			bio = excluded.bio,
			has_private_forwards = excluded.has_private_forwards,
			personal_chat_title = excluded.personal_chat_title,
			personal_chat_username = excluded.personal_chat_username,
			business_intro = excluded.business_intro,
			photo_count = excluded.photo_count,
			has_photo = excluded.has_photo,
			sample_messages = excluded.sample_messages,
			source = excluded.source,
			updated_at = excluded.updated_at
	`, u.UserID, u.Username, u.FirstName, u.LastName, u.LanguageCode, u.IsPremium, u.Reputation,
		u.Bio, u.HasPrivateForwards, u.PersonalChatTitle, u.PersonalChatUsername, u.BusinessIntro,
		u.PhotoCount, u.HasPhoto, string(msgJSON), u.Source, u.AddedAt, u.UpdatedAt)
	return err
}

// GetKnownGoodUsers retrieves all records from known_good_data.
func (d *DB) GetKnownGoodUsers() ([]KnownGoodUser, error) {
	rows, err := d.Query(`
		SELECT id, user_id, username, first_name, last_name, language_code, is_premium, reputation,
		       bio, has_private_forwards, personal_chat_title, personal_chat_username, business_intro,
		       photo_count, has_photo, sample_messages, source, added_at, updated_at
		FROM known_good_data
		ORDER BY reputation DESC, user_id ASC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var res []KnownGoodUser
	for rows.Next() {
		var u KnownGoodUser
		var rawMsgJSON string
		var rawAddedAt, rawUpdatedAt any
		if err := rows.Scan(
			&u.ID, &u.UserID, &u.Username, &u.FirstName, &u.LastName, &u.LanguageCode, &u.IsPremium, &u.Reputation,
			&u.Bio, &u.HasPrivateForwards, &u.PersonalChatTitle, &u.PersonalChatUsername, &u.BusinessIntro,
			&u.PhotoCount, &u.HasPhoto, &rawMsgJSON, &u.Source, &rawAddedAt, &rawUpdatedAt,
		); err != nil {
			return nil, err
		}
		u.AddedAt = parseTime(rawAddedAt)
		u.UpdatedAt = parseTime(rawUpdatedAt)
		if rawMsgJSON != "" {
			_ = json.Unmarshal([]byte(rawMsgJSON), &u.SampleMessages)
		}
		res = append(res, u)
	}
	return res, nil
}

// GetKnownGoodUserByUserID retrieves a single record by user ID from known_good_data.
func (d *DB) GetKnownGoodUserByUserID(userID int64) (*KnownGoodUser, error) {
	var u KnownGoodUser
	var rawMsgJSON string
	var rawAddedAt, rawUpdatedAt any
	err := d.QueryRow(`
		SELECT id, user_id, username, first_name, last_name, language_code, is_premium, reputation,
		       bio, has_private_forwards, personal_chat_title, personal_chat_username, business_intro,
		       photo_count, has_photo, sample_messages, source, added_at, updated_at
		FROM known_good_data
		WHERE user_id = ?
	`, userID).Scan(
		&u.ID, &u.UserID, &u.Username, &u.FirstName, &u.LastName, &u.LanguageCode, &u.IsPremium, &u.Reputation,
		&u.Bio, &u.HasPrivateForwards, &u.PersonalChatTitle, &u.PersonalChatUsername, &u.BusinessIntro,
		&u.PhotoCount, &u.HasPhoto, &rawMsgJSON, &u.Source, &rawAddedAt, &rawUpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	u.AddedAt = parseTime(rawAddedAt)
	u.UpdatedAt = parseTime(rawUpdatedAt)
	if rawMsgJSON != "" {
		_ = json.Unmarshal([]byte(rawMsgJSON), &u.SampleMessages)
	}
	return &u, nil
}

// DeleteKnownGoodUser removes a user record from known_good_data.
func (d *DB) DeleteKnownGoodUser(userID int64) error {
	_, err := d.Exec(`DELETE FROM known_good_data WHERE user_id = ?`, userID)
	return err
}

// GetKnownGoodCount returns the total count of known good records.
func (d *DB) GetKnownGoodCount() (int, error) {
	var cnt int
	err := d.QueryRow(`SELECT count(*) FROM known_good_data`).Scan(&cnt)
	return cnt, err
}

// PopulateKnownGoodFromUsers populates known_good_data from existing users with reputation >= minRep (default 50).
func (d *DB) PopulateKnownGoodFromUsers(minRep int) (int, error) {
	if minRep <= 0 {
		minRep = 50
	}
	users, err := d.GetUsersWithReputationAbove(minRep - 1)
	if err != nil {
		return 0, err
	}

	count := 0
	for _, u := range users {
		if u.Reputation < minRep || u.IsBanned {
			continue
		}
		prof, _ := d.GetUserProfile(u.UserID)
		msgs, _ := d.GetRecentUserMessages(u.UserID, 10)
		var sampleMsgs []string
		for _, m := range msgs {
			if strings.TrimSpace(m.Text) != "" {
				sampleMsgs = append(sampleMsgs, m.Text)
			}
		}

		kg := &KnownGoodUser{
			UserID:         u.UserID,
			Username:       u.Username,
			FirstName:      u.FirstName,
			LastName:       u.LastName,
			LanguageCode:   u.LanguageCode,
			IsPremium:      u.IsPremium,
			Reputation:     u.Reputation,
			SampleMessages: sampleMsgs,
			Source:         "auto_reputation",
		}
		if prof != nil {
			kg.Bio = prof.Bio
			kg.HasPrivateForwards = prof.HasPrivateForwards
			kg.PersonalChatTitle = prof.PersonalChatTitle
			kg.PersonalChatUsername = prof.PersonalChatUsername
			kg.BusinessIntro = prof.BusinessIntro
			kg.PhotoCount = prof.PhotoCount
			kg.HasPhoto = prof.HasPhoto
		}
		if err := d.SaveKnownGoodUser(kg); err == nil {
			count++
		}
	}
	return count, nil
}

// --- Known Bad Data Methods ---

// SaveKnownBadUser inserts or updates a known bad entry in known_bad_data.
func (d *DB) SaveKnownBadUser(u *KnownBadUser) error {
	if u == nil {
		return fmt.Errorf("user cannot be nil")
	}
	now := time.Now()
	if u.AddedAt.IsZero() {
		u.AddedAt = now
	}
	u.UpdatedAt = now
	if u.Source == "" {
		u.Source = "manual"
	}
	msgJSON, _ := json.Marshal(u.SampleMessages)
	if len(u.SampleMessages) == 0 {
		msgJSON = []byte("[]")
	}

	if u.ID == 0 && u.UserID != 0 {
		var existingID int64
		err := d.QueryRow(`SELECT id FROM known_bad_data WHERE user_id = ? LIMIT 1`, u.UserID).Scan(&existingID)
		if err == nil && existingID != 0 {
			u.ID = existingID
		}
	}

	if u.ID != 0 {
		_, err := d.Exec(`
			UPDATE known_bad_data SET
				user_id = ?, username = ?, first_name = ?, last_name = ?, language_code = ?,
				is_premium = ?, reputation = ?, bio = ?, has_private_forwards = ?,
				personal_chat_title = ?, personal_chat_username = ?, business_intro = ?,
				photo_count = ?, has_photo = ?, pattern = ?, ban_reason = ?,
				sample_messages = ?, source = ?, updated_at = ?
			WHERE id = ?
		`, u.UserID, u.Username, u.FirstName, u.LastName, u.LanguageCode, u.IsPremium, u.Reputation,
			u.Bio, u.HasPrivateForwards, u.PersonalChatTitle, u.PersonalChatUsername, u.BusinessIntro,
			u.PhotoCount, u.HasPhoto, u.Pattern, u.BanReason, string(msgJSON), u.Source, u.UpdatedAt, u.ID)
		return err
	}

	res, err := d.Exec(`
		INSERT INTO known_bad_data (
			user_id, username, first_name, last_name, language_code, is_premium, reputation,
			bio, has_private_forwards, personal_chat_title, personal_chat_username, business_intro,
			photo_count, has_photo, pattern, ban_reason, sample_messages, source, added_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
	`, u.UserID, u.Username, u.FirstName, u.LastName, u.LanguageCode, u.IsPremium, u.Reputation,
		u.Bio, u.HasPrivateForwards, u.PersonalChatTitle, u.PersonalChatUsername, u.BusinessIntro,
		u.PhotoCount, u.HasPhoto, u.Pattern, u.BanReason, string(msgJSON), u.Source, u.AddedAt, u.UpdatedAt)
	if err != nil {
		return err
	}
	u.ID, _ = res.LastInsertId()
	return nil
}

// AddKnownBadUser is an alias for SaveKnownBadUser.
func (d *DB) AddKnownBadUser(u *KnownBadUser) error {
	return d.SaveKnownBadUser(u)
}

// AddKnownBadPattern adds a specific spam pattern/profile into known_bad_data.
func (d *DB) AddKnownBadPattern(userID int64, username, firstName, lastName, bio, pattern, reason, source string, messages []string) error {
	kb := &KnownBadUser{
		UserID:         userID,
		Username:       username,
		FirstName:      firstName,
		LastName:       lastName,
		Bio:            bio,
		Pattern:        pattern,
		BanReason:      reason,
		SampleMessages: messages,
		Source:         source,
		AddedAt:        time.Now(),
		UpdatedAt:      time.Now(),
	}
	return d.SaveKnownBadUser(kb)
}

// GetKnownBadUsers retrieves all records from known_bad_data.
func (d *DB) GetKnownBadUsers() ([]KnownBadUser, error) {
	rows, err := d.Query(`
		SELECT id, user_id, username, first_name, last_name, language_code, is_premium, reputation,
		       bio, has_private_forwards, personal_chat_title, personal_chat_username, business_intro,
		       photo_count, has_photo, pattern, ban_reason, sample_messages, source, added_at, updated_at
		FROM known_bad_data
		ORDER BY id DESC
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var res []KnownBadUser
	for rows.Next() {
		var u KnownBadUser
		var rawMsgJSON string
		var rawAddedAt, rawUpdatedAt any
		if err := rows.Scan(
			&u.ID, &u.UserID, &u.Username, &u.FirstName, &u.LastName, &u.LanguageCode, &u.IsPremium, &u.Reputation,
			&u.Bio, &u.HasPrivateForwards, &u.PersonalChatTitle, &u.PersonalChatUsername, &u.BusinessIntro,
			&u.PhotoCount, &u.HasPhoto, &u.Pattern, &u.BanReason, &rawMsgJSON, &u.Source, &rawAddedAt, &rawUpdatedAt,
		); err != nil {
			return nil, err
		}
		u.AddedAt = parseTime(rawAddedAt)
		u.UpdatedAt = parseTime(rawUpdatedAt)
		if rawMsgJSON != "" {
			_ = json.Unmarshal([]byte(rawMsgJSON), &u.SampleMessages)
		}
		res = append(res, u)
	}
	return res, nil
}

// GetKnownBadUserByUserID retrieves a single record by user ID from known_bad_data.
func (d *DB) GetKnownBadUserByUserID(userID int64) (*KnownBadUser, error) {
	var u KnownBadUser
	var rawMsgJSON string
	var rawAddedAt, rawUpdatedAt any
	err := d.QueryRow(`
		SELECT id, user_id, username, first_name, last_name, language_code, is_premium, reputation,
		       bio, has_private_forwards, personal_chat_title, personal_chat_username, business_intro,
		       photo_count, has_photo, pattern, ban_reason, sample_messages, source, added_at, updated_at
		FROM known_bad_data
		WHERE user_id = ?
		LIMIT 1
	`, userID).Scan(
		&u.ID, &u.UserID, &u.Username, &u.FirstName, &u.LastName, &u.LanguageCode, &u.IsPremium, &u.Reputation,
		&u.Bio, &u.HasPrivateForwards, &u.PersonalChatTitle, &u.PersonalChatUsername, &u.BusinessIntro,
		&u.PhotoCount, &u.HasPhoto, &u.Pattern, &u.BanReason, &rawMsgJSON, &u.Source, &rawAddedAt, &rawUpdatedAt,
	)
	if err != nil {
		return nil, err
	}
	u.AddedAt = parseTime(rawAddedAt)
	u.UpdatedAt = parseTime(rawUpdatedAt)
	if rawMsgJSON != "" {
		_ = json.Unmarshal([]byte(rawMsgJSON), &u.SampleMessages)
	}
	return &u, nil
}

// DeleteKnownBadUser removes a record by ID or UserID from known_bad_data.
func (d *DB) DeleteKnownBadUser(id int64) error {
	_, err := d.Exec(`DELETE FROM known_bad_data WHERE id = ? OR user_id = ?`, id, id)
	return err
}

// GetKnownBadCount returns the total count of known bad records.
func (d *DB) GetKnownBadCount() (int, error) {
	var cnt int
	err := d.QueryRow(`SELECT count(*) FROM known_bad_data`).Scan(&cnt)
	return cnt, err
}

// PopulateKnownBadFromUsers populates known_bad_data from all banned users in users table.
func (d *DB) PopulateKnownBadFromUsers() (int, error) {
	banned, err := d.GetBannedUsers()
	if err != nil {
		return 0, err
	}

	count := 0
	for _, u := range banned {
		prof, _ := d.GetUserProfile(u.UserID)
		msgs, _ := d.GetRecentUserMessages(u.UserID, 5)
		var sampleMsgs []string
		for _, m := range msgs {
			if strings.TrimSpace(m.Text) != "" {
				sampleMsgs = append(sampleMsgs, m.Text)
			}
		}

		banReason := "Banned user"
		var r string
		errR := d.QueryRow(`SELECT reason FROM flagged_posts WHERE user_id = ? ORDER BY flagged_at DESC LIMIT 1`, u.UserID).Scan(&r)
		if errR == nil && r != "" {
			banReason = r
		}

		kb := &KnownBadUser{
			UserID:         u.UserID,
			Username:       u.Username,
			FirstName:      u.FirstName,
			LastName:       u.LastName,
			LanguageCode:   u.LanguageCode,
			IsPremium:      u.IsPremium,
			Reputation:     u.Reputation,
			Pattern:        u.DisplayName(),
			BanReason:      banReason,
			SampleMessages: sampleMsgs,
			Source:         "banned_user",
		}
		if prof != nil {
			kb.Bio = prof.Bio
			kb.HasPrivateForwards = prof.HasPrivateForwards
			kb.PersonalChatTitle = prof.PersonalChatTitle
			kb.PersonalChatUsername = prof.PersonalChatUsername
			kb.BusinessIntro = prof.BusinessIntro
			kb.PhotoCount = prof.PhotoCount
			kb.HasPhoto = prof.HasPhoto
		}
		if err := d.SaveKnownBadUser(kb); err == nil {
			count++
		}
	}
	return count, nil
}

// --- Dry Run Gate Methods ---

// RecordDryRunGate records an authorized dry-run gate in dryrun_gates table.
func (d *DB) RecordDryRunGate(actionType string, candidateCount, matchCount int, ruleHash string, valid bool, details string, duration time.Duration) error {
	if duration <= 0 {
		duration = 1 * time.Hour
	}
	now := time.Now()
	expiresAt := now.Add(duration)

	_, err := d.Exec(`
		INSERT INTO dryrun_gates (
			action_type, executed_at, expires_at, candidate_count, match_count, rule_hash, passed_validation, details
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
	`, actionType, now, expiresAt, candidateCount, matchCount, ruleHash, valid, details)
	return err
}

// GetValidDryRunGate returns an active unexpired dry-run gate for the specified action type, if any.
func (d *DB) GetValidDryRunGate(actionType string) (*DryRunGate, error) {
	now := time.Now()
	var g DryRunGate
	var rawExecutedAt, rawExpiresAt any

	err := d.QueryRow(`
		SELECT id, action_type, executed_at, expires_at, candidate_count, match_count, rule_hash, passed_validation, details
		FROM dryrun_gates
		WHERE action_type = ? AND expires_at > ? AND passed_validation = 1
		ORDER BY executed_at DESC
		LIMIT 1
	`, actionType, now).Scan(
		&g.ID, &g.ActionType, &rawExecutedAt, &rawExpiresAt, &g.CandidateCount, &g.MatchCount, &g.RuleHash, &g.PassedValidation, &g.Details,
	)
	if err != nil {
		return nil, err
	}
	g.ExecutedAt = parseTime(rawExecutedAt)
	g.ExpiresAt = parseTime(rawExpiresAt)
	return &g, nil
}

// ConsumeDryRunGate clears the active dry-run gate for the specified action type.
func (d *DB) ConsumeDryRunGate(actionType string) error {
	_, err := d.Exec(`DELETE FROM dryrun_gates WHERE action_type = ?`, actionType)
	return err
}

// ClearDryRunGate clears the active dry-run gate for the specified action type.
func (d *DB) ClearDryRunGate(actionType string) error {
	return d.ConsumeDryRunGate(actionType)
}

// DailyModerationStat holds per-day counts for the 7-day moderation summary.
type DailyModerationStat struct {
	Date     string `json:"date"`
	Joins    int    `json:"joins"`
	Messages int    `json:"messages"`
	Flags    int    `json:"flags"`
	Bans     int    `json:"bans"`
}

// TriggerStat holds aggregated count for a trigger/reason category.
type TriggerStat struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// ModerationStats7D holds 7-day rolling moderation metrics.
type ModerationStats7D struct {
	StartDate     string                `json:"start_date"`
	EndDate       string                `json:"end_date"`
	Days          []DailyModerationStat `json:"days"`
	TotalJoins    int                   `json:"total_joins"`
	TotalMessages int                   `json:"total_messages"`
	TotalFlags    int                   `json:"total_flags"`
	TotalBans     int                   `json:"total_bans"`
	PendingFlags  int                   `json:"pending_flags"`
	TopTriggers   []TriggerStat         `json:"top_triggers"`
}

// GetModerationStats7Days aggregates joins, messages, flags, bans, and top triggers
// over the 7-day window ending on now's local date.
func (d *DB) GetModerationStats7Days(now time.Time) (*ModerationStats7D, error) {
	endDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	startDay := endDay.AddDate(0, 0, -6)
	startStr := startDay.Format("2006-01-02")
	endStr := endDay.Format("2006-01-02")

	stats := &ModerationStats7D{
		StartDate: startStr,
		EndDate:   endStr,
		Days:      make([]DailyModerationStat, 7),
	}
	dayIdx := make(map[string]int, 7)
	for i := 0; i < 7; i++ {
		ds := startDay.AddDate(0, 0, i).Format("2006-01-02")
		stats.Days[i] = DailyModerationStat{Date: ds}
		dayIdx[ds] = i
	}

	fillDaily := func(query string, assign func(idx, cnt int)) error {
		rows, err := d.Query(query, startStr)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var day string
			var cnt int
			if err := rows.Scan(&day, &cnt); err != nil {
				return err
			}
			if idx, ok := dayIdx[day]; ok {
				assign(idx, cnt)
			}
		}
		return rows.Err()
	}

	if err := fillDaily(`SELECT substr(joined_at, 1, 10) AS day, count(*) FROM user_joins WHERE joined_at >= ? GROUP BY day`, func(idx, cnt int) {
		stats.Days[idx].Joins = cnt
		stats.TotalJoins += cnt
	}); err != nil {
		return nil, err
	}

	if err := fillDaily(`SELECT substr(created_at, 1, 10) AS day, count(*) FROM messages WHERE created_at >= ? GROUP BY day`, func(idx, cnt int) {
		stats.Days[idx].Messages = cnt
		stats.TotalMessages += cnt
	}); err != nil {
		return nil, err
	}

	if err := fillDaily(`SELECT substr(flagged_at, 1, 10) AS day, count(*) FROM flagged_posts WHERE flagged_at >= ? GROUP BY day`, func(idx, cnt int) {
		stats.Days[idx].Flags = cnt
		stats.TotalFlags += cnt
	}); err != nil {
		return nil, err
	}

	if err := fillDaily(`SELECT substr(flagged_at, 1, 10) AS day, count(*) FROM flagged_posts WHERE status = 'banned' AND flagged_at >= ? GROUP BY day`, func(idx, cnt int) {
		stats.Days[idx].Bans = cnt
		stats.TotalBans += cnt
	}); err != nil {
		return nil, err
	}

	_ = d.QueryRow(`SELECT count(*) FROM flagged_posts WHERE status = 'pending' AND flagged_at >= ?`, startStr).Scan(&stats.PendingFlags)

	rows, err := d.Query(`SELECT reason FROM flagged_posts WHERE flagged_at >= ?`, startStr)
	if err == nil {
		defer rows.Close()
		counts := make(map[string]int)
		for rows.Next() {
			var r string
			if err := rows.Scan(&r); err == nil {
				counts[normalizeStatTriggerLabel(r)]++
			}
		}
		for k, v := range counts {
			stats.TopTriggers = append(stats.TopTriggers, TriggerStat{Name: k, Count: v})
		}
		slices.SortFunc(stats.TopTriggers, func(a, b TriggerStat) int {
			if a.Count != b.Count {
				return b.Count - a.Count
			}
			return strings.Compare(a.Name, b.Name)
		})
		if len(stats.TopTriggers) > 4 {
			stats.TopTriggers = stats.TopTriggers[:4]
		}
	}

	return stats, nil
}

func normalizeStatTriggerLabel(reason string) string {
	const prefix = "Detection trigger ("
	if idx := strings.Index(reason, prefix); idx >= 0 {
		rest := reason[idx+len(prefix):]
		if end := strings.IndexByte(rest, ')'); end > 0 {
			return rest[:end]
		}
	}
	lower := strings.ToLower(reason)
	switch {
	case strings.Contains(lower, "link"):
		return "auto_flag_links"
	case strings.Contains(lower, "keyword"):
		return "auto_flag_keyword"
	case strings.Contains(lower, "low rep"):
		return "low_rep_flag"
	case strings.Contains(lower, "ban"):
		return "manual_ban"
	default:
		return "other"
	}
}

// CachedPhoto stores metadata and non-reversible fingerprints for a profile photo.
type CachedPhoto struct {
	FileUniqueID      string     `json:"file_unique_id"`
	UserID            int64      `json:"user_id"`
	FileID            string     `json:"file_id"`
	LocalPath         string     `json:"local_path"`
	Format            string     `json:"format"`
	ByteSize          int        `json:"byte_size"`
	SHA256            string     `json:"sha256"`
	DHash             string     `json:"dhash"`
	Width             int        `json:"width"`
	Height            int        `json:"height"`
	EdgeDensity       float64    `json:"edge_density"`
	UniformRatio      float64    `json:"uniform_ratio"`
	IsGraphicOrBanner bool       `json:"is_graphic_or_banner"`
	RiskScore         int        `json:"risk_score"`
	Label             string     `json:"label"`        // "clean", "banned", "zero_tolerance"
	Status            string     `json:"status"`       // "cached", "purged", "unavailable", "error"
	AuditReason       string     `json:"audit_reason"` // e.g. "no_store_banned_profile", "ttl_expired"
	Error             string     `json:"error,omitempty"`
	FetchedAt         time.Time  `json:"fetched_at"`
	PurgedAt          *time.Time `json:"purged_at,omitempty"`
}

// UncachedPhotoCandidate pairs a UserProfile with whether the user is already banned.
type UncachedPhotoCandidate struct {
	Profile  UserProfile
	IsBanned bool
}

// PhotoUniqueKey returns the deduplication key for a user's profile photo.
func PhotoUniqueKey(p *UserProfile) string {
	if p == nil {
		return ""
	}
	if p.PhotoFileUniqueID != "" {
		return p.PhotoFileUniqueID
	}
	if p.PhotoSmallFileUniqueID != "" {
		return p.PhotoSmallFileUniqueID
	}
	return fmt.Sprintf("user_%d", p.UserID)
}

// GetUncachedPhotoProfiles returns newest user_profiles that have a photo reference
// not yet recorded in cached_photos.
func (d *DB) GetUncachedPhotoProfiles(limit int) ([]UncachedPhotoCandidate, error) {
	if limit <= 0 {
		limit = 10
	}
	rows, err := d.Query(`
		SELECT p.user_id, p.username, p.first_name, p.last_name, p.photo_file_id, p.photo_file_unique_id,
		       p.photo_small_file_id, p.photo_small_file_unique_id, p.photo_count, p.has_photo, p.updated_at,
		       COALESCE(u.is_banned, 0)
		FROM user_profiles p
		LEFT JOIN users u ON p.user_id = u.user_id
		WHERE p.has_photo = 1
		  AND p.not_found = 0
		  AND (p.photo_file_id != '' OR p.photo_small_file_id != '')
		  AND NOT EXISTS (
			SELECT 1 FROM cached_photos c
			WHERE c.file_unique_id = (
				CASE
					WHEN p.photo_file_unique_id != '' THEN p.photo_file_unique_id
					WHEN p.photo_small_file_unique_id != '' THEN p.photo_small_file_unique_id
					ELSE 'user_' || CAST(p.user_id AS TEXT)
				END
			)
		  )
		ORDER BY p.updated_at DESC
		LIMIT ?
	`, limit)
	if err != nil {
		return nil, fmt.Errorf("failed to query uncached photo profiles: %w", err)
	}
	defer rows.Close()

	var res []UncachedPhotoCandidate
	for rows.Next() {
		var c UncachedPhotoCandidate
		var rawUpdated any
		if err := rows.Scan(
			&c.Profile.UserID, &c.Profile.Username, &c.Profile.FirstName, &c.Profile.LastName,
			&c.Profile.PhotoFileID, &c.Profile.PhotoFileUniqueID,
			&c.Profile.PhotoSmallFileID, &c.Profile.PhotoSmallFileUniqueID,
			&c.Profile.PhotoCount, &c.Profile.HasPhoto, &rawUpdated, &c.IsBanned,
		); err != nil {
			return nil, fmt.Errorf("failed to scan uncached photo profile: %w", err)
		}
		c.Profile.UpdatedAt = parseTime(rawUpdated)
		res = append(res, c)
	}
	return res, rows.Err()
}

// UpsertCachedPhoto records or updates a cached photo entry in cached_photos.
func (d *DB) UpsertCachedPhoto(cp *CachedPhoto) error {
	if cp == nil || cp.FileUniqueID == "" {
		return fmt.Errorf("file_unique_id is required")
	}
	if cp.FetchedAt.IsZero() {
		cp.FetchedAt = time.Now()
	}
	if cp.Status == "" {
		cp.Status = "cached"
	}
	if cp.Label == "" {
		cp.Label = "clean"
	}
	_, err := d.Exec(`
		INSERT INTO cached_photos (
			file_unique_id, user_id, file_id, local_path, format, byte_size, sha256, dhash,
			width, height, edge_density, uniform_ratio, is_graphic_or_banner, risk_score,
			label, status, audit_reason, error, fetched_at, purged_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(file_unique_id) DO UPDATE SET
			user_id = excluded.user_id,
			file_id = excluded.file_id,
			local_path = excluded.local_path,
			format = excluded.format,
			byte_size = excluded.byte_size,
			sha256 = excluded.sha256,
			dhash = excluded.dhash,
			width = excluded.width,
			height = excluded.height,
			edge_density = excluded.edge_density,
			uniform_ratio = excluded.uniform_ratio,
			is_graphic_or_banner = excluded.is_graphic_or_banner,
			risk_score = excluded.risk_score,
			label = excluded.label,
			status = excluded.status,
			audit_reason = excluded.audit_reason,
			error = excluded.error,
			fetched_at = excluded.fetched_at,
			purged_at = excluded.purged_at
	`, cp.FileUniqueID, cp.UserID, cp.FileID, cp.LocalPath, cp.Format, cp.ByteSize, cp.SHA256, cp.DHash,
		cp.Width, cp.Height, cp.EdgeDensity, cp.UniformRatio, cp.IsGraphicOrBanner, cp.RiskScore,
		cp.Label, cp.Status, cp.AuditReason, cp.Error, cp.FetchedAt, cp.PurgedAt)
	if err == nil {
		d.invalidateBadDHashCache()
	}
	return err
}

func (d *DB) invalidateBadDHashCache() {
	d.badDHashMu.Lock()
	d.badDHashLoaded = false
	d.badDHashCache = nil
	d.badDHashMu.Unlock()
}

// PurgeCachedPhotoByUserID marks any cached_photos rows for userID as purged while
// retaining non-reversible hashes and audit metadata, returning local_path values to unlink.
func (d *DB) PurgeCachedPhotoByUserID(userID int64, label, auditReason string) ([]string, error) {
	rows, err := d.Query(`SELECT local_path FROM cached_photos WHERE user_id = ? AND local_path != ''`, userID)
	if err != nil {
		return nil, err
	}
	var paths []string
	for rows.Next() {
		var lp string
		if err := rows.Scan(&lp); err == nil && lp != "" {
			paths = append(paths, lp)
		}
	}
	rows.Close()

	if label == "" {
		label = "banned"
	}
	now := time.Now()
	_, err = d.Exec(`
		UPDATE cached_photos
		SET local_path = '', status = 'purged', label = ?, audit_reason = ?, purged_at = ?
		WHERE user_id = ?
	`, label, auditReason, now, userID)
	d.invalidateBadDHashCache()
	return paths, err
}

// PurgeExpiredCachedPhotos marks cached_photos older than cutoff as purged,
// returning local_path values to remove from disk while keeping hashes for audit.
func (d *DB) PurgeExpiredCachedPhotos(cutoff time.Time) ([]string, error) {
	rows, err := d.Query(`SELECT local_path FROM cached_photos WHERE status = 'cached' AND fetched_at < ? AND local_path != ''`, cutoff)
	if err != nil {
		return nil, err
	}
	var paths []string
	for rows.Next() {
		var lp string
		if err := rows.Scan(&lp); err == nil && lp != "" {
			paths = append(paths, lp)
		}
	}
	rows.Close()

	now := time.Now()
	_, err = d.Exec(`
		UPDATE cached_photos
		SET local_path = '', status = 'purged', audit_reason = 'ttl_expired', purged_at = ?
		WHERE status = 'cached' AND fetched_at < ?
	`, now, cutoff)
	return paths, err
}

// GetCachedPhoto fetches a single cached_photos record by file_unique_id.
func (d *DB) GetCachedPhoto(fileUniqueID string) (*CachedPhoto, error) {
	if fileUniqueID == "" {
		return nil, sql.ErrNoRows
	}
	var cp CachedPhoto
	var rawFetched, rawPurged any
	err := d.QueryRow(`
		SELECT file_unique_id, user_id, file_id, local_path, format, byte_size, sha256, dhash,
		       width, height, edge_density, uniform_ratio, is_graphic_or_banner, risk_score,
		       label, status, audit_reason, error, fetched_at, purged_at
		FROM cached_photos
		WHERE file_unique_id = ?
	`, fileUniqueID).Scan(
		&cp.FileUniqueID, &cp.UserID, &cp.FileID, &cp.LocalPath, &cp.Format, &cp.ByteSize,
		&cp.SHA256, &cp.DHash, &cp.Width, &cp.Height, &cp.EdgeDensity, &cp.UniformRatio,
		&cp.IsGraphicOrBanner, &cp.RiskScore, &cp.Label, &cp.Status, &cp.AuditReason,
		&cp.Error, &rawFetched, &rawPurged,
	)
	if err != nil {
		return nil, err
	}
	cp.FetchedAt = parseTime(rawFetched)
	if rawPurged != nil {
		pt := parseTime(rawPurged)
		if !pt.IsZero() {
			cp.PurgedAt = &pt
		}
	}
	return &cp, nil
}

// ListCachedPhotos returns cached_photos audit records filtered by optional status and label.
func (d *DB) ListCachedPhotos(statusFilter, labelFilter string, limit int) ([]CachedPhoto, error) {
	if limit <= 0 {
		limit = 50
	}
	query := `
		SELECT file_unique_id, user_id, file_id, local_path, format, byte_size, sha256, dhash,
		       width, height, edge_density, uniform_ratio, is_graphic_or_banner, risk_score,
		       label, status, audit_reason, error, fetched_at, purged_at
		FROM cached_photos
		WHERE 1=1
	`
	var args []any
	if statusFilter != "" {
		query += ` AND status = ?`
		args = append(args, statusFilter)
	}
	if labelFilter != "" {
		query += ` AND label = ?`
		args = append(args, labelFilter)
	}
	query += ` ORDER BY fetched_at DESC LIMIT ?`
	args = append(args, limit)

	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var res []CachedPhoto
	for rows.Next() {
		var cp CachedPhoto
		var rawFetched, rawPurged any
		if err := rows.Scan(
			&cp.FileUniqueID, &cp.UserID, &cp.FileID, &cp.LocalPath, &cp.Format, &cp.ByteSize,
			&cp.SHA256, &cp.DHash, &cp.Width, &cp.Height, &cp.EdgeDensity, &cp.UniformRatio,
			&cp.IsGraphicOrBanner, &cp.RiskScore, &cp.Label, &cp.Status, &cp.AuditReason,
			&cp.Error, &rawFetched, &rawPurged,
		); err != nil {
			return nil, err
		}
		cp.FetchedAt = parseTime(rawFetched)
		if rawPurged != nil {
			pt := parseTime(rawPurged)
			if !pt.IsZero() {
				cp.PurgedAt = &pt
			}
		}
		res = append(res, cp)
	}
	return res, rows.Err()
}

// MatchBadPhotoHash checks if sha256Hex or dhashHex matches any known-bad
// (label in 'banned', 'zero_tolerance') record in cached_photos within maxHamming bits.
func (d *DB) MatchBadPhotoHash(sha256Hex, dhashHex string, maxHamming int) (*CachedPhoto, int, error) {
	if sha256Hex == "" && dhashHex == "" {
		return nil, -1, nil
	}
	if maxHamming < 0 {
		maxHamming = 6
	}

	// Fast indexed lookup for exact SHA-256 match before scanning dHashes.
	if sha256Hex != "" {
		var exact CachedPhoto
		err := d.QueryRow(`
			SELECT file_unique_id, user_id, sha256, dhash, label, status, audit_reason
			FROM cached_photos
			WHERE sha256 = ? AND label IN ('banned', 'zero_tolerance')
			LIMIT 1
		`, sha256Hex).Scan(&exact.FileUniqueID, &exact.UserID, &exact.SHA256, &exact.DHash, &exact.Label, &exact.Status, &exact.AuditReason)
		if err == nil {
			return &exact, 0, nil
		}
		if err != sql.ErrNoRows {
			return nil, -1, err
		}
	}

	var targetDHash uint64
	hasTargetDHash := false
	if len(dhashHex) == 16 {
		if v, err := strconv.ParseUint(dhashHex, 16, 64); err == nil {
			// Skip low-entropy (nearly blank/flat-color) dHashes from fuzzy matching
			// to prevent false-positive collisions on solid-color/smooth-gradient avatars.
			if ones := bits.OnesCount64(v); ones >= 10 && ones <= 54 {
				targetDHash = v
				hasTargetDHash = true
			}
		}
	}
	if !hasTargetDHash {
		return nil, -1, nil
	}

	entries, err := d.getBadDHashEntries()
	if err != nil {
		return nil, -1, err
	}

	flippedTarget := flipDHashHorizontal(targetDHash)
	flipMaxHamming := maxHamming
	if flipMaxHamming > 3 {
		flipMaxHamming = 3
	}
	var best *CachedPhoto
	bestDist := maxHamming + 1
	for _, e := range entries {
		dist := bits.OnesCount64(targetDHash ^ e.dhash)
		if fDist := bits.OnesCount64(flippedTarget ^ e.dhash); fDist <= flipMaxHamming && fDist < dist {
			dist = fDist
		}
		if dist <= maxHamming && dist < bestDist {
			best = &CachedPhoto{
				FileUniqueID: e.fileUniqueID,
				UserID:       e.userID,
				SHA256:       e.sha256,
				DHash:        e.dhashHex,
				Label:        e.label,
				Status:       e.status,
				AuditReason:  e.auditReason,
			}
			bestDist = dist
		}
	}
	if best != nil {
		return best, bestDist, nil
	}
	return nil, -1, nil
}

// flipDHashHorizontal transforms a 64-bit 8x8-row dHash into its horizontally mirrored
// equivalent by reversing and inverting each 8-bit row.
func flipDHashHorizontal(h uint64) uint64 {
	var out uint64
	for y := 0; y < 8; y++ {
		shift := uint(y * 8)
		row := uint8(h >> shift)
		flippedRow := bits.Reverse8(row) ^ 0xFF
		out |= uint64(flippedRow) << shift
	}
	return out
}

func (d *DB) getBadDHashEntries() ([]badDHashEntry, error) {
	d.badDHashMu.RLock()
	if d.badDHashLoaded {
		entries := d.badDHashCache
		d.badDHashMu.RUnlock()
		return entries, nil
	}
	d.badDHashMu.RUnlock()

	d.badDHashMu.Lock()
	defer d.badDHashMu.Unlock()
	if d.badDHashLoaded {
		return d.badDHashCache, nil
	}

	rows, err := d.readConn().Query(`
		SELECT file_unique_id, user_id, sha256, dhash, label, status, audit_reason
		FROM cached_photos
		WHERE label IN ('banned', 'zero_tolerance')
		  AND dhash != ''
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var entries []badDHashEntry
	for rows.Next() {
		var cp CachedPhoto
		if err := rows.Scan(&cp.FileUniqueID, &cp.UserID, &cp.SHA256, &cp.DHash, &cp.Label, &cp.Status, &cp.AuditReason); err != nil {
			continue
		}
		if len(cp.DHash) != 16 {
			continue
		}
		v, err := strconv.ParseUint(cp.DHash, 16, 64)
		if err != nil {
			continue
		}
		if ones := bits.OnesCount64(v); ones < 8 || ones > 56 {
			continue
		}
		entries = append(entries, badDHashEntry{
			dhash:        v,
			fileUniqueID: cp.FileUniqueID,
			userID:       cp.UserID,
			sha256:       cp.SHA256,
			dhashHex:     cp.DHash,
			label:        cp.Label,
			status:       cp.Status,
			auditReason:  cp.AuditReason,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	d.badDHashCache = entries
	d.badDHashLoaded = true
	return entries, nil
}

// PurgeBannedCachedPhotos marks all cached photos belonging to banned users as purged
// and returns the number of affected users along with local file paths to remove.
func (d *DB) PurgeBannedCachedPhotos(auditReason string) (int, []string, error) {
	rows, err := d.Query(`SELECT DISTINCT c.user_id FROM cached_photos c JOIN users u ON c.user_id = u.user_id WHERE u.is_banned = 1 AND c.status = 'cached'`)
	if err != nil {
		return 0, nil, err
	}
	var bannedUIDs []int64
	for rows.Next() {
		var uid int64
		if err := rows.Scan(&uid); err == nil {
			bannedUIDs = append(bannedUIDs, uid)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, nil, err
	}
	var paths []string
	for _, uid := range bannedUIDs {
		p, err := d.PurgeCachedPhotoByUserID(uid, "banned", auditReason)
		if err == nil {
			paths = append(paths, p...)
		}
	}
	return len(bannedUIDs), paths, nil
}
