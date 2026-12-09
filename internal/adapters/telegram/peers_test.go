package telegram

import (
	"context"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
)

func TestRememberChannelUsernameUsesActiveAlias(t *testing.T) {
	client := NewClient(0, "", "", nil, nil)
	manager := peers.Options{}.Build(nil)
	channel := &tg.Channel{ID: 42, Title: "Channel title"}
	channel.SetUsernames([]tg.Username{
		{Username: "inactive"},
		{Username: "collectible", Active: true},
	})
	id := ChannelDialogID(channel.ID)
	client.Remember(manager.Channel(channel))
	if username, ok := client.Username(id); !ok || username != "collectible" {
		t.Fatalf("active alias: got %q (present=%t)", username, ok)
	}
	channel.SetUsername("primary")
	client.Remember(manager.Channel(channel))
	if username, ok := client.Username(id); !ok || username != "primary" {
		t.Fatalf("primary username: got %q (present=%t)", username, ok)
	}
	client.noteChats([]tg.ChatClass{&tg.Channel{ID: channel.ID, Min: true}})
	if username, ok := client.Username(id); !ok || username != "primary" {
		t.Fatalf("minimal channel removed username: got %q (present=%t)", username, ok)
	}
	private := &tg.Channel{ID: channel.ID, Title: channel.Title}
	private.SetUsernames([]tg.Username{{Username: "inactive"}})
	client.noteChats([]tg.ChatClass{private})
	if username, ok := client.Username(id); ok {
		t.Fatalf("inactive aliases should not be used, got %q", username)
	}
}

type dialogTestInvoker func(bin.Encoder, bin.Decoder)

func (f dialogTestInvoker) Invoke(_ context.Context, in bin.Encoder, out bin.Decoder) error {
	f(in, out)
	return nil
}

func TestRefreshDialogsUpdatesMembershipAndChannelDetails(t *testing.T) {
	client := NewClient(0, "", "", nil, nil)
	old := ChannelDialogID(99)
	client.MarkJoined(old)
	first := &tg.Channel{ID: 11, Title: "First"}
	second := &tg.Channel{ID: 42, Title: "Renamed channel"}
	second.SetUsernames([]tg.Username{{Username: "paidalias", Active: true}})
	firstPeer := &tg.PeerChannel{ChannelID: first.ID}
	secondPeer := &tg.PeerChannel{ChannelID: second.ID}
	calls := 0
	client.api = tg.NewClient(dialogTestInvoker(func(in bin.Encoder, out bin.Decoder) {
		calls++
		req, ok := in.(*tg.MessagesGetDialogsRequest)
		if !ok {
			t.Fatalf("unexpected request %T", in)
		}
		box := out.(*tg.MessagesDialogsBox)
		switch calls {
		case 1:
			box.Dialogs = &tg.MessagesDialogsSlice{
				Count: 3,
				Dialogs: []tg.DialogClass{
					&tg.Dialog{Peer: firstPeer, TopMessage: 7},
					&tg.Dialog{Peer: secondPeer, TopMessage: 7},
				},
				Messages: []tg.MessageClass{
					&tg.Message{PeerID: firstPeer, ID: 7, Date: 300},
					&tg.Message{PeerID: secondPeer, ID: 7, Date: 200},
				},
				Chats: []tg.ChatClass{first, second},
			}
		case 2:
			peer, ok := req.OffsetPeer.(*tg.InputPeerChannel)
			if !ok || peer.ChannelID != second.ID || req.OffsetID != 7 || req.OffsetDate != 200 || !req.ExcludePinned {
				t.Fatalf("wrong pagination offset: %+v", req)
			}
			box.Dialogs = &tg.MessagesDialogs{
				Dialogs: []tg.DialogClass{&tg.Dialog{Peer: &tg.PeerChat{ChatID: 23}}},
				Chats:   []tg.ChatClass{&tg.Chat{ID: 23, Title: "Other group"}},
			}
		default:
			t.Fatalf("unexpected extra dialog request")
		}
	}))
	client.manager = peers.Options{}.Build(client.api)
	if err := client.RefreshDialogs(context.Background()); err != nil {
		t.Fatal(err)
	}
	id := ChannelDialogID(second.ID)
	if calls != 2 || client.Joined(old) || !client.Joined(id) || !client.Joined(-23) {
		t.Fatalf("membership snapshot was not refreshed, calls=%d", calls)
	}
	title, _ := client.Title(id)
	username, _ := client.Username(id)
	if title != second.Title || username != "paidalias" {
		t.Fatalf("metadata: title=%q username=%q", title, username)
	}
	client.MarkLeft(id)
	if client.Joined(id) || !client.Joined(-23) {
		t.Fatalf("MarkLeft did not clear only chat %d", id)
	}
}
