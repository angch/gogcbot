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
  - Extracts a deduplicated feature set per profile: normalized 2-grams and 3-grams (`g2:`, `g3:`) over stripped text, ASCII word tokens (`w:`), and structural flags (`sig:has_bio`, `sig:has_channel`, `sig:mixed_cjk_latin`, `sig:long_name`, `sig:no_username`, etc.).
  - Trains once at `BuildDetector` time from `known_good_data` and `known_bad_data` (`minDF = 2`, Laplace `alpha = 1.0`, balanced 0.5 prior).
  - Enforces `P(bad) >= 0.98` -> ban, `P(bad) >= 0.90` -> flag.
- **Profile Photo Analysis & Perceptual Hashing** in [photo_analysis.go](file:///home/angch/project/gogcbot/pkg/detector/photo_analysis.go):
  - Samples a deterministic `<= 64x64` pixel grid: computes 12-bit quantized color uniformity (`UniformRatio`) and adjacent-pixel luminance edge density (`EdgeDensity`, threshold `40.0`). Flags flat-background + sharp-edge graphics/banners (`+15`) and low-res avatars (`<160px`, `+5`).
  - Computes a **64-bit dHash** (`9x8` luminance grid comparing `lum[x] > lum[x+1]`).
  - `MatchBadPhotoHash` ([db.go](file:///home/angch/project/gogcbot/pkg/db/db.go)) checks exact `sha256` via index first, then scans `banned`/`zero_tolerance` dHashes within Hamming distance `<= 6` (ignoring low-entropy dHashes with `<8` or `>56` set bits). A match adds `+50` to `profile_risk`.

---

## 4. Identified Places for Improvement

### High Priority (Correctness & Coverage)

1. ~~**`ProfileRiskTrigger` is excluded from `Detector` and `validate-rules`**~~ ✅ *Implemented*
   - `Detector` now supports `RegisterFallbackTrigger` / `EvaluateFallback`; `BuildDetector` registers `ProfileRiskTrigger` as a fallback trigger and `ValidateAgainstKnownGoodAndBad` evaluates fallback triggers when primary triggers do not fire.

2. ~~**`NeedsPhotoAnalysis` can miss `MatchedBadHash` photos**~~ ✅ *Partially Implemented*
   - `RunPhotoCachePass` now calls `enforceBadPhotoMatch` when an unbanned low-rep user's photo matches a known-bad hash in the background, and `EvaluateProfileRiskFallback` checks `cached_photos` by `file_unique_id` first.

3. **`chat_join_request` is not inspected before approval** *(Remaining)*
   - *Where*: `handleUpdate` (`handlers.go`) and [pre_notification_moderation.md](file:///home/angch/project/gogcbot/docs/pre_notification_moderation.md).
   - *Issue*: Reactive deletion after `new_chat_members` still triggers mobile push notifications before `deleteMessage` completes. `chat_join_request` updates are subscribed and logged, but not yet evaluated/declined pre-entry.
   - *Improvement*: Route `update.ChatJoinRequest` through `EvaluateUserContext` and call `DeclineChatJoinRequest` + cross-group ban on trigger hits (or `ApproveChatJoinRequest` when clean).

### Medium Priority (Performance & Algorithmic)

4. ~~**Duplicate photo downloads & missing cache write-back in `EvaluateProfileRiskFallback`**~~ ✅ *Implemented*
   - `analyzeProfilePhotoWithCache` checks `cached_photos` first and writes newly downloaded fingerprints back immediately.

5. ~~**Static startup-trained `statistical_profile` model**~~ ✅ *Implemented*
   - `TrainStatisticalProfileModel` prunes non-vocab keys (`df < minDF`) after training, and `RefreshDetector()` retrains the detector when moderators click `🏷️ Add to Known Bad`.

6. **Linear dHash scan & non-indexed queries in `pkg/db`** *(Partially Implemented)*
   - ~~`GetRecursiveAssociatedUserIDs` BFS~~ ✅ *Implemented* (now uses a single SQLite `WITH RECURSIVE` CTE).
   - *Remaining*: Cache bad `uint64` dHashes in memory (avoiding `strconv.ParseUint` per row) and add `COLLATE NOCASE` / normalized username indexes for `GetUserByUsername` / `GetUserProfileByUsername`.

7. ~~**`RescanLowRepUsers` vs `RunSleeperProfileRescan` loop duplication**~~ ✅ *Implemented* (extracted `evaluateRescanCandidate`).
   - *Remaining*: Unify `handleMessage`'s manual `TriggerContext` construction with `EvaluateUserContext`.
