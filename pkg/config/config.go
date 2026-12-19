// Package config manages configuration structure, defaults, Viper loading, and YAML serialization.
package config

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/angch/gogcbot/pkg/detector"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

// Config represents the top-level application configuration structure.
type Config struct {
	TelegramToken     string              `mapstructure:"telegram_token" yaml:"telegram_token"`
	SuperAdminID      int64               `mapstructure:"super_admin_id" yaml:"super_admin_id"`
	ModerationGroupID int64               `mapstructure:"moderation_group_id" yaml:"moderation_group_id"`
	DBPath            string              `mapstructure:"db_path" yaml:"db_path"`
	LogLevel          string              `mapstructure:"log_level" yaml:"log_level"`
	AutoFlag          AutoFlagConfig      `mapstructure:"auto_flag" yaml:"auto_flag"`
	Reputation        ReputationConfig    `mapstructure:"reputation" yaml:"reputation"`
	Detector          DetectorConfig      `mapstructure:"detector" yaml:"detector"`
	Shieldy           ShieldyConfig       `mapstructure:"shieldy" yaml:"shieldy"`
	SleeperRescan     SleeperRescanConfig `mapstructure:"sleeper_rescan" yaml:"sleeper_rescan,omitempty"`
	PhotoCache        PhotoCacheConfig    `mapstructure:"photo_cache" yaml:"photo_cache,omitempty"`
	CleanupIntervalHr int                 `mapstructure:"cleanup_interval_hours" yaml:"cleanup_interval_hours"`
}

// PhotoCacheConfig configures the background worker that caches referenced profile
// photos on disk and records visual/hash metadata in SQLite for future signals.
type PhotoCacheConfig struct {
	Enabled         bool   `mapstructure:"enabled" yaml:"enabled"`
	Dir             string `mapstructure:"dir" yaml:"dir"`
	IntervalMinutes int    `mapstructure:"interval_minutes" yaml:"interval_minutes"`
	BatchSize       int    `mapstructure:"batch_size" yaml:"batch_size"`
	DelayMs         int    `mapstructure:"delay_ms" yaml:"delay_ms"`
}

// SleeperRescanConfig configures periodic profile rescans for newly joined users
// to catch sleeper / delayed-profile-edit spammers.
type SleeperRescanConfig struct {
	Enabled             bool `mapstructure:"enabled" yaml:"enabled"`
	MaxReputation       int  `mapstructure:"max_reputation" yaml:"max_reputation"`
	FastIntervalMinutes int  `mapstructure:"fast_interval_minutes" yaml:"fast_interval_minutes"`
	FastWindowHours     int  `mapstructure:"fast_window_hours" yaml:"fast_window_hours"`
	SlowIntervalMinutes int  `mapstructure:"slow_interval_minutes" yaml:"slow_interval_minutes"`
	SlowWindowHours     int  `mapstructure:"slow_window_hours" yaml:"slow_window_hours"`
}

// ShieldyConfig defines settings for Shieldy captcha bot verification.
type ShieldyConfig struct {
	Enabled             bool `mapstructure:"enabled" yaml:"enabled"`
	RepBonus            int  `mapstructure:"rep_bonus" yaml:"rep_bonus"`
	MaxMessages         int  `mapstructure:"max_messages" yaml:"max_messages"`
	RecheckDelayMinutes int  `mapstructure:"recheck_delay_minutes" yaml:"recheck_delay_minutes"`
}

// ProxyHiringConfig enables message-burst review and sets the minimum ID for a kick-ban.
type ProxyHiringConfig struct {
	Enabled         bool  `mapstructure:"enabled" yaml:"enabled"`
	MinRecentUserID int64 `mapstructure:"min_recent_user_id" yaml:"min_recent_user_id"`
}

