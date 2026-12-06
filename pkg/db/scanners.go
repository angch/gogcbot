package db

import "encoding/json"

type rowScanner interface {
	Scan(dest ...any) error
}

const userSelectCols = `user_id, username, first_name, last_name, language_code, is_premium, reputation, warn_count, is_banned, is_admin, is_bot, created_at, updated_at`

func scanUser(s rowScanner) (User, error) {
	var u User
	err := s.Scan(
		&u.UserID, &u.Username, &u.FirstName, &u.LastName,
		&u.LanguageCode, &u.IsPremium, &u.Reputation, &u.WarnCount,
		&u.IsBanned, &u.IsAdmin, &u.IsBot, &u.CreatedAt, &u.UpdatedAt,
	)
	return u, err
}

func (d *DB) queryUsers(query string, args ...any) ([]User, error) {
	rows, err := d.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var users []User
	for rows.Next() {
		u, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, u)
	}
	return users, rows.Err()
}

const groupSelectCols = `chat_id, title, type, is_monitored, is_primary, added_at, updated_at`

func scanGroup(s rowScanner) (Group, error) {
	var g Group
	err := s.Scan(&g.ChatID, &g.Title, &g.Type, &g.IsMonitored, &g.IsPrimary, &g.AddedAt, &g.UpdatedAt)
	return g, err
}

func (d *DB) queryGroups(whereClause string, args ...any) ([]Group, error) {
	q := `SELECT ` + groupSelectCols + ` FROM groups`
	if whereClause != "" {
		q += ` WHERE ` + whereClause
	}
	rows, err := d.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var groups []Group
	for rows.Next() {
		g, err := scanGroup(rows)
		if err != nil {
			return nil, err
		}
		groups = append(groups, g)
	}
	return groups, rows.Err()
}

const messageSelectCols = `id, chat_id, message_id, user_id, text, has_media, has_links, created_at, sticker_json, is_forward, forward_from_chat_id, forward_from_msg_id, forward_from_user_id, forward_sender_name`

func scanMessage(s rowScanner) (Message, error) {
	var m Message
	var stickerJSON string
	var rawCreatedAt any
	if err := s.Scan(
		&m.ID, &m.ChatID, &m.MessageID, &m.UserID, &m.Text, &m.HasMedia, &m.HasLinks, &rawCreatedAt, &stickerJSON,
		&m.IsForward, &m.ForwardFromChatID, &m.ForwardFromMsgID, &m.ForwardFromUserID, &m.ForwardSenderName,
	); err != nil {
		return m, err
	}
	m.CreatedAt = parseTime(rawCreatedAt)
	if stickerJSON != "" {
		var st StickerInfo
		if err := json.Unmarshal([]byte(stickerJSON), &st); err == nil {
			m.Sticker = &st
		}
	}
	return m, nil
}

const userProfileSelectCols = `user_id, username, first_name, last_name, language_code, is_premium, bio, has_private_forwards, personal_chat_title, personal_chat_username, business_intro, photo_file_id, photo_file_unique_id, photo_small_file_id, photo_small_file_unique_id, photo_count, has_photo, not_found, raw_json, fetched_at, updated_at`

func scanUserProfile(s rowScanner) (UserProfile, error) {
	var p UserProfile
	err := s.Scan(
		&p.UserID, &p.Username, &p.FirstName, &p.LastName, &p.LanguageCode, &p.IsPremium, &p.Bio,
		&p.HasPrivateForwards, &p.PersonalChatTitle, &p.PersonalChatUsername, &p.BusinessIntro,
		&p.PhotoFileID, &p.PhotoFileUniqueID, &p.PhotoSmallFileID, &p.PhotoSmallFileUniqueID,
		&p.PhotoCount, &p.HasPhoto, &p.NotFound, &p.RawJSON, &p.FetchedAt, &p.UpdatedAt,
	)
	return p, err
}
