# GoGCBot - Telegram Group Moderation & Reputation Bot

`gogcbot` is a Telegram group moderation bot written in pure Go (with zero CGO dependencies) using Cobra CLI, Viper configuration, `modernc.org/sqlite` database engine, and Telegram Bot API.

It manages Telegram groups by tracking user reputation scores, keeping a 7-day conversation history log, storing up to 50 posts per user across all monitored groups, and forwarding suspicious or flagged posts to a **Private Moderation Group** equipped with interactive inline action buttons for human moderators.

---

## 🌟 Key Features

1. **Pure Go & CGO-Free SQLite**:
   - Compiles cleanly (`CGO_ENABLED=0`) across Windows, Linux, and macOS without requiring any C compilers.
   - Built on `modernc.org/sqlite` for high-performance embedded storage with WAL mode enabled.

2. **Retention Policy Management**:
   - **7-Day Message Retention**: Automatically purges log messages older than 7 days.
   - **50 Posts Per User Cap**: Keeps a max of 50 recent posts per Telegram user across all monitored groups.
   - Automated background ticker + manual `/cleanup` CLI / Telegram command.

3. **User Reputation System**:
   - New unseen users start with **0 points** by default.
   - Promoted Super Admins and Group Administrators are initialized with **100 points**.
   - Reputation adjusts dynamically based on moderator actions or good behavior:
     - ✅ **Approve Post**: +5 points
     - 🗑️ **Delete Post**: -10 points
     - ⚠️ **Warn User**: -20 points + increments warning count
     - 🔇 **Mute 24h**: -30 points + 24-hour group mute
     - 🚫 **Ban User**: -50 points + ban across all monitored groups
     - ➕ / ➖ **Manual Rep Adjustments**: +/- 10 points or custom deltas

3. **Shieldy Bot Verification & Ban Protection**:
   - Seamlessly integrates with Shieldy captcha bot: when a new user's initial messages match `"I am not a bot"`, they receive **+5 reputation** points.
   - Automatically tracks and remembers Shieldy captcha challenge messages (`"please, press the button below within the time amount specified, otherwise you will be kicked."`).
   - If a user is kick-banned due to their profile (e.g. spam bio, blacklist keyword, anomalous username, or existing ban), the bot automatically retrieves and deletes the corresponding Shieldy challenge message from the group to keep the chat clean.
   - Automatically exempts verified users and `"I am not a bot"` messages from triggering the High-ID CJK spam detection trigger.
   - Automatically schedules a **6-minute delayed re-check** upon issuing bans to detect if Shieldy or Telegram altered a permanent ban into a temporary timed ban, re-issuing permanent bans if necessary.

4. **Auto-Flagging & Moderation Engine**:
   - Automatically detects suspicious messages:
     - Low reputation user (< 50) posting links (aggressively removes telegram message from the group when `delete_on_links: true`, forwarding to moderation group).
     - New account (<= 3 posts) posting links (aggressively removes telegram message from the group when `delete_on_links: true`, forwarding to moderation group).
     - Blocked spam/crypto keywords or custom regexes.
     - Reputation falling below threshold.
   - Dispatches automated ban notifications (`🚫 TRIGGER BAN EXECUTED`) directly to the Private Moderation Group / management monitoring channel whenever a ban is triggered by detection rules.
   - Dispatches silent notifications (`ℹ️ FIRST MESSAGE SEEN (EMPTY)`) to the Private Moderation Group without flagging or penalizing when a new user's first message is empty.
   - Manual user/moderator reporting via `/flag [reason]` command.

5. **Private Moderation Group Workflow**:
   - Formats rich **Flagged Post Review Cards** sent directly to the Private Moderation Group.
   - Includes interactive **Inline Keyboard Action Buttons** allowing human moderators to immediately take action without leaving Telegram.
   - Real-time resolution logging on the moderation card displaying who resolved the report and the outcome.

6. **Admin-Only Response Policy & Access Control**:
   - The bot ONLY responds to Super Admins, Moderation Group members, and Telegram Group Administrators.
   - All non-admin messages and commands (including `/help`, `/start`, `/status`) are ignored silently without replying, while remaining logged to SQLite database history and system logs.

7. **Super Admin Controls & Config Persistence**:
   - Configurable owner/super admin user ID.
   - Dynamic `/setsuperadmin` and `/setmodgroup` commands automatically persist settings back to `config.yaml`.
   - Full control over bot settings, group monitoring management (`/addgroup`, `/removegroup`, `/listgroups`), and reputation overrides.

8. **Channel & Group Join Moderation**:
   - **Allowed Updates & Real-time Join Ingestion**: Listens for Telegram `chat_member`, `my_chat_member`, and `chat_join_request` updates across broadcast channels, supergroups, and groups.
   - **Profile Bio & Channel Scanning on Join & Message**: Automatically retrieves and evaluates user profile bio, personal channel title/username, and business intro when a user joins a channel/group or sends a message, caching them in `user_profiles`.
   - **Automatic Spam Bio & Channel Kick Rule (`new_user_spam_bio`)**: If a joining or new user's display name, bio, personal channel title, or business intro matches spam/syndicate keywords (such as `点我`, `七折`, `走私`, `水果机`, discount cards, etc. — including delimiter-obfuscated text like `水..果..18.. 七...折` or `走/私/水/果/机/点/这/里`) or their personal channel username matches automated syndicate patterns (`letter...digits`), the bot immediately deletes join messages, bans them across all monitored channels and groups, penalizes reputation, and alerts the moderation channel.
   - **Comprehensive Join Logging**: Detailed structured logging for every join event (`[ChatMemberUpdate]`, `[User Joined]`, rule triggers, whitelist bypasses, and clean evaluations).
   - **`spam_snippets` Database Table**: Stores dynamic spam snippets synced from runtime `config.yaml` or added programmatically.
   - **CLI & Bot Commands**: Search and inspect suspicious bios or unknown/new accounts via `gogcbot list-unknownusers` (or `list-spambios`) and `/listunknownusers` (rendered as a compact monospace table with CJK visual alignment).

