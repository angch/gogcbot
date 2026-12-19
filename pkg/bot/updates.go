package bot

import (
	"context"
	"encoding/json"
	"log"
	"time"

	tgbotapi "github.com/go-telegram-bot-api/telegram-bot-api/v5"
)

// Decode fields added after the pinned Bot API library alongside its update.
type updateUser struct {
	ID      int64 `json:"id"`
	Premium bool  `json:"is_premium"`
}
type updateMessageExtras struct {
	From          updateUser   `json:"from"`
	Members       []updateUser `json:"new_chat_members"`
	ForwardOrigin *struct {
		Date int `json:"date"`
	} `json:"forward_origin"`
}

func (extra updateMessageExtras) applyForwardDate(message *tgbotapi.Message) {
	if message != nil && extra.ForwardOrigin != nil && message.ForwardDate == 0 {
		message.ForwardDate = extra.ForwardOrigin.Date
	}
}

type telegramUpdate struct {
	tgbotapi.Update
	premium map[int64]bool
}

func (u *telegramUpdate) UnmarshalJSON(data []byte) error {
	if err := json.Unmarshal(data, &u.Update); err != nil {
		return err
	}
	var extra struct {
		Message       updateMessageExtras `json:"message"`
		Edited        updateMessageExtras `json:"edited_message"`
		Channel       updateMessageExtras `json:"channel_post"`
		EditedChannel updateMessageExtras `json:"edited_channel_post"`
		Member        struct {
			New struct {
				User updateUser `json:"user"`
			} `json:"new_chat_member"`
		} `json:"chat_member"`
		Join struct {
			From updateUser `json:"from"`
		} `json:"chat_join_request"`
	}
	if err := json.Unmarshal(data, &extra); err != nil {
		return err
	}
	extra.Message.applyForwardDate(u.Message)
	extra.Edited.applyForwardDate(u.EditedMessage)
	extra.Channel.applyForwardDate(u.ChannelPost)
	extra.EditedChannel.applyForwardDate(u.EditedChannelPost)
	for _, user := range append(extra.Message.Members, extra.Message.From, extra.Edited.From, extra.Member.New.User, extra.Join.From) {
		if user.Premium && user.ID != 0 {
			if u.premium == nil {
				u.premium = make(map[int64]bool)
			}
			u.premium[user.ID] = true
		}
	}
	return nil
}

// Use Request so the raw User fields survive long polling. Advance the offset
// only after the update has been handed to the consumer.
func (b *Bot) pollUpdates(ctx context.Context, cfg tgbotapi.UpdateConfig) <-chan telegramUpdate {
	out := make(chan telegramUpdate, b.api.Buffer)
	go func() {
		defer close(out)
		for ctx.Err() == nil {
			resp, err := b.api.Request(cfg)
			var batch []telegramUpdate
			if err == nil {
				err = json.Unmarshal(resp.Result, &batch)
			}
			if err != nil {
				log.Printf("[Bot] Failed to get updates, retrying in 3 seconds: %v", err)
				select {
				case <-ctx.Done():
					return
				case <-time.After(3 * time.Second):
					continue
				}
			}
			for _, update := range batch {
				if update.UpdateID < cfg.Offset {
					continue
				}
				select {
				case <-ctx.Done():
					return
				case out <- update:
					cfg.Offset = update.UpdateID + 1
				}
			}
		}
	}()
	return out
}