// DetectorConfig defines settings for modular detection triggers.
type DetectorConfig struct {
	ProxyHiring           ProxyHiringConfig                        `mapstructure:"proxy_hiring" yaml:"proxy_hiring"`
	JoinReviewMinID       int64                                    `mapstructure:"join_review_min_id" yaml:"join_review_min_id"`
	JoinReviewSeconds     int                                      `mapstructure:"join_review_seconds" yaml:"join_review_seconds"`
	Enabled               bool                                     `mapstructure:"enabled" yaml:"enabled"`
	NewUserCJK            detector.NewUserCJKTriggerConfig         `mapstructure:"new_user_cjk" yaml:"new_user_cjk"`
	NewUserChinese        detector.NewUserCJKTriggerConfig         `mapstructure:"new_user_chinese" yaml:"new_user_chinese,omitempty"`
	NewUserRussian        detector.NewUserRussianTriggerConfig     `mapstructure:"new_user_russian" yaml:"new_user_russian"`
	NewUserCyrillic       detector.NewUserRussianTriggerConfig     `mapstructure:"new_user_cyrillic" yaml:"new_user_cyrillic,omitempty"`
	NewUserSpamBio        detector.NewUserSpamBioTriggerConfig     `mapstructure:"new_user_spam_bio" yaml:"new_user_spam_bio"`
	RedPacketName         detector.RedPacketNameTriggerConfig      `mapstructure:"red_packet_name" yaml:"red_packet_name"`
	NewUserRedPacket      detector.RedPacketNameTriggerConfig      `mapstructure:"new_user_red_packet" yaml:"new_user_red_packet,omitempty"`
	UsernameAnomaly       detector.UsernameAnomalyTriggerConfig    `mapstructure:"username_anomaly" yaml:"username_anomaly,omitempty"`
	ProfileNameKeywordBan detector.ProfileNameKeywordBanConfig     `mapstructure:"profile_name_keyword_ban" yaml:"profile_name_keyword_ban,omitempty"`
	NonsenseBio           detector.NonsenseBioTriggerConfig        `mapstructure:"nonsense_bio" yaml:"nonsense_bio,omitempty"`
	SecondaryGroup        detector.SecondaryGroupTriggerConfig     `mapstructure:"secondary_group" yaml:"secondary_group,omitempty"`
	CustomSticker         detector.CustomStickerTriggerConfig      `mapstructure:"custom_sticker" yaml:"custom_sticker,omitempty"`
	NewUserMention        detector.NewUserMentionTriggerConfig     `mapstructure:"new_user_mention" yaml:"new_user_mention,omitempty"`
	ProfileRisk           detector.ProfileRiskTriggerConfig        `mapstructure:"profile_risk" yaml:"profile_risk,omitempty"`
	StatisticalProfile    detector.StatisticalProfileTriggerConfig `mapstructure:"statistical_profile" yaml:"statistical_profile,omitempty"`
}

// AutoFlagConfig defines automated moderation rules and keyword detection thresholds.
type AutoFlagConfig struct {
	Enabled         bool     `mapstructure:"enabled" yaml:"enabled"`
	LowRepThreshold int      `mapstructure:"low_rep_threshold" yaml:"low_rep_threshold"`
	FlagOnLinks     bool     `mapstructure:"flag_on_links" yaml:"flag_on_links"`
	DeleteOnLinks   bool     `mapstructure:"delete_on_links" yaml:"delete_on_links"`
	NewUserMinPosts int      `mapstructure:"new_user_min_posts" yaml:"new_user_min_posts"`
	BlockedKeywords []string `mapstructure:"blocked_keywords" yaml:"blocked_keywords"`
}

// ReputationConfig defines point deltas and penalties for reputation adjustments.
type ReputationConfig struct {
	DefaultInitial int `mapstructure:"default_initial" yaml:"default_initial"`
	FlagThreshold  int `mapstructure:"flag_threshold" yaml:"flag_threshold"`
	ApproveBonus   int `mapstructure:"approve_bonus" yaml:"approve_bonus"`
	DeletePenalty  int `mapstructure:"delete_penalty" yaml:"delete_penalty"`
	WarnPenalty    int `mapstructure:"warn_penalty" yaml:"warn_penalty"`
	MutePenalty    int `mapstructure:"mute_penalty" yaml:"mute_penalty"`
	BanPenalty     int `mapstructure:"ban_penalty" yaml:"ban_penalty"`
}