9. **Red Packet CJK Name & Mixed-Caps Username Detection (`red_packet_name`)**:
   - **Instant Ban on Join & Message**: Instantly triggers automated bans, deletes join/chat messages, penalizes reputation (-20), and alerts the moderation channel when a joining or new account matches:
     1. Name ends with `"🧧"` (Red Packet emoji `U+1F9E7`).
     2. Name itself is mostly CJK Unicode characters (>= 50% CJK ratio).
     3. High user ID (>= 1,000,000,000 / 10^9).
     4. Username consists of mixed-caps letters of at least 5 length (e.g. `@cbzbQFLOuHNkJZ`).

10. **New High-ID User CJK Spam Detection (`new_user_cjk`)**:
    - **Targeted CJK Language Spam Detection**: Detects CJK spam from brand new, high-ID users with low or zero reputation.
    - **Progressive Length-Based Thresholding**:
      - **Short messages ($\le$ 50 runes)**: Catches obfuscated spam (e.g. `六栢o壹天`, `Hello 你好`) with at least 2 CJK characters and a 10% ratio.
      - **Medium messages (51–150 runes)**: Requires at least 5 CJK characters and 15% CJK ratio.
      - **Long messages (> 150 runes)**: Forgiving for long technical posts containing incidental CJK terms, code snippets, or kaomojis (requires $\ge$ 10 CJK chars and 15% ratio, or $\ge$ 25 CJK chars).
    - **Punctuation & Whitespace Safety**: Exempts whitespace (including ideographic full-width spaces `\u3000`), symbols, and punctuation (`【】`, `〜`, etc.) to prevent false-positive bans on emoticons and brackets.

11. **New High-ID User Russian/Cyrillic Spam Detection (`new_user_russian`)**:
    - **Targeted Russian/Cyrillic Language Spam Detection**: Automatically deletes spam messages and issues permanent cross-group bans against new, high-ID users with low or zero reputation posting in Russian or Cyrillic script (e.g. crypto/USDT OTC scam messages).
    - **Progressive Length-Based Thresholding**:
      - **Short messages ($\le$ 50 runes)**: Catches quick scam solicitations (e.g. `Буду покупать юсдт, пишите`, `Куплю USDT срочно`) requiring at least 2 Cyrillic characters and a 10% ratio (or $\ge$ 5 Cyrillic characters).
      - **Medium messages (51–150 runes)**: Requires at least 5 Cyrillic characters and 15% Cyrillic ratio.
      - **Long messages (> 150 runes)**: Forgiving for long technical posts with incidental Cyrillic terms or quotes (requires $\ge$ 10 Cyrillic chars and 15% ratio, or $\ge$ 25 Cyrillic chars).
    - **Punctuation & Whitespace Safety**: Exempts whitespace, punctuation, and symbols from false trigger counts. Shieldy verification phrases ("I am not a bot") and whitelisted high-reputation/admin users are exempt.

12. **Private Message Logging & Moderation Channel Mirroring**:
    - **Full Visibility & Audit Trail**: Any private direct message (PM/DM) sent to the bot is automatically saved to the SQLite conversation history and logged to the system logs.
    - **Automated Mirroring to Moderation Channel**: Private messages from non-admin users (including text, media, edited messages, and forwards) are immediately formatted and mirrored directly to the Private Moderation Group (`moderation_group_id`), complete with sender information, user ID, reputation score, warning count, message timestamp, and forwarded attachments. Private messages from known bot admins (Super Admin, Bot Admins, and Moderation Group members) are kept private and excluded from mirroring.

13. **Auto-Generated Username Anomaly Detection (`username_anomaly`)**:
    - **Algorithmic Handle Scoring**: Detects automated/farmed Telegram handles for new high-ID users using mixed-case patterns, interleaved digit sequences (e.g. `nykrr_v9cl2t`), and Shannon entropy gated with low vowel ratios (e.g. `qtdulcljcptk6950`).
    - **Moderator Review & Flagging**: Flags suspicious posts to the Private Moderation Group for human moderator review and action (`flag_only: true` by default). Configurable score thresholds (`min_score: 3`) and optional immediate kickban mode (`flag_only: false`).

