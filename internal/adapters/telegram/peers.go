package telegram

import (
	"context"
	"errors"
	"strings"

	"github.com/gotd/td/telegram/message/peer"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
)

// Title returns a cached chat title.
func (c *Client) Title(chatID int64) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	title, ok := c.titles[chatID]
	return title, ok && title != ""
}

// Username returns a cached public username without the @ prefix.
func (c *Client) Username(chatID int64) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	name, ok := c.usernames[chatID]
	return name, ok && name != ""
}

// IsForum reports whether the cached chat is a forum.
func (c *Client) IsForum(chatID int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.forums[chatID]
}

// Joined reports whether the chat was present in the loaded dialogs.
func (c *Client) Joined(chatID int64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	_, ok := c.joined[chatID]
	return ok
}

// Remember caches title, username, and forum flags from a resolved peer.
func (c *Client) Remember(peer peers.Peer) {
	if c == nil || peer == nil {
		return
	}
	id := int64(peer.TDLibPeerID())
	title := strings.TrimSpace(peer.VisibleName())
	c.mu.Lock()
	defer c.mu.Unlock()
	if title != "" {
		c.titles[id] = title
	}
	if channel, ok := peer.(peers.Channel); ok {
		c.noteChannel(id, channel.Raw())
	} else if name, _ := peer.Username(); strings.TrimSpace(name) != "" {
		c.usernames[id] = strings.TrimPrefix(strings.TrimSpace(name), "@")
	}
}

// MarkJoined records that this account is a member of the chat.
func (c *Client) MarkJoined(chatID int64) {
	if c == nil || chatID == 0 {
		return
	}
	c.dialogMu.Lock()
	defer c.dialogMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.joined[chatID] = struct{}{}
}

// MarkLeft records that this account is no longer a member of the chat.
func (c *Client) MarkLeft(chatID int64) {
	if c == nil || chatID == 0 {
		return
	}
	c.dialogMu.Lock()
	defer c.dialogMu.Unlock()
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.joined, chatID)
}

// Observe applies users and chats carried by an update.
func (c *Client) Observe(ctx context.Context, entities tg.Entities) {
	users := make([]tg.UserClass, 0, len(entities.Users))
	for _, user := range entities.Users {
		users = append(users, user)
	}
	chats := make([]tg.ChatClass, 0, len(entities.Chats)+len(entities.Channels))
	for _, chat := range entities.Chats {
		chats = append(chats, chat)
	}
	for _, channel := range entities.Channels {
		chats = append(chats, channel)
	}
	c.mu.Lock()
	manager := c.manager
	c.mu.Unlock()
	if manager != nil {
		_ = manager.Apply(ctx, users, chats)
	}
	c.noteUsers(users)
	c.noteChats(chats)
}

func (c *Client) noteUsers(users []tg.UserClass) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, user := range users {
		concrete, ok := user.(*tg.User)
		if !ok || concrete == nil {
			continue
		}
		if title := visibleUser(concrete); title != "" {
			c.titles[concrete.ID] = title
		}
		if name, ok := concrete.GetUsername(); ok && strings.TrimSpace(name) != "" {
			c.usernames[concrete.ID] = strings.TrimPrefix(strings.TrimSpace(name), "@")
		}
	}
}

func (c *Client) noteChats(chats []tg.ChatClass) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, chat := range chats {
		id, ok := ChatDialogID(chat)
		if !ok {
			continue
		}
		switch concrete := chat.(type) {
		case *tg.Chat:
			if title := strings.TrimSpace(concrete.Title); title != "" {
				c.titles[id] = title
			}
		case *tg.ChatForbidden:
			if title := strings.TrimSpace(concrete.Title); title != "" {
				c.titles[id] = title
			}
		case *tg.Channel:
			if title := strings.TrimSpace(concrete.Title); title != "" {
				c.titles[id] = title
			}
			c.noteChannel(id, concrete)
		case *tg.ChannelForbidden:
			if title := strings.TrimSpace(concrete.Title); title != "" {
				c.titles[id] = title
			}
		}
	}
}