// DefaultConfig returns the standard fallback configuration values.
func DefaultConfig() Config {
	return Config{
		TelegramToken:     "",
		SuperAdminID:      0,
		ModerationGroupID: 0,
		DBPath:            "gogcbot.db",
		LogLevel:          "info",
		AutoFlag: AutoFlagConfig{
			Enabled:         true,
			LowRepThreshold: 50,
			FlagOnLinks:     true,
			DeleteOnLinks:   true,
			NewUserMinPosts: 3,
			BlockedKeywords: []string{
				"crypto giveaway",
				"t.me/",
				"whatsapp.com",
				"fast money",
				"airdrop",
				"free rolls",
			},
		},
		Reputation: ReputationConfig{
			DefaultInitial: 0,
			FlagThreshold:  40,
			ApproveBonus:   5,
			DeletePenalty:  10,
			WarnPenalty:    20,
			MutePenalty:    30,
			BanPenalty:     50,
		},
		Detector: DetectorConfig{
			Enabled: true,
			NewUserCJK: detector.NewUserCJKTriggerConfig{
				Enabled:       true,
				MinHighUserID: 1000000000,
				MaxReputation: 5,
				MaxUserPosts:  5,
				MinCJKChars:   2,
				MinCJKRatio:   0.15,
				RepPenalty:    20,
			},
			NewUserRussian: detector.NewUserRussianTriggerConfig{
				Enabled:          true,
				MinHighUserID:    1000000000,
				MaxReputation:    5,
				MaxUserPosts:     5,
				MinCyrillicChars: 2,
				MinCyrillicRatio: 0.15,
				RepPenalty:       20,
			},
			NewUserSpamBio: detector.NewUserSpamBioTriggerConfig{
				Enabled:       true,
				MaxReputation: 5,
				MaxUserPosts:  5,
				RepPenalty:    20,
			},
			RedPacketName: detector.RedPacketNameTriggerConfig{
				Enabled:           true,
				MinHighUserID:     1000000000,
				MaxReputation:     5,
				MaxUserPosts:      5,
				MinUsernameLength: 5,
				MinCJKRatio:       0.5,
				MinCJKChars:       1,
				RepPenalty:        20,
			},
			UsernameAnomaly: detector.UsernameAnomalyTriggerConfig{
				Enabled:       true,
				MinHighUserID: 1000000000,
				MaxReputation: 5,
				MaxUserPosts:  5,
				MinScore:      3,
				FlagOnly:      true,
				RepPenalty:    20,
			},
			ProfileNameKeywordBan: detector.ProfileNameKeywordBanConfig{
				Enabled:         true,
				MinHighUserID:   1000000000,
				MaxReputation:   5,
				MaxUserPosts:    5,
				MinScore:        3,
				FlagOnly:        true,
				RepPenalty:      20,
				BlockedKeywords: []string{"0壹天", "每日", "吴压", "吾思", "兼织"},
			},
			NonsenseBio: detector.NonsenseBioTriggerConfig{
				Enabled:       true,
				MinHighUserID: 1000000000,
				MaxReputation: 5,
				MaxUserPosts:  5,
				MinWords:      5,
				FlagOnly:      true,
				RepPenalty:    20,
			},
			SecondaryGroup: detector.SecondaryGroupTriggerConfig{
				Enabled:       true,
				MaxReputation: 5,
				RepPenalty:    20,
			},
			CustomSticker: detector.CustomStickerTriggerConfig{
				Enabled:       true,
				MaxReputation: 5,
				RepPenalty:    50,
			},
			NewUserMention: detector.NewUserMentionTriggerConfig{
				Enabled:       true,
				MinHighUserID: 0,
				MaxReputation: 5,
				MaxUserPosts:  5,
				RepPenalty:    50,
			},
			ProfileRisk: detector.ProfileRiskTriggerConfig{
				Enabled:            true,
				MaxReputation:      5,
				MaxUserPosts:       5,
				BanScoreThreshold:  50,
				FlagScoreThreshold: 30,
				BanPenalty:         50,
				PremiumBiasScore:   15,
				FetchPhoto:         true,
			},
			StatisticalProfile: detector.StatisticalProfileTriggerConfig{
				Enabled:       true,
				MinHighUserID: 1000000000,
				MaxReputation: 5,
				MaxUserPosts:  5,
				BanThreshold:  0.98,
				FlagThreshold: 0.90,
				MinDF:         2,
				RepPenalty:    50,
			},
		},
		Shieldy: ShieldyConfig{
			Enabled:             true,
			RepBonus:            5,
			MaxMessages:         5,
			RecheckDelayMinutes: 6,
		},
		SleeperRescan: SleeperRescanConfig{
			Enabled:             true,
			MaxReputation:       5,
			FastIntervalMinutes: 5,
			FastWindowHours:     1,
			SlowIntervalMinutes: 60,
			SlowWindowHours:     24,
		},
		PhotoCache: PhotoCacheConfig{
			Enabled:         true,
			Dir:             "photo_cache",
			IntervalMinutes: 5,
			BatchSize:       10,
			DelayMs:         500,
		},
		CleanupIntervalHr: 1,
	}
}

