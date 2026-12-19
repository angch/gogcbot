# GoGCBot High-Level Control Flow, Algorithms & Improvement Analysis

This document describes the runtime control flow, detection pipeline, core algorithms, and concrete improvement opportunities in `gogcbot`.

---

## 1. Runtime Architecture & Background Workers

`Bot.Start(ctx)` in [pkg/bot/bot.go](file:///home/angch/project/gogcbot/pkg/bot/bot.go#L778-L810) runs a single sequential Telegram `getUpdates` loop alongside four background goroutines:

| Component | Entry Point | Schedule / Trigger | Responsibility |
| :--- | :--- | :--- | :--- |
| **Update Loop** | `Bot.Start` -> `handleUpdate` | Long-poll (`Timeout=60s`) | Processes `message`, `edited_message`, `channel_post`, `edited_channel_post`, `callback_query`, `chat_member`, `my_chat_member`, `chat_join_request`. |
| **Retention Cleaner** | `cleaner.Start` | Periodic (`cleanup_interval_hours`) | Purges messages older than 7 days and caps history to 50 posts/user. |
| **Sleeper Rescan** | `StartSleeperRescanLoop` | Fast: 5m (0–1h), Slow: 1h (1–24h) | Re-fetches profiles of new low-rep users (`rep <= 5`) to catch delayed bio/profile edits. |
| **Join Msg Cleanup** | `StartJoinMessageCleanupLoop` | Every 15m (cleans >6h old joins) | Deletes join service messages for users who have not posted or were flagged/banned; preserves active users' join messages. |
| **Photo Cache Worker** | `StartPhotoCacheLoop` | Every `interval_minutes` (default 5m) | Downloads uncached referenced profile photos, computes SHA-256 + 64-bit dHash, caches benign files (7-day TTL), and never stores raw bytes for banned/bad-hash profiles. |

---

## 2. High-Level Control Flow

### 2.1 Update Routing (`handleUpdate`)

```mermaid
flowchart TD
    U["Telegram Update"] --> CQ{"CallbackQuery?"}
    CQ -- Yes --> CB["handleCallbackQuery (mod:approve / delete / warn / mute / ban / known_bad)"]
    CQ -- No --> MSG{"Message / Edited / ChannelPost?"}
    MSG -- Yes --> HM["handleMessage"]
    MSG -- No --> CM{"ChatMember / MyChatMember?"}
    CM -- Yes --> HCM["handleChatMemberUpdate"]
    CM -- No --> JR{"ChatJoinRequest?"}
    JR -- Yes --> LOG["Log & save group (no approve/decline yet)"]
```

### 2.2 Message Processing Pipeline (`handleMessage`)

In [pkg/bot/handlers.go](file:///home/angch/project/gogcbot/pkg/bot/handlers.go#L160-L650):

```mermaid
flowchart TD
    M["Incoming Message"] --> SVC{"Service msg (join/left/pin)?"}
    SVC -- Yes --> JOIN["If NewChatMembers -> handleUserJoined"]
    SVC -- No --> U["GetOrCreateUser + associate @bot mentions"]
    U --> ADM["Admin/SuperAdmin -> ensure rep >= 100"]
    ADM --> WL{"rep >= 100?"}
    WL -- Yes --> CLR["Clear DB ban if set; proceed"]
    WL -- No --> BL["checkAndEnforceBanList (banned_usernames / user_id / inviter)"]
    BL -- Match --> KILL1["Delete msg+fwd+Shieldy+recent, Ban across groups, Rep=-50, Alert"]
    BL -- No --> UB{"user.IsBanned?"}
    UB -- Yes --> SH{"Telegram GetChatMember active (member/admin/creator)?"}
    SH -- Yes --> HEAL["Self-heal: unban + restore rep"]
    SH -- No --> KILL2["Delete msg+recent, Ban across groups"]
    UB -- No --> PM{"Private Chat?"}
    PM -- Yes --> MIR["Log + mirror non-admin PM to Mod Group"]
    PM -- No --> SAVE["Save message + Shieldy check + Command check"]
    SAVE --> DET["Detector.Evaluate (11 primary triggers)"]
    DET -- Triggered --> ACT["ExecuteActions (Delete/Ban/Rep/Flag) + ban mentioned bots"]
    DET -- None --> PR["EvaluateProfileRiskFallback (bio + photo heuristics + bad hash)"]
    PR -- Triggered --> ACT
    PR -- None --> AF["AutoFlag checks (links, blocked_keywords, low_rep <= threshold)"]
```

### 2.3 Join & Rescan Pipeline

Both `handleUserJoined` and `RescanLowRepUsers` / `RunSleeperProfileRescan` converge on `EvaluateUserContext` ([pkg/bot/moderation.go](file:///home/angch/project/gogcbot/pkg/bot/moderation.go#L764-L795)):
1. Check `checkAndEnforceBanList` (join path).
2. Fetch/refresh `UserProfile` from Telegram API (unless `--cached` in rescan).
3. Check primary group membership if the chat is a secondary group.
4. Run `Detector.Evaluate(tCtx)` -> if no primary rule fires, run `EvaluateProfileRiskFallback(tCtx, profile)`.
5. On ban: `DeleteRecentMessagesForUser`, `DeleteShieldyMessagesForUser`, `BanUserAcrossAllGroups` (recursive invite-graph cascade), and schedule a 6-minute Shieldy ban-recheck.

---

## 3. Detection Pipeline & Core Algorithms

### 3.1 Trigger Registration Order (`BuildDetector`)

In [pkg/bot/bot.go](file:///home/angch/project/gogcbot/pkg/bot/bot.go#L851-L925), `Detector.Evaluate` runs all enabled triggers sequentially and returns **all** matching results:

1. `new_user_cjk` — High-ID (`>= 10^9`), low-rep (`<= 5`), new (`<= 5` posts) CJK message detector.
2. `new_user_russian` — High-ID, low-rep, new Cyrillic message detector.
3. `new_user_spam_bio` — Delimiter-stripped keyword & syndicate channel pattern (`letter...digits`) scanner over display name, bio, personal channel, and business intro.
4. `red_packet_cjk_name` — High-ID + `🧧` suffix + `>= 50%` CJK name + mixed-caps username (`>= 5` chars).
5. `username_anomaly` — Algorithmic handle scoring (mixed-case transitions, interleaved digits, Shannon entropy gated by low vowel ratio); `flag_only: true` by default.
6. `profile_name_keyword_ban` — Homoglyph-folded (`o/O/零/〇 -> 0`, `l/L -> 1`) display-name blocklist + DB-backed `zero_tolerance` tier (always immediate ban).
7. `nonsense_bio` — Detects gibberish/random word-soup bios (`flag_only: true` by default).
8. `secondary_group_not_in_primary` — Low-rep user in a secondary group who is not a member of any primary group.
9. `custom_sticker` — Low-rep user sending custom stickers (`msg.Sticker != nil`).
10. `new_user_mention` — New low-rep user mentioning non-members or bots; pre-bans mentioned bots into `banned_usernames`.
11. `statistical_profile` — DB-trained Naive Bayes classifier over profile features.
12. *(Outside `Detector`, fallback only)* `profile_risk` — Weighted profile + photo risk scoring when all 11 primary triggers pass.

### 3.2 Key Algorithms

- **Progressive Script Thresholding (`containsScript`)** in [cjk_new_user_trigger.go](file:///home/angch/project/gogcbot/pkg/detector/cjk_new_user_trigger.go):
  - Counts non-space runes (`totalRunes`) and target-script runes (`scriptCount`, excluding space/punct/symbols).
  - `totalRunes <= 50`: triggers if `scriptCount >= 5` or `ratio >= 0.10` (with `scriptCount >= minChars`).
  - `51..150`: triggers if `scriptCount >= 5` and `ratio >= minRatio` (default `0.15`).
  - `> 150`: triggers if `(scriptCount >= 10 && ratio >= minRatio)` or `scriptCount >= 25`.
- **Statistical Profile Classifier (`StatisticalProfileModel`)** in [statistical_profile_trigger.go](file:///home/angch/project/gogcbot/pkg/detector/statistical_profile_trigger.go):
  - Tokenizes each profile field separately (`DisplayName`, `Bio`, `PersonalChatTitle`, `PersonalChatUsername`, `BusinessIntro`) to extract normalized 2-grams/3-grams (`g2:`, `g3:`), ASCII word tokens (`w:`), and structural/obfuscation flags (`st:bio_at`, `st:mixed_cjk_latin`, `st:has_url`, `st:has_handle`, `st:high_sep_density`).
  - **L2-Normalized Feature Vectors & Regularization**: Normalizes active feature vectors to unit Euclidean length ($\hat{x} = x / \sqrt{|F|}$), scoring each profile as $z = b + \frac{1}{\sqrt{|F|}} \sum_{i \in F} w_i$ and $P(\text{bad}) = \sigma(z)$. This bounds dot-product magnitude regardless of bio length and resists benign-keyword padding evasion. Separate L2 weight decay ($w_i \leftarrow w_i \cdot (1 - \text{lr} \cdot 0.002)$) is applied uniformly once per epoch to prevent overfitting on rare n-grams.
  - **SGD Training (`TrainStatisticalProfileModel`)**: Filters to in-scope samples (`hasSubstantiveProfileEvidence`, `minDF = 2`), caps class-weight ratio ($\le 4.0$), and runs `40` epochs of Stochastic Gradient Descent with deterministic per-epoch shuffling (`epoch + 1`) and decaying learning rate ($\text{lr} = 0.25 / (1 + 0.05 \cdot \text{epoch})$). For each profile, the weighted binary cross-entropy gradient $\text{errGrad} = (\sigma(z) - y) \cdot c_w$ updates `bias -= lr * errGrad` and `weights[f] -= lr * errGrad / sqrt(|F|)`.
  - **Training Lifecycle & Storage**:
    - *Where/when trained*: `BuildDetector` -> `trainStatisticalProfileModelFromDB` ([bot.go](file:///home/angch/project/gogcbot/pkg/bot/bot.go#L1095-L1168)) trains on startup (`NewBot`), during offline `./gogcbot validate-rules`, and live whenever a moderator clicks `🏷️ Add to Known Bad` (`RefreshDetector` in [callbacks.go](file:///home/angch/project/gogcbot/pkg/bot/callbacks.go#L100-L104)).
    - *Where stored*: Trained weights (`weights`, `bias`, `vocab`) live **in memory only** inside `b.detector` (retrained in milliseconds on startup/refresh); labeled training data persists in `gogcbot.db` (`known_good_data`, `known_bad_data`, unbanned `users` with `reputation > 5`, and `user_profiles`).
  - Applies a minimum-evidence gate (`hasSecondaryText || hasDisplayNameSignal(displayName)` and `matched >= 3`) so plain name-only profiles are never auto-banned regardless of length.
  - Supports `mode: enforce | flag_only | shadow`, enforces `P(bad) >= 0.98` -> ban and `P(bad) >= 0.90` -> flag, and attaches top-3 positive feature attributions to alert/log reasons.
- **Profile Photo Analysis & Perceptual Hashing** in [photo_analysis.go](file:///home/angch/project/gogcbot/pkg/detector/photo_analysis.go):
  - Inspects dimensions via `image.DecodeConfig` first (rejecting `> 16_000_000` pixels to prevent image-bomb OOMs), then samples a `<= 64x64` grid for color uniformity (`UniformRatio`) and luminance edge density (`EdgeDensity`, threshold `40.0`).
  - Computes an area-averaged **64-bit dHash** (`9x8` luminance grid).
  - `MatchBadPhotoHash` ([db.go](file:///home/angch/project/gogcbot/pkg/db/db.go)) checks exact `sha256` via index first, then scans the in-memory `badDHashCache` within Hamming distance `<= 6` (ignoring low-entropy dHashes with `<8` or `>56` set bits). A match adds `+50` to `profile_risk`, and `NeedsPhotoAnalysis` uses `maxPhotoScore = 75` so zero-pre-score profiles can still be checked.

---

## 4. Implemented Hardening & Validation

1. **Pre-entry & Evasion Hardening (`pkg/bot`, `pkg/detector`, `pkg/db`)**:
   - `handleChatJoinRequest` checks `user.IsBanned`, `checkAndEnforceBanList`, and `EvaluateUserContext`, declining and banning spam requests before entry.
   - `handleMessage` only early-returns on recognized/authorized commands, requires `msg.From.IsBot` before routing to `handleShieldyChallengeMessage`, handles `SenderChat` / `@Channel_Bot` posts, caps and caches `ExtractMentionedEntities` lookups, and removes `RecordUserInvite` inference from message `@mentions` (`banMentionedBot` skips `b.botUser` and protected users).
   - `FoldHomoglyphs` and `stripSpamSeparators` strip `unicode.Cf` (zero-width/format) and combining marks and fold fullwidth ASCII + Cyrillic lookalikes.
   - `CreateFlaggedPost` deduplicates pending flags per `user_id` as well as `(group_chat_id, group_message_id)`, and `ExecuteActions` skips `ActionFlagMessage` when `ActionBanUser` is present.
2. **Database & Cache Performance (`pkg/db`, `pkg/bot`)**:
   - Dedicated read-only SQLite pool (`readDB`), `COLLATE NOCASE` username indexes (schema v3), and in-memory `badDHashCache`.
   - Shared bounded `ttlBoolCache` for `adminCache`, `primaryMemberCache`, `modGroupCache`, and `mentionMemberCache`.
3. **Confusion Matrix & Fuzz/Synthetic Verification (`pkg/detector`)**:
   - `./gogcbot validate-rules` computes and prints unique-profile Confusion Matrix metrics (`TP`, `FN`, `FP`, `TN`, `Precision`, `Recall`, `F1`, `FPR`) plus per-trigger TP/FP counts.
   - Native Go fuzz targets (`FuzzStatisticalProfile_ThinEvidence`, `FuzzAllTriggers_BenignThinProfiles`) and a 100-case synthetic adversarial/benign evaluation suite (`TestSyntheticEvaluation_100Cases`) verify thin-evidence safety and evasion resistance.

### Proxy-hiring moderation

The optional `detector.proxy_hiring` rule looks for recruitment, an identity or role substitution, and corroborating terms. Related posts by the same sender in one monitored group may supply the signals. Forwarded offers can reach review. Quoted reports and approved evidence do not trigger enforcement.

#### Remote hiring bait

The same moderation workflow checks each post for a remote-work pitch with a low barrier to entry, at least two named regions listed near worldwide eligibility, and an offer of up to four hours per day for at least $500 per month. Recognized employer or role details, contact information, and Telegram link entities suppress the match. The rule considers one post at a time, including media captions. Forwarded and edited posts and Telegram blockquotes can reach moderator review. Text explicitly framed as a report is excluded from enforcement.

Keep the wording in the deployment’s `spam_snippets` table. The rule requires entries under `proxy_hiring_remote_pitch`, `proxy_hiring_remote_entry`, `proxy_hiring_remote_region`, and `proxy_hiring_remote_worldwide`. Populate `proxy_hiring_remote_details` with phrases that identify concrete job details. The service loads these categories at startup. Reload the user service after changes with `systemctl --user reload gogcbot`.

A read-only replay of the initial rules found zero matches among 165 retained posts from December 12–19, 2026, and zero among 60 known-good samples. The supplied example matched. The replay checks text and stored attribution. The live workflow also checks Telegram entities, membership, and posting history. `validate-rules` covers the registered profile and message triggers. The hiring matcher runs separately and has its own detector and moderation tests.

An automatic kick-ban is scoped to the group where the offer appeared. It requires a recent first sighting and join, complete available posting history with no other posts, an account ID above the operator's configured cutoff, and a fresh Telegram membership check. The ID cutoff is a cohort heuristic. Missing history, an inconclusive membership check, or a rejected ban request leaves the offer for review.

Enable review with `detector.proxy_hiring.enabled`. Set `detector.proxy_hiring.min_recent_user_id` to a positive cutoff to allow eligible kick-bans. The dedicated SQLite snippet categories are excluded from general keyword matching. Validate private rule data on a database snapshot and review any extra matches before updating it. Repository tests use synthetic offers and cover negative cases, evidence split across messages, and kick-ban eligibility.

The initial offline replay found one complete offer in retained history, corresponding to a previously moderated case. Its copied review was classified separately. No known-good message samples matched. The replay covers the observed corpus. Accuracy on future posts remains unmeasured.
