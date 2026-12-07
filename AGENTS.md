# Repository Guidelines for Agents

## Commit Messages
Use **Conventional / Semantic Commits**:
- Format: `<type>(<scope>): <imperative summary>`
- Common types: `feat`, `fix`, `perf`, `refactor`, `test`, `docs`, `chore`
- Common scopes: `detector`, `moderation`, `bot`, `db`, `rescan`, `config`, `security`, `repo`
- Keep the summary lowercase after the colon, imperative, and concise (e.g., `fix(detector): add minimum-evidence gate to statistical_profile`).

## Operational Security & Data Hygiene
- **Never** hardcode easily mitigated spam/CSAM keywords or real Telegram user handles/IDs in source code, unit tests, or commit messages.
- Store sensitive or rotatable keywords in `gogcbot.db` (`spam_snippets` table, e.g. `category = 'zero_tolerance'` or `'spam'`), and store real regression profiles in `known_good_data` / `known_bad_data`.
- **Never** commit `gogcbot.db`, `config.yaml`, `session_dump.json`, or compiled binaries.

## Verification Before Commit
Run:
```bash
go test ./...
go tool govulncheck ./...
./gogcbot validate-rules
```

## Verification Before Push
Run:
```bash
go tool nilaway ./...
```
