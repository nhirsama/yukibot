package infra

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/rpc"
	"github.com/gotd/td/telegram/peers"
	"github.com/gotd/td/tg"
	"github.com/gotd/td/tgerr"

	"github.com/nhirsama/yukibot/internal/features/forwarder"
)

func TestInviteAndUsernameReferences(t *testing.T) {
	if got := inviteHash("https://t.me/+AbC-def"); got != "AbC-def" {
		t.Fatalf("plus invite = %q", got)
	}
	if got := inviteHash("https://telegram.me/joinchat/AbC"); got != "AbC" {
		t.Fatalf("joinchat = %q", got)
	}
	if got := inviteHash("tg://join?invite=AbC"); got != "AbC" {
		t.Fatalf("tg invite = %q", got)
	}
	if inviteHash("https://t.me/public") != "" || inviteHash("@name") != "" {
		t.Fatal("public references are not invites")
	}
	if got := publicUsername("@news"); got != "news" {
		t.Fatalf("username = %q", got)
	}
	if got := publicUsername("https://t.me/news"); got != "news" {
		t.Fatalf("public link = %q", got)
	}
	if publicUsername("https://t.me/+secret") != "" || publicUsername("123") != "" {
		t.Fatal("non-public references leaked a username")
	}
}

type inviteTestInvoker func(bin.Encoder, *tg.MessagesChatFull)

func (f inviteTestInvoker) Invoke(_ context.Context, in bin.Encoder, out bin.Decoder) error {
	f(in, out.(*tg.MessagesChatFull))
	return nil
}

func TestReadExistingInviteUsesFullChatMetadata(t *testing.T) {
	const link = "https://t.me/+existing"
	api := tg.NewClient(inviteTestInvoker(func(in bin.Encoder, out *tg.MessagesChatFull) {
		exported := &tg.ChatInviteExported{Link: link}
		switch req := in.(type) {
		case *tg.ChannelsGetFullChannelRequest:
			channel := req.Channel.(*tg.InputChannel)
			full := &tg.ChannelFull{ID: channel.ChannelID}
			full.SetExportedInvite(exported)
			out.FullChat = full
		case *tg.MessagesGetFullChatRequest:
			full := &tg.ChatFull{ID: req.ChatID}
			exported.Revoked = req.ChatID != 23
			full.SetExportedInvite(exported)
			out.FullChat = full
		default:
			t.Fatalf("unexpected invite lookup request %T", in)
		}
	}))
	manager := peers.Options{}.Build(api)
	for _, tc := range []struct {
		peer peers.Peer
		want string
	}{
		{peer: manager.Channel(&tg.Channel{ID: 42}), want: link},
		{peer: manager.Chat(&tg.Chat{ID: 23}), want: link},
		{peer: manager.Chat(&tg.Chat{ID: 24}), want: ""},
	} {
		if got, err := readExistingInvite(context.Background(), tc.peer); err != nil || got != tc.want {
			t.Fatalf("chat %d: got %q, err=%v, want %q", tc.peer.ID(), got, err, tc.want)
		}
	}
}