14. **Profile Name Spam Keyword Ban (`profile_name_keyword_ban`)**:
    - **Homoglyph Normalization**: Folds visually confusable digits and letters (`o/O/零/〇 -> 0`, `l/L -> 1`) to catch evasive name variations (e.g. `六o0壹天` or `玖Oo壹天` hitting `0壹天`).
    - Evaluates display names against calibrated blocklists for new high-ID users with low reputation.
    - **DB-Backed Zero-Tolerance Tier**: Also loads `category = 'zero_tolerance'` entries from the `spam_snippets` table at startup (keeping sensitive/easily-mitigated keywords out of source control), scanning display name, bio, personal channel title, and business intro and issuing an immediate ban regardless of `flag_only`.

15. **Primary & Secondary Group Hierarchy & Cross-Group Join Rule (`secondary_group_not_in_primary`)**:
    - **Primary vs. Secondary Groups**: Categorizes monitored Telegram groups into Primary Groups (`is_primary = true`) and Secondary Groups (`is_primary = false`).
    - **Cross-Group Membership Gate on Join, Message & Rescan**: When a user joins any secondary group, sends a message in a secondary group, or is audited during user rescans (`/rescanusers` or `gogcbot rescan-users`), the bot checks if they are currently an active member in the primary group(s). If they are not a member of the primary group, the bot immediately:
      - Issues a permanent ban across **all** monitored channels and groups (`BanUserAcrossAllGroups`).
      - Deletes the join service message and any Shieldy captcha challenges.
      - Deducts reputation points (-20).
      - Dispatches a trigger ban notification to the Private Moderation Group.
    - **Exemptions**: Bot administrators, whitelisted users with maximum reputation (>= 100), and users with reputation exceeding the configured threshold (`max_reputation`, default 5, including rep 50+) are exempt.
    - **Commands**: Configure group roles on the fly via `/setprimarygroup [chat_id]` and `/setsecondarygroup [chat_id]`, with role badges (`[⭐ Primary]` / `[Secondary]`) displayed in `/listgroups`.

16. **Low Reputation User Custom Sticker Kickban (`custom_sticker`) & Sticker Moderation Signals**:
    - **Custom Sticker Exploitation Defense**: Spammers frequently craft custom stickers (or custom sticker packs) associated with standard emojis like thumbs up (`👍`) containing unwanted advertisements, adult content, or scams to circumvent text-based filters (e.g. Message ID `66607`).
    - **Normal Emoji vs. Custom Sticker Detection**:
      - Normal emojis sent from mobile/desktop keyboards arrive strictly as standard Unicode text messages (`msg.Text = "👍"`, `msg.Sticker == nil`).
      - Custom stickers arrive as dedicated Telegram sticker media objects (`msg.Sticker != nil`), containing pack names, dimensions, format, and file IDs.
    - **Automated Immediate Kickban**: Whenever a user with low reputation (`reputation <= max_reputation`, default 5) posts a custom sticker or custom emoji, the bot immediately:
      - Deletes the offending sticker message from the group chat (`ActionDeleteMessage`).
      - Kickbans the spammer across all monitored channels and supergroups (`ActionBanUser`).
      - Deducts reputation points (`-50`).
      - Dispatches a trigger ban notification with full sticker details to the Private Moderation Group (`SendTriggerBanAlert`).
    - **Rich Sticker Metadata in Moderation Cards & Database**: When any message containing a sticker is flagged for review or auto-banned, the moderation alert includes rich sticker signals:
      - **Pack Name**: originating sticker set (e.g. `crypto_rocket_pack` or `(none / custom in-app editor)`).
      - **Dimensions**: exact `Width x Height` resolution (e.g. `512x512` or `512x256`) and aspect ratio.
      - **Format**: Static (WebP), Animated (TGS/Lottie), or Video (WebM).
      - **Emoji & File IDs**: Associated emoji (`👍`), `FileID`, `FileUniqueID`, and file size in bytes.
      - **Persistence**: Persisted in the `messages` table via `sticker_json` for auditing and historical training data.
    - **Preparedness for Future Multimodal LLM Vision Inspection**:
      - Sticker metadata signals are logged with structured prefix `[Sticker Signals]` and `[Sticker Detected]` for log ingestion pipelines.
      - The bot provides `GetStickerDirectURL(fileID)` via Telegram Bot API to download sticker images/frames for automated visual safety classification with multimodal LLMs.
    - **Exemptions**: Bot administrators, whitelisted members (`reputation >= 100`), and established users with reputation exceeding `max_reputation` are exempt. Built-in official Telegram animated emojis can optionally be permitted via `allow_official_animated_emoji`.

17. **Unified Detection Pipeline & Lifecycle Integration**:
    - Centralized modular detection engine evaluating across all lifecycle entrypoints: **Message Processing**, **Chat/Channel Join Events**, and **Offline Rescan Audits** (`/rescanusers`).

18. **Known Good & Known Bad Regression Suite (`known_good_data`, `known_bad_data`)**:
    - **Regression Protection**: Stores persistent datasets of Known Good community members (`reputation >= 50`) and Known Bad banned spammers in dedicated SQLite tables.
    - **Bypassed Rep/Admin Simulation**: When validating rules via `gogcbot validate-rules` or pre-scan checks, tests simulated profiles with reputation (`rep = 0`), admin status (`admin = false`), and banned status (`banned = false`) across join, rescan, message snippet, and secondary group contexts to ensure 0 false-positive regressions.
    - **Automated Kickban Button**: Automated rule hits do NOT automatically pollute known datasets. Instead, kickban alerts in the moderation group include an interactive `🏷️ Add to Known Bad` inline button allowing human moderators to deliberately add confirmed spam patterns to the Known Bad dataset.