// noteChannel is called under c.mu. Minimal channel objects may omit usernames.
func (c *Client) noteChannel(id int64, channel *tg.Channel) {
	if username := channelUsername(channel); username != "" {
		c.usernames[id] = username
	} else if !channel.Min {
		delete(c.usernames, id)
	}
	c.forums[id] = channel.GetForum()
}

func channelUsername(channel *tg.Channel) string {
	name, _ := channel.GetUsername()
	if username := strings.TrimPrefix(strings.TrimSpace(name), "@"); username != "" {
		return username
	}
	aliases, _ := channel.GetUsernames()
	for _, alias := range aliases {
		username := strings.TrimPrefix(strings.TrimSpace(alias.Username), "@")
		if alias.Active && username != "" {
			return username
		}
	}
	return ""
}

func visibleUser(user *tg.User) string {
	if user == nil {
		return ""
	}
	first, _ := user.GetFirstName()
	last, _ := user.GetLastName()
	parts := make([]string, 0, 2)
	if strings.TrimSpace(first) != "" {
		parts = append(parts, strings.TrimSpace(first))
	}
	if strings.TrimSpace(last) != "" {
		parts = append(parts, strings.TrimSpace(last))
	}
	if len(parts) > 0 {
		return strings.Join(parts, " ")
	}
	if name, ok := user.GetUsername(); ok {
		return strings.TrimSpace(name)
	}
	return ""
}

// RefreshDialogs updates chat metadata and replaces the membership snapshot.
func (c *Client) RefreshDialogs(ctx context.Context) error {
	c.dialogMu.Lock()
	defer c.dialogMu.Unlock()
	api, err := c.API()
	if err != nil {
		return err
	}
	manager, err := c.Peers()
	if err != nil {
		return err
	}
	joined := make(map[int64]struct{})
	request := &tg.MessagesGetDialogsRequest{OffsetPeer: &tg.InputPeerEmpty{}, Limit: 100}
	var offsetChatID int64
	for {
		box, err := api.MessagesGetDialogs(ctx, request)
		if err != nil {
			return err
		}
		if _, unchanged := box.(*tg.MessagesDialogsNotModified); unchanged {
			return errors.New("telegram returned an unchanged dialog list without a hash")
		}
		dialogs, messages, users, chats := splitDialogs(box)
		if err := manager.Apply(ctx, users, chats); err != nil {
			return err
		}
		c.noteUsers(users)
		c.noteChats(chats)
		var last *tg.Dialog
		for _, dialog := range dialogs {
			if concrete, ok := dialog.(*tg.Dialog); ok && concrete != nil {
				last = concrete
				if id, ok := DialogID(concrete.Peer); ok {
					joined[id] = struct{}{}
				}
			}
		}
		slice, more := box.(*tg.MessagesDialogsSlice)
		if !more || len(dialogs) == 0 || (slice.Count > 0 && len(joined) >= slice.Count) {
			break
		}
		if last == nil {
			return errors.New("telegram dialogs page has no pagination cursor")
		}
		id, ok := DialogID(last.Peer)
		if !ok || (id == offsetChatID && last.TopMessage == request.OffsetID) {
			return errors.New("telegram dialogs pagination did not advance")
		}
		offsetPeer, err := peer.EntitiesFromResult(slice).ExtractPeer(last.Peer)
		if err != nil {
			return err
		}
		offsetChatID = id
		request.OffsetID = last.TopMessage
		request.OffsetDate = dialogTopDate(messages, id, last.TopMessage)
		request.OffsetPeer = offsetPeer
		request.ExcludePinned = true
	}
	c.mu.Lock()
	c.joined = joined
	c.mu.Unlock()
	return nil
}

func dialogTopDate(messages []tg.MessageClass, chatID int64, messageID int) int {
	for _, message := range messages {
		if top, ok := message.AsNotEmpty(); ok && top.GetID() == messageID {
			if id, ok := DialogID(top.GetPeerID()); ok && id == chatID {
				return top.GetDate()
			}
		}
	}
	return 0
}