func setViperDefaultsFromConfig(v *viper.Viper, cfg Config) {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		log.Printf("[Config] Warning: failed to marshal default config: %v", err)
		return
	}
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		log.Printf("[Config] Warning: failed to unmarshal default config map: %v", err)
		return
	}
	setDefaultsMap(v, "", m)
}

func setDefaultsMap(v *viper.Viper, prefix string, m map[string]any) {
	for k, val := range m {
		key := k
		if prefix != "" {
			key = prefix + "." + k
		}
		if sub, ok := val.(map[string]any); ok {
			setDefaultsMap(v, key, sub)
		} else {
			v.SetDefault(key, val)
		}
	}
}

func applyLegacyAlias(v *viper.Viper, legacyKey, canonicalKey string, target any) {
	if !v.InConfig(legacyKey) || v.InConfig(canonicalKey) {
		return
	}
	if sub := v.Sub(legacyKey); sub != nil {
		if err := sub.Unmarshal(target); err != nil {
			log.Printf("[Config] Warning: failed to apply legacy alias %s -> %s: %v", legacyKey, canonicalKey, err)
		}
	}
}

// LoadConfig reads configuration from file or environment variables via Viper.
func LoadConfig(cfgFile string) (*Config, error) {
	v := viper.New()

	v.SetEnvPrefix("GOGCBOT")
	v.SetEnvKeyReplacer(strings.NewReplacer(".", "_"))
	v.AutomaticEnv()

	setViperDefaultsFromConfig(v, DefaultConfig())

	if cfgFile != "" {
		v.SetConfigFile(cfgFile)
	} else {
		v.AddConfigPath(".")
		v.AddConfigPath("./config")
		v.SetConfigName("config")
		v.SetConfigType("yaml")
	}

	if err := v.ReadInConfig(); err != nil {
		if _, ok := err.(viper.ConfigFileNotFoundError); !ok && !os.IsNotExist(err) {
			return nil, fmt.Errorf("error reading config file: %w", err)
		}
	}

	cfg := DefaultConfig()
	if err := v.Unmarshal(&cfg); err != nil {
		return nil, fmt.Errorf("unable to decode config into struct: %w", err)
	}

	applyLegacyAlias(v, "detector.new_user_chinese", "detector.new_user_cjk", &cfg.Detector.NewUserCJK)
	applyLegacyAlias(v, "detector.new_user_cyrillic", "detector.new_user_russian", &cfg.Detector.NewUserRussian)
	applyLegacyAlias(v, "detector.new_user_red_packet", "detector.red_packet_name", &cfg.Detector.RedPacketName)

	return &cfg, nil
}

// SaveDefaultConfig writes a standard default configuration to the specified YAML file path.
func SaveDefaultConfig(filePath string) error {
	cfg := DefaultConfig()
	return SaveConfig(filePath, &cfg)
}

// SaveConfig serializes the provided Config struct to YAML format and saves it to disk.
func SaveConfig(filePath string, cfg *Config) error {
	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("failed to marshal config: %w", err)
	}

	dir := filepath.Dir(filePath)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("failed to create directory: %w", err)
		}
	}

	if err := os.WriteFile(filePath, data, 0600); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	return nil
}