18. **Comprehensive Post-Ban Message Purge, Forwarded Message Tracking & Recursive Bot Bans**:
    - **All Recent User Messages Purged on Ban**: When a user is banned (via moderation card button `mod:ban`, automated trigger kickban `ActionBanUser`, `/ban` command, or `/rescan`), the bot retrieves all recent recorded messages for that user from the SQLite database (`DeleteRecentMessagesForUser`) and explicitly calls `DeleteGroupMessage` across the monitored groups.
    - **Recursive Ban for Users & Invited Bots**: Tracks invite chains (`user_invites` table). When a user or bot is banned, the ban recursively cascades across the invite network: banning the user, all bots they invited, and any sibling bots, while safeguarding administrators and whitelisted accounts.
    - **Forwarded Message Deletion & Original Message Purge**: Overcomes Telegram's server-side limitation where `banChatMember(revoke_messages=true)` fails to delete messages forwarded from another bot, channel, or user. In addition, when forwarded messages are purged, the original messages forwarded by the bots/users (`forward_from_chat_id`, `forward_from_msg_id`) are also explicitly deleted across monitored groups and channels.
    - **Bot Message & Forward Processing**: Messages and forwarded messages from bots are fully processed and moderated (rather than discarded), ensuring spam payloads and CJK/link triggers fire immediately when a bot posts. Newly invited bots from banned users are immediately banned upon join.
    - **Forwarded Message Tracking & Extraction**: Automatically detects and extracts forward metadata (`ForwardFrom`, `ForwardFromChat`, `ForwardSenderName`, `ForwardDate`, `ForwardFromMessageID`) in `extractMessageText` and `handleMessage`, ensuring forwarded messages are always saved to `messages` history and attributed to the forwarding user/bot.
    - **Idempotent & Non-Fatal Delete Error Handling**: Uses `isNonFatalDeleteError` to treat `message to delete not found`, `message can't be deleted`, and `message_id_invalid` as non-fatal successes, ensuring reliable execution even if messages were already removed manually.

19. **Explicit Dry-Run Gating for Mass Actions**:
    - **Enforced Dry-Run Prior to Live Bans**: Mass-banning rescan operations (`gogcbot rescan-users --live` or `/rescan live`) are strictly gated by the `dryrun_gates` table. A live run is refused unless a successful dry-run preview and rule pre-check were completed within the past 1 hour.
    - Consumes the gate immediately after live execution to ensure fresh dry-run verification for every subsequent batch action.

20. **Robust Cross-Group Moderation Execution**:
    - **Private Chat Safety**: Automatically filters out private 1-on-1 chat IDs (`chatID >= 0`) during multi-group bans, unbans, mutes, and ban audits so direct-message admin commands never fail on non-group chats.
    - **Non-Fatal Absence Handling**: Safely handles Telegram `USER_NOT_PARTICIPANT` / `USERNOTPARTICIPANT` responses as non-fatal successes when kicking or auditing users who are already absent from the chat.

21. **Moderation Review Deduplication & Edited Message Guards**:
    - **Single Active Flag per Message**: Enforces pending moderation review uniqueness per message `(group_chat_id, group_message_id)` via DB-level checks (`HasPendingFlag`) and `ErrAlreadyFlagged`. When a message is already pending review in the Private Moderation Group, subsequent edits or duplicate updates cannot generate duplicate review cards.
    - **Edited Message Safety**: Restricts AutoFlag low-reputation threshold checks (`user.Reputation <= FlagThreshold`) and unflagged daily activity bumps to initial messages (`msg.EditDate == 0`). Edits on pending or approved messages will not re-trigger moderation alerts or double-award approval reputation, while content-based additions (new web links or blocked keywords) in edits continue to be intercepted.
    - **Multi-Trigger Pipeline Deduplication**: Trigger rules executing `ActionFlagMessage` mark moderation action as taken to prevent pipeline fall-through from double-flagging with AutoFlag rules.

22. **New Unknown User Non-Member Mention & Bot Pre-Ban Engine (`new_user_mention`)**:
    - **Automatic Kickban on Non-Member Mentions**: If a new, low-reputation user (`reputation <= 5`, `posts <= 5`) sends any message mentioning users or bots who are not already active members of the group chat, the bot immediately:
      - Deletes the offending message (`ActionDeleteMessage`).
      - Issues a permanent ban across all monitored channels and supergroups (`ActionBanUser`).
      - Deducts reputation points (`-50`).
      - Dispatches a trigger ban alert to the Private Moderation Group.
    - **Pre-Ban List Registration & Autoban on Join & Message**: Any bots mentioned by the new unknown user are immediately recorded into the persistent `banned_usernames` ban list and associated in `user_invites` as invited by the banned sender. When any of the pre-banned bots or banned user invitees interact with any monitored group:
      - **Join & Chat Member Interception**: Join messages and Shieldy challenges are purged immediately, and an immediate cross-group ban and -50 reputation penalty are applied.
      - **Message Ingestion Defense**: Any messages posted by pre-banned bots or invitees of banned users (including empty service-like messages or initial posts) are immediately intercepted, deleted, purged across groups, and permanently autobanned without bypassing moderation.
      - **Robust Self-Healing Verification**: Hardens Telegram UI unban self-healing to strictly require active Telegram membership (`member`, `administrator`, `creator`). Status `left` or non-participating accounts are never treated as unbanned, and accounts matching the ban list or invited by banned users are disqualified from self-healing.
      - **Immediate Ban on Known IDs**: If a mentioned bot's user ID is already known (or resolved from database records), it is banned across all groups and purged immediately at the moment the spammer is banned.
    - **Historical Backfill**: Automatically scans historical messages from banned accounts to backfill previously mentioned bots into `banned_usernames`.
    - **Exemptions**: Bot administrators, whitelisted users (`reputation >= 100`), and established group members with reputation exceeding the threshold are strictly exempt. Mentions of the moderation bot itself or existing group members/admins do not trigger the rule.