func TestTranslateDeliveryErrors(t *testing.T) {
	flood := translate(tgerr.New(420, "FLOOD_WAIT_3"), false)
	retry, ok := flood.(forwarder.RetryAfter)
	if !ok || retry.Delay != 3*time.Second {
		t.Fatalf("flood = %#v", flood)
	}
	if got := translate(tgerr.New(420, "FLOOD_WAIT_0"), false); got.(forwarder.RetryAfter).Delay != time.Second {
		t.Fatalf("zero flood = %#v", got)
	}
	if got := translate(tgerr.New(420, "SLOWMODE_WAIT_2"), false); got.(forwarder.RetryAfter).Delay != 2*time.Second {
		t.Fatalf("slowmode = %#v", got)
	}
	if _, ok := translate(tgerr.New(400, "MESSAGE_NOT_MODIFIED"), false).(forwarder.MessageNotModified); !ok {
		t.Fatal("expected message not modified")
	}
	if _, ok := translate(tgerr.New(400, "MSG_ID_INVALID"), false).(forwarder.MessageNotFound); !ok {
		t.Fatal("expected message not found")
	}
	native := translate(tgerr.New(400, "CHAT_FORWARDS_RESTRICTED"), true)
	if _, ok := native.(forwarder.NativeForwardUnsupported); !ok {
		t.Fatalf("native restriction = %#v", native)
	}
	permanent := translate(tgerr.New(400, "CHAT_FORWARDS_RESTRICTED"), false)
	if _, ok := permanent.(forwarder.PermanentDeliveryError); !ok {
		t.Fatalf("copy restriction = %#v", permanent)
	}
	if !errors.Is(translate(context.Canceled, false), context.Canceled) {
		t.Fatal("cancel should pass through")
	}
	deadline := translate(context.DeadlineExceeded, false)
	if got, ok := deadline.(forwarder.RetryAfter); !ok || got.Delay != time.Second {
		t.Fatalf("deadline = %#v", deadline)
	}
	network := translate(timeoutError{}, false)
	if got, ok := network.(forwarder.RetryAfter); !ok || got.Delay != time.Second {
		t.Fatalf("network = %#v", network)
	}
	value := forwarder.NewValueError("keep")
	if translate(value, false) != value {
		t.Fatal("value error should pass through")
	}
	if reply := inputReply(forwarder.DestinationEndpoint{HasTopic: true, TopicID: 1}, nil); reply == nil {
		t.Fatal("general topic should still reply")
	} else if message := reply.(*tg.InputReplyToMessage); message.ReplyToMsgID != 1 || message.TopMsgID != 0 {
		t.Fatalf("general reply = %+v", message)
	}
	ordinary := 9
	reply := inputReply(forwarder.DestinationEndpoint{HasTopic: true, TopicID: 4}, &ordinary).(*tg.InputReplyToMessage)
	if reply.ReplyToMsgID != 9 || reply.TopMsgID != 4 {
		t.Fatalf("topic reply = %+v", reply)
	}
	same := inputReply(forwarder.DestinationEndpoint{HasTopic: true, TopicID: 4}, ptr(4)).(*tg.InputReplyToMessage)
	if same.TopMsgID != 0 {
		t.Fatalf("matching topic should omit top id: %+v", same)
	}
}

type disconnectingProcessor struct {
	engine   *rpc.Engine
	attempts []int
}

func (p *disconnectingProcessor) Execute(ctx context.Context, jobs []forwarder.ForwardJob) (forwarder.ProcessingReport, error) {
	p.attempts = append(p.attempts, jobs[0].Attempts)
	if len(p.attempts) == 1 {
		err := p.engine.Do(ctx, rpc.Request{MsgID: 1})
		return nil, translate(err, true)
	}
	return forwarder.ForwardingReport{}, nil
}

func TestForwarderRetriesAfterTelegramConnectionCloses(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sent := make(chan struct{}, 1)
	engine := rpc.New(func(context.Context, int64, int32, bin.Encoder) error {
		sent <- struct{}{}
		return nil
	}, rpc.Options{RetryInterval: time.Hour})
	defer engine.ForceClose()
	go func() {
		select {
		case <-sent:
			engine.NotifyAcks([]int64{1})
			engine.ForceClose()
		case <-ctx.Done():
		}
	}()

	now := time.Unix(100, 0)
	processor := &disconnectingProcessor{engine: engine}
	queue := forwarder.NewInMemoryForwardJobRepository()
	runner, err := forwarder.NewForwardJobRunner(queue, processor, forwarder.ForwardJobRunnerConfig{
		Clock: func() time.Time { return now },
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Enqueue(ctx, []forwarder.PendingForwardJob{
		{Kind: forwarder.ForwardJobReceive, DeduplicationKey: "interrupted", AvailableAt: now},
		{Kind: forwarder.ForwardJobReceive, DeduplicationKey: "later", AvailableAt: now},
	}); err != nil {
		t.Fatal(err)
	}
	if processed, err := runner.ProcessOnce(ctx); err != nil || !processed {
		t.Fatalf("interrupted RPC should reschedule the job, got processed=%t err=%v", processed, err)
	}
	if processed, err := runner.ProcessOnce(ctx); err != nil || processed {
		t.Fatalf("expected retry backoff, got processed=%t err=%v", processed, err)
	}
	now = now.Add(time.Second)
	for _, wantAttempt := range []int{2, 1} {
		if processed, err := runner.ProcessOnce(ctx); err != nil || !processed {
			t.Fatalf("expected queued job to complete, got processed=%t err=%v", processed, err)
		}
		if got := processor.attempts[len(processor.attempts)-1]; got != wantAttempt {
			t.Fatalf("attempt=%d, want %d", got, wantAttempt)
		}
	}
}

type timeoutError struct{}

func (timeoutError) Error() string   { return "timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

var _ net.Error = timeoutError{}

func ptr(value int) *int { return &value }
