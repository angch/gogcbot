package db

import "time"

// JoinReviewCandidates finds messages worth checking against Telegram's admin log.
// Compare decoded times because SQLite stores Go timestamps with timezone suffixes.
func (d *DB) JoinReviewCandidates(since time.Time, minID int64, window time.Duration) ([]Message, error) {
	if minID <= 0 || window <= 0 {
		return nil, nil
	}
	rows, err := d.Query(`
        SELECT m.chat_id, m.message_id, m.user_id, m.text, m.created_at, j.joined_at
        FROM messages m
        JOIN users u ON u.user_id = m.user_id
        JOIN groups g ON g.chat_id = m.chat_id AND g.is_monitored
        JOIN user_joins j ON j.user_id = m.user_id AND j.chat_id = m.chat_id
        WHERE m.created_at >= ? AND m.user_id >= ? AND j.chat_type = 'supergroup'
          AND j.telegram_join
          AND NOT (m.has_media OR m.is_forward OR u.is_bot OR u.is_admin OR u.is_banned)
          AND u.reputation < 100
          AND lower(trim(m.text)) IN (
              SELECT lower(trim(snippet)) FROM spam_snippets WHERE category = ? AND trim(snippet) <> ''
          )
          AND NOT EXISTS (
              SELECT 1 FROM flagged_posts f WHERE f.group_chat_id = m.chat_id
                AND f.group_message_id = m.message_id AND f.status <> 'pending'
          )
    `, since.UTC().AddDate(0, 0, -1).Format(time.DateOnly), minID, JoinReviewCategory)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var result []Message
	for rows.Next() {
		var m Message
		var sentAt, joinedAt any
		if err := rows.Scan(&m.ChatID, &m.MessageID, &m.UserID, &m.Text, &sentAt, &joinedAt); err != nil {
			return nil, err
		}
		m.CreatedAt = parseTime(sentAt)
		joined := parseTime(joinedAt)
		if m.CreatedAt.Before(since) || joined.IsZero() {
			continue
		}
		if delta := m.CreatedAt.Sub(joined); delta >= 0 && delta <= window {
			result = append(result, m)
		}
	}
	return result, rows.Err()
}