23. **Fallback Profile Risk & Photo Analysis Engine (`profile_risk`)**:
    - **Secondary Evaluation on Clean Primary Pass**: When a new/low-reputation user (`reputation <= 5`, `posts <= 5`) passes all primary detection triggers, `profile_risk` performs a secondary weighted risk evaluation.
    - **Profile Photo Grab & Visual Heuristics**: Downloads the user's Telegram profile photo (`GetFileDirectURL`) and analyzes image dimensions, color uniformity, and high-contrast edge density to detect promotional banners, screenshots, or graphic flyers.
    - **Weighted Scoring Signals**:
      - `"https://wa.me/"` / `"http://wa.me/"` (`+30`) or `"wa.me/"` (`+25`) in bio/profile fields.
      - `"order"` (`+15`, word-boundary) in bio/profile fields.
      - **Bio `@handle` & Solicitation Signals**: Spammy `@handle` in bio (`+25`), solicitation phrase + `@handle` (`+20`), or generic `@handle` in bio (`+10`).
      - **Display Name Structural Signals**: Keyword-stuffed long names (`>50` runes, `+20`), suggestive emoji clusters (`+20`) or dense emojis (`>=4`, `+15`), and mixed Latin+CJK names without a username (`>25` runes, `+15`).
      - **Telegram Star (`is_premium`) Bias**: Adds `+15` (`premium_bias_score`) for new/low-rep accounts with Telegram Star / Premium status.
      - **Photo Analysis**: Adds `+5` for a verified photo, `+15` for graphic/text-banner heuristics, and `+5` for low-resolution avatars.
    - **Reputation Devaluation & Enforcement**: Reaching `ban_score_threshold` (`50`) devalues reputation by `-max(score, ban_penalty)` (at least `-50`) and triggers a cross-group ban and message deletion; reaching `flag_score_threshold` (`30`) devalues reputation by `-score` and flags for moderation review.

24. **Sleeper / Delayed-Profile-Edit Spammer Mitigation (`sleeper_rescan`)**:
    - **Two-Phase Background Profile Rescan**: Automatically re-fetches profiles and re-evaluates all profile/bio rules (`new_user_spam_bio`, `new_user_cjk`, `profile_risk`, etc.) for newly joined unbanned low-reputation users (`reputation <= 5`) who passed initial join checks:
      - **Fast Phase**: Rescans every **5 minutes** during the first **1 hour** after joining.
      - **Slow Phase**: Rescans every **1 hour** from **1 hour to 24 hours** after joining.
    - **Automatic Enforcement**: Any user who adds spam bio links, spam keywords, or risky profile signals after joining is automatically banned across all monitored groups with reputation penalized and a trigger ban alert dispatched.

25. **6-Hour Unposted Join Message Cleanup Loop**:
    - **Automatic Chat Decluttering**: Records the Telegram join service message ID (`join_message_id`) in `user_joins` and runs a background cleanup loop every 15 minutes.
    - **Selective Removal**: After **6 hours**, deletes join messages for new users who have **not posted** in the chat (or were flagged/banned), while **preserving** join messages for new users who interacted and were not flagged.

26. **DB-Trained Statistical Profile Classifier (`statistical_profile`)**:
    - **Balanced-Prior Naive Bayes**: Trains on `known_good_data` and `known_bad_data` profiles over normalized character n-grams, ASCII word tokens, and structural profile signals (`min_df: 2`) to catch rotated or previously unseen spam wordings.
    - **Thresholded Enforcement**: Automatically bans at `P(bad) >= 0.98` (`ban_threshold`) and flags for review at `P(bad) >= 0.90` (`flag_threshold`) for new high-ID, low-reputation accounts.

27. **Background Photo Cache, Perceptual Hashing & Bad-Photo Matching (`photo_cache`)**:
    - **Background Fingerprinting**: Periodically downloads newly referenced profile photos, computes non-reversible **SHA-256** and **64-bit dHash** fingerprints, and caches benign copies in `photo_cache/` with a **7-day TTL**.
    - **Zero-Store Ban Purge**: Never persists raw image bytes for banned or bad-hash-matched accounts (fingerprinted in memory only), and automatically purges local cached files on ban while retaining hashes in `cached_photos` for auditing.
    - **In-Memory Bad-Photo Matching**: `profile_risk` checks incoming profile photos against known-bad SHA-256 and 64-bit dHash records (max Hamming distance `6`, excluding low-entropy flat/blank dHashes from fuzzy matching), adding `+50` risk score on match.
    - **Offline Photo Audit**: Inspect fingerprints, search by dHash Hamming distance, and run manual purges via `./gogcbot photo-audit`.

---

## 🚀 Installation & Usage

### Building from Source

```bash
git clone https://github.com/angch/gogcbot.git
cd gogcbot
CGO_ENABLED=0 go build -o gogcbot main.go
```

---

## 🛠️ CLI Commands & Service Management

### Standard CLI Commands

```bash
# 1. Generate default configuration file
./gogcbot init-config --output config.yaml

# 2. Run the bot interactively in foreground
./gogcbot run --config config.yaml

# 3. Check database statistics & config status offline
./gogcbot status --config config.yaml

# 4. Perform a manual database retention cleanup (7-day logs & 50 posts/user cap)
./gogcbot cleanup --config config.yaml

# 5. List known good and bad users (with manual moderator bans highlighted) in Markdown form
./gogcbot list-users --config config.yaml
./gogcbot list-users --config config.yaml --output user_directory.md
./gogcbot list-users --config config.yaml --manual-bans-only

# 6. Backfill user profiles (bios and profile pictures) from Telegram API into user_profiles table
./gogcbot backfill-profiles --config config.yaml
./gogcbot backfill-profiles --config config.yaml --force --delay-ms 100

# 7. List or batch-ban unbanned new/unknown users with few messages (with or without bios) and low reputation (<= 20)
./gogcbot list-unknownusers --config config.yaml
./gogcbot list-unknownusers --config config.yaml --keyword "沃尔玛" --output unknownusers.md
./gogcbot list-unknownusers --config config.yaml --max-posts 5
./gogcbot list-unknownusers --config config.yaml --max-rep 20
./gogcbot list-unknownusers --config config.yaml --ban

# 8. Manually rescan low-reputation users (>24h since last scan) - dry-run preview unlocks 1-hour live execution gate
./gogcbot rescan-users --config config.yaml
./gogcbot rescan-users --config config.yaml --max-rep 20 --hours 24
./gogcbot rescan-users --config config.yaml --cached --limit 100
./gogcbot rescan-users --config config.yaml --force
# Execute bans live (requires prior dry-run preview):
./gogcbot rescan-users --config config.yaml --live

# 9. Validate all detection rules against Known Good & Known Bad datasets (0 false-positive check)
./gogcbot validate-rules --config config.yaml

# 10. Inspect or synchronize Known Good (rep >= 50) and Known Bad datasets in SQLite
./gogcbot known-data --config config.yaml
./gogcbot known-data --config config.yaml --list
./gogcbot known-data --config config.yaml --sync

# 11. Send a message to a Telegram group/channel as the bot
./gogcbot send -1001234567890 "Important announcement" --config config.yaml
./gogcbot send -1001234567890 -m "*Bold message*" --config config.yaml

# 12. Dump all known database info and profiles for a user by @tag or numeric ID
./gogcbot user @spambot --config config.yaml
./gogcbot user 555666 --config config.yaml
./gogcbot user @spambot --config config.yaml --json
./gogcbot user 555666 --config config.yaml --output user_dossier.md

# 13. Audit all banned users across monitored channels & groups (<= 1 req/sec) and enforce missing kick bans
./gogcbot bancheck --config config.yaml
./gogcbot bancheck --config config.yaml --dry-run
./gogcbot bancheck --config config.yaml --delay-ms 1000

# 14. Seed members from monitored groups via MTProto into users & user_joins tables
./gogcbot seedmembers --config config.yaml --api-id 12345678 --api-hash "your_api_hash"
./gogcbot seedmembers --config config.yaml --dry-run
TG_API_ID=12345678 TG_API_HASH="your_api_hash" ./gogcbot seedmembers --config config.yaml

# 15. Offline audit of cached_photos fingerprints (SHA-256, 64-bit dHash), labels, and retention purges
./gogcbot photo-audit --config config.yaml --limit 50
./gogcbot photo-audit --config config.yaml --dhash <16-hex-dhash> --max-hamming 6
./gogcbot photo-audit --config config.yaml --purge-banned --purge-older-than 7
```

### OS System Service Management (Windows Service / Systemd / launchd)

You can run `gogcbot` as a background system service that starts automatically on boot:

```bash
# Install as an OS service
./gogcbot service install --config C:\path\to\config.yaml

# Start the background service
./gogcbot service start

# Check the background service status
./gogcbot service status

# Stop the background service
./gogcbot service stop

# Uninstall the OS service
./gogcbot service uninstall
```

For Linux `systemd` user supervision with single-instance file locking (`gogcbot.db.lock`), `SIGHUP` reload (`systemctl --user reload gogcbot`), and automatic 30s binary-change self-restart, see [contrib/gogcbot.service](file:///home/angch/project/gogcbot/contrib/gogcbot.service) (set `telegram_token` in `config.yaml` or `GOGCBOT_TELEGRAM_TOKEN=...` in `~/.config/gogcbot/env`):

```bash
mkdir -p ~/.config/systemd/user
cp contrib/gogcbot.service ~/.config/systemd/user/gogcbot.service
systemctl --user daemon-reload
systemctl --user enable --now gogcbot.service
```

---

## ⚙️ Configuration (`config.yaml`)

```yaml
telegram_token: "YOUR_TELEGRAM_BOT_TOKEN"
super_admin_id: 123456789             # Super Admin Telegram User ID
moderation_group_id: -1001234567890   # Private Moderation Group Chat ID
db_path: "gogcbot.db"
log_level: "info"
cleanup_interval_hours: 1

auto_flag:
  enabled: true
  low_rep_threshold: 50
  flag_on_links: true
  delete_on_links: true
  new_user_min_posts: 3
  blocked_keywords:
    - "crypto giveaway"
    - "t.me/"
    - "whatsapp.com"
    - "airdrop"

reputation:
  default_initial: 0                  # Default rep for unseen users
  flag_threshold: 40
  approve_bonus: 5
  delete_penalty: 10
  warn_penalty: 20
  mute_penalty: 30
  ban_penalty: 50

detector:
  enabled: true
  new_user_cjk:
    enabled: true
    min_high_user_id: 1000000000       # User ID threshold for newly generated accounts
    max_reputation: 5                  # Maximum reputation score to apply detection
    max_user_posts: 5                  # Post count window for new user evaluation
    min_cjk_chars: 2                   # Minimum CJK characters required (default 2)
    min_cjk_ratio: 0.15                # Minimum CJK character ratio for longer messages (default 0.15)
    rep_penalty: 20                    # Reputation penalty applied upon detection
  new_user_russian:
    enabled: true
    min_high_user_id: 1000000000       # User ID threshold for newly generated accounts
    max_reputation: 5                  # Maximum reputation score to apply detection
    max_user_posts: 5                  # Post count window for new user evaluation
    min_cyrillic_chars: 2              # Minimum Cyrillic characters required (default 2)
    min_cyrillic_ratio: 0.15           # Minimum Cyrillic character ratio for longer messages (default 0.15)
    rep_penalty: 20                    # Reputation penalty applied upon detection
  new_user_spam_bio:
    enabled: true                      # Kick/ban new users with spam/scam profile bios
    max_reputation: 5                  # Maximum reputation score to apply detection
    max_user_posts: 5                  # Post count window for new user evaluation
    rep_penalty: 20                    # Reputation penalty applied upon detection
  red_packet_name:
    enabled: true                      # Kick/ban accounts with red packet emoji CJK names & mixed-caps usernames
    min_high_user_id: 1000000000
    max_reputation: 5
    max_user_posts: 5
    min_username_length: 5
    min_cjk_ratio: 0.5
    min_cjk_chars: 1
    rep_penalty: 20
  username_anomaly:
    enabled: true
    min_high_user_id: 1000000000
    max_reputation: 5
    max_user_posts: 5
    min_score: 3
    flag_only: true
    rep_penalty: 20
  profile_name_keyword_ban:
    enabled: true
    min_high_user_id: 1000000000
    max_reputation: 5
    max_user_posts: 5
    min_score: 3
    flag_only: true
    rep_penalty: 20
    blocked_keywords: ["0壹天", "每日", "吴压", "吾思", "兼织"]
  nonsense_bio:
    enabled: true
    min_high_user_id: 1000000000
    max_reputation: 5
    max_user_posts: 5
    min_words: 5
    flag_only: true
    rep_penalty: 20
  secondary_group:
    enabled: true
    max_reputation: 5
    rep_penalty: 20
  custom_sticker:
    enabled: true                      # Auto kick/ban low-reputation users sending custom stickers (e.g. spammed thumbs up / crypto stickers)
    max_reputation: 5                  # Maximum reputation score to apply detection
    max_user_posts: 5                  # Post count window for new user evaluation
    rep_penalty: 50                    # Reputation penalty applied upon detection
    allow_official_animated_emoji: false # Allow official Telegram animated emoji pack stickers
  new_user_mention:
    enabled: true                      # Autoban new low-rep users mentioning non-members & pre-ban mentioned bots
    min_high_user_id: 0
    max_reputation: 5
    max_user_posts: 5
    rep_penalty: 50
  profile_risk:
    enabled: true                      # Secondary profile + photo risk scoring when primary checks pass
    max_reputation: 5
    max_user_posts: 5
    ban_score_threshold: 50            # Score threshold to ban & devalue reputation
    flag_score_threshold: 30           # Score threshold to flag & devalue reputation
    ban_penalty: 50                    # Minimum reputation devaluation on ban
    premium_bias_score: 15             # Risk bias for new users with Telegram Star (is_premium)
    fetch_photo: true                  # Download and analyze profile photo when primary checks pass
  statistical_profile:
    enabled: true                      # DB-trained Naive Bayes classifier over normalized n-grams & profile signals
    min_high_user_id: 1000000000
    max_reputation: 5
    max_user_posts: 5
    ban_threshold: 0.98                # P(bad) threshold for automatic ban
    flag_threshold: 0.90               # P(bad) threshold for moderation flag
    min_df: 2                          # Minimum training document frequency per feature
    rep_penalty: 50                    # Reputation penalty on statistical ban

shieldy:
  enabled: true                       # Enable Shieldy captcha bot verification
  rep_bonus: 5                        # Rep bonus for typing "I am not a bot"
  max_messages: 5                     # Post count limit for initial user messages
  recheck_delay_minutes: 6            # Delay for verifying & re-issuing permanent bans

sleeper_rescan:
  enabled: true                       # Periodic rescan of new low-rep users for delayed bio edits
  max_reputation: 5
  fast_interval_minutes: 5            # Every 5 minutes for the first hour
  fast_window_hours: 1
  slow_interval_minutes: 60           # Every hour for 24 hours
  slow_window_hours: 24

photo_cache:
  enabled: true                       # Background worker to cache referenced profile photos on disk
  dir: photo_cache                    # Directory for deduplicated cached photos (by file_unique_id)
  interval_minutes: 5                 # Worker polling interval
  batch_size: 10                      # Max uncached photos downloaded per pass
  delay_ms: 500                       # Delay between Telegram file downloads
```

---

## 🤖 Telegram Bot Commands

| Command | Permission | Description |
| :--- | :--- | :--- |
| `/start` | Admin/Mod | Welcome message |
| `/help` | Admin/Mod | Command reference |
| `/status` | Admin/Mod | Bot status, metrics, and database stats |
| `/stats` | Mod Group | 7-day moderation summary PNG card (joins, bans, flags, top triggers) |
| `/checkperms` | Admin/Mod | Verify bot admin rights in current chat |
| `/flag [reason]` | Admin/Mod | Reply to a message to flag it for moderation review |
| `/userinfo <user\|@user>` | Admin/Mod | View user reputation, warning count, profile & post history |
| `/fetchprofile <user>` | Admin/Mod | Fetch fresh Telegram profile (bio & picture) & cache in DB |
| `/backfillprofiles [force]` | Admin/Mod | Backfill bios and profile photos for tracked users (marks not-found users to skip repeats) |
| `/setsuperadmin` | First User / Super Admin | Set self as Super Admin (persists to `config.yaml`) |
| `/setmodgroup` | Super Admin | Set current group as Private Moderation Group |
| `/addgroup` | Admin/Mod | Add current group to monitored groups |
| `/removegroup` | Admin/Mod | Remove current group from monitored groups |
| `/setprimarygroup [chat_id]` | Admin/Mod | Set group as Primary Group |
| `/setsecondarygroup [chat_id]` | Admin/Mod | Set group as Secondary Group |
| `/listgroups` | Admin/Mod | List all monitored groups with Primary/Secondary badges |
| `/rep <user> [delta]` | Admin/Mod | Check or adjust user reputation |
| `/warn <user>` | Admin/Mod | Warn user, delete message, deduct rep |
| `/resetwarns <user>` | Admin/Mod | Reset warning count for user to 0 |
| `/mute <user> [hours]` | Admin/Mod | Mute user in group & deduct rep |
| `/ban <user>` | Admin/Mod | Ban user across all monitored groups |
| `/unban <user>` | Admin/Mod | Unban user across groups |
| `/promote <user>` | Admin/Mod | Promote user to Bot Admin & set rep to 100 |
| `/demote <user>` | Super Admin | Remove Bot Admin privileges and reset rep |
| `/listusers` | Admin/Mod | List known good/bad users and moderation status |
| `/listunknownusers [kw] [ban]` | Admin/Mod | Compact monospace table list or batch-ban unbanned new users with few messages (with or without bios) |
| `/rescanusers [live] [force]` | Admin/Mod | Manually rescan low-rep users (>24h since last scan, dry-run by default; use 'live' to execute) |
| `/send <group> <text>` | Super Admin / Bot Admin | Send a message to a monitored Telegram group/channel as the bot |
| `/bancheck [dryrun]` | Admin/Mod | Audit all banned users across monitored channels/groups (<= 1 req/sec) & enforce missing kick bans |
| `/cleanup` | Admin/Mod | Run retention cleanup on demand |
| `/getdb` | Bot Admin (Direct PM only) | Download a copy of current SQLite3 database |

---

## 🛡️ License

MIT License

## Optional admin-log review

This worker checks suspected automated verification bypasses in monitored supergroups. Telegram’s [admin log](https://core.telegram.org/method/channels.getAdminLog) supplies the evidence needed to distinguish a member’s action from moderator cleanup. Missing or ambiguous evidence skips enforcement.

A confirmed match permanently bans the account in the affected supergroup, revokes its posts and removes eligible join notices and verification challenges. The bot resolves a pending review or records a new resolved flag. Other groups are unaffected. A resolved review prevents replay.

### Operator setup

1. Upgrade all processes sharing the database before provisioning the policy. Older versions treat every snippet as a general spam filter. Remove private policy entries before rolling back to such a version.
2. Set positive values for `detector.join_review_min_id` and `detector.join_review_seconds` in private `config.yaml`. Keep `detector.enabled` on. Store the deployment’s exact text entries in SQLite under `spam_snippets.category = 'join_ack'`. This category is isolated from general keyword matching.
3. In the service environment, set `TG_API_ID`, `TG_API_HASH` and `TG_ADMIN_LOG_SESSION`. The session path must point to an authenticated MTProto user session with administrator access. Keep it outside the repository, restrict file permissions and avoid concurrent use. The bot must be able to ban members and delete messages.
4. Restart the service to discover supergroups. Check the worker logs for session or permission errors. Review is limited by Telegram’s recent event history and rate limits. Unset `TG_ADMIN_LOG_SESSION` and restart to disable this worker.

Keep production values, examples from real accounts and incident reports out of source, tests and commit messages. Use synthetic fixtures for tests and the private database for real regression data.
