package forwarder

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestRouteHelpAndEndpointReferences(t *testing.T) {
	if strings.HasPrefix(RouteHelp, "/") {
		t.Fatal("help must not look like an outgoing command")
	}
	cases := []struct {
		value string
		chat  string
		topic int
		has   bool
	}{
		{value: "-1003953295839/546", chat: "-1003953295839", topic: 546, has: true},
		{value: "@source/546", chat: "@source", topic: 546, has: true},
		{value: "https://t.me/c/3953295839/546", chat: "-1003953295839", topic: 546, has: true},
		{value: "https://t.me/public_group/546", chat: "@public_group", topic: 546, has: true},
		{value: "@source", chat: "@source"},
	}
	for _, tc := range cases {
		got, err := endpointReference(tc.value)
		if err != nil || got.chat != tc.chat || got.hasTopic != tc.has || (tc.has && got.topic != tc.topic) {
			t.Fatalf("%s got %#v err %v", tc.value, got, err)
		}
	}
	if _, err := endpointReference("https://t.me/c/not-a-number/1"); err == nil || err.Error() != "Telegram 私有群话题链接格式不正确" {
		t.Fatalf("private topic link: %v", err)
	}
}

func TestSplitShellMatchesPythonQuoting(t *testing.T) {
	got, err := splitShell(`add @source/7 @target/9 forward`)
	if err != nil || strings.Join(got, "|") != "add|@source/7|@target/9|forward" {
		t.Fatalf("%#v %v", got, err)
	}
	quoted, err := splitShell(`add "a b" c`)
	if err != nil || strings.Join(quoted, "|") != "add|a b|c" {
		t.Fatalf("%#v %v", quoted, err)
	}
	if _, err := splitShell(`add "foo`); err == nil || err.Error() != "No closing quotation" {
		t.Fatalf("quote error %v", err)
	}
}

func TestRouteCommandParsesConfigurationAndErrors(t *testing.T) {
	ctx := context.Background()
	routes := mustRoutes()
	service, err := NewForwarderManagementService(routes, ForwarderManagementConfig{})
	if err != nil {
		t.Fatal(err)
	}
	commands, err := NewForwarderCommands(service, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := commands.Handle(ctx, ControlCommand{RawArguments: "add -1001 -2001"})
	if err != nil || result.Text != "Route 1 is configured." {
		t.Fatalf("%q %v", result.Text, err)
	}
	stored, err := routes.ListAll(ctx)
	if err != nil || len(stored) != 1 || stored[0].Mode != ForwardModeForward || !stored[0].FallbackToCopy {
		t.Fatalf("stored %#v %v", stored, err)
	}
	shown, err := commands.Handle(ctx, ControlCommand{RawArguments: "show 1"})
	if err != nil || !strings.Contains(shown.Text, "keywords: none") || !strings.Contains(shown.Text, "fallback to copy: true") {
		t.Fatalf("show %q %v", shown.Text, err)
	}
	enabled, err := commands.Handle(ctx, ControlCommand{RawArguments: "disable 1"})
	if err != nil || enabled.Text != "Route 1 is disabled." {
		t.Fatalf("%q %v", enabled.Text, err)
	}
	enabled, err = commands.Handle(ctx, ControlCommand{RawArguments: "enable 1"})
	if err != nil || enabled.Text != "Route 1 is enabled." {
		t.Fatalf("%q %v", enabled.Text, err)
	}
	removed, err := commands.Handle(ctx, ControlCommand{RawArguments: "remove 1"})
	if err != nil || removed.Text != "Route 1 is removed." {
		t.Fatalf("%q %v", removed.Text, err)
	}
	empty, err := commands.Handle(ctx, ControlCommand{RawArguments: "list"})
	if err != nil || empty.Text != "No forwarding routes." {
		t.Fatalf("%q %v", empty.Text, err)
	}

	cases := []struct {
		args string
		want string
	}{
		{args: "", want: RouteHelp},
		{args: "help", want: RouteHelp},
		{args: `add "foo`, want: "Invalid arguments: No closing quotation"},
		{args: "show nope", want: "invalid literal for int() with base 10: 'nope'"},
		{args: "add -1001 -2001 nope", want: "'nope' is not a valid ForwardMode"},
		{args: "add -1001 -2001 --nope", want: "未知选项: --nope"},
		{args: "add -1001 -2001 --poll 5x", want: "轮询间隔格式应为 5m、2h 或 1d"},
		{args: "add -1001 -2001 --poll", want: "--poll 必须且只能指定一次间隔"},
		{args: "add a b c d", want: "路由参数数量不正确"},
		{args: "add @source @target", want: "chat reference must be a numeric ID"},
		{args: "add https://t.me/+source_hash -2001 --poll 5m", want: "轮询源不能使用私有邀请链接, 请改用实时模式"},
	}
	for _, tc := range cases {
		result, err := commands.Handle(ctx, ControlCommand{RawArguments: tc.args})
		if err != nil || result.Text != tc.want {
			t.Fatalf("%q got %q err %v", tc.args, result.Text, err)
		}
	}
}

func TestUsernameAndPollCommands(t *testing.T) {
	ctx := context.Background()
	routes := mustRoutes()
	sources := newFakeSources()
	cursors := NewInMemoryPollCursorRepository(nil)
	accesses := NewInMemoryChatAccessRepository(nil)
	service, err := NewForwarderManagementService(routes, ForwarderManagementConfig{
		Sources:  sources,
		Cursors:  cursors,
		Accesses: accesses,
	})
	if err != nil {
		t.Fatal(err)
	}
	commands, err := NewForwarderCommands(service, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := commands.Handle(ctx, ControlCommand{RawArguments: "add @source/7 @target/9 forward"})
	if err != nil || result.Text != "Route 1 is configured." {
		t.Fatalf("%q %v", result.Text, err)
	}
	stored, err := routes.ListAll(ctx)
	if err != nil || len(stored) != 1 {
		t.Fatal(err)
	}
	route := stored[0]
	if route.Source.ChatID != -1001 || !route.Source.HasTopic || route.Source.TopicID != 7 || route.Source.Username != "source" {
		t.Fatalf("source %#v", route.Source)
	}
	if route.Destination.ChatID != -2001 || !route.Destination.HasTopic || route.Destination.TopicID != 9 || route.Destination.Username != "target" {
		t.Fatalf("destination %#v", route.Destination)
	}
	if len(sources.resolutions) != 2 || sources.resolutions[0] != "@source" || sources.resolutions[1] != "@target" {
		t.Fatalf("resolutions %#v", sources.resolutions)
	}
	if len(sources.prepared) != 1 || !sources.prepared[0].join {
		t.Fatalf("prepared %#v", sources.prepared)
	}
	listed, err := commands.Handle(ctx, ControlCommand{RawArguments: "list"})
	if err != nil || listed.Text != "1: Source channel (@source)/7 -> Target group (@target)/9 (forward, enabled)" {
		t.Fatalf("%q %v", listed.Text, err)
	}

	routes = mustRoutes()
	sources = newFakeSources()
	cursors = NewInMemoryPollCursorRepository(nil)
	service, err = NewForwarderManagementService(routes, ForwarderManagementConfig{Sources: sources, Cursors: cursors})
	if err != nil {
		t.Fatal(err)
	}
	commands, err = NewForwarderCommands(service, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commands.Handle(ctx, ControlCommand{RawArguments: "add @source @target forward --poll 5m"}); err != nil {
		t.Fatal(err)
	}
	stored, err = routes.ListAll(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !stored[0].Source.IsPolled() || stored[0].Source.PollEvery != 300*time.Second {
		t.Fatalf("poll %#v", stored[0].Source)
	}
	if len(sources.prepared) != 1 || sources.prepared[0].join {
		t.Fatalf("poll prepare %#v", sources.prepared)
	}
	cursor, ok, err := cursors.Get(ctx, -1001)
	if err != nil || !ok || cursor.LastMessageID != 42 {
		t.Fatalf("cursor %#v ok %v err %v", cursor, ok, err)
	}
	listed, err = commands.Handle(ctx, ControlCommand{RawArguments: "list"})
	if err != nil || listed.Text != "1: Source channel (@source) -> Target group (@target) (forward, enabled, poll=5m)" {
		t.Fatalf("%q %v", listed.Text, err)
	}

	sources.failEnsure = NewPermanentDeliveryError("无法加入源频道")
	failed, err := commands.Handle(ctx, ControlCommand{RawArguments: "add @source @target"})
	if err != nil || failed.Text != "无法加入源频道" {
		t.Fatalf("%q %v", failed.Text, err)
	}
}

func TestInviteLinksAndGeneratedRoutes(t *testing.T) {
	ctx := context.Background()
	routes := mustRoutes()
	sources := newFakeSources()
	sourceLink := "https://t.me/+source_hash"
	targetLink := "https://t.me/joinchat/target_hash"
	sourceIdentity, err := NewChatIdentityOptional(-1001, "", sourceLink)
	if err != nil {
		t.Fatal(err)
	}
	targetIdentity, err := NewChatIdentityOptional(-2001, "", targetLink)
	if err != nil {
		t.Fatal(err)
	}
	sources.identities[sourceLink] = sourceIdentity
	sources.identities[targetLink] = targetIdentity
	accesses := NewInMemoryChatAccessRepository(nil)
	service, err := NewForwarderManagementService(routes, ForwarderManagementConfig{Sources: sources, Accesses: accesses})
	if err != nil {
		t.Fatal(err)
	}
	commands, err := NewForwarderCommands(service, nil)
	if err != nil {
		t.Fatal(err)
	}
	result, err := commands.Handle(ctx, ControlCommand{RawArguments: "add " + sourceLink + " " + targetLink})
	if err != nil || result.Text != "Route 1 is configured." {
		t.Fatalf("%q %v", result.Text, err)
	}
	stored, err := accesses.GetMany(ctx, []int64{-1001, -2001})
	if err != nil || len(stored) != 2 {
		t.Fatalf("%#v %v", stored, err)
	}
	if stored[0].ChatID != -2001 || stored[0].Title != "Target group" || stored[0].InviteLink != targetLink {
		t.Fatalf("target %#v", stored[0])
	}
	if stored[1].ChatID != -1001 || stored[1].Title != "Source channel" || stored[1].InviteLink != sourceLink {
		t.Fatalf("source %#v", stored[1])
	}

	seed := mustRoute(7, mustSource(-7001, SourceConfig{}), mustDestination(-7002, DestinationConfig{}))
	routes = mustRoutes(seed)
	service, err = NewForwarderManagementService(routes, ForwarderManagementConfig{})
	if err != nil {
		t.Fatal(err)
	}
	draft := NewRouteDraft(mustSource(-1001, SourceConfig{}), mustDestination(-2001, DestinationConfig{}))
	first, err := service.AddGeneratedRoute(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	repeated, err := service.AddGeneratedRoute(ctx, draft)
	if err != nil {
		t.Fatal(err)
	}
	if first.ID != 8 || !repeated.Equal(first) {
		t.Fatalf("first %d repeated %d", first.ID, repeated.ID)
	}
	if _, err := service.AddRoute(ctx, seed); err != nil {
		t.Fatal(err)
	}
	if _, err := service.AddRoute(ctx, seed); err != nil {
		t.Fatal(err)
	}
	different := mustRoute(7, mustSource(-1001, SourceConfig{}), mustDestination(-3001, DestinationConfig{}))
	if _, err := service.AddRoute(ctx, different); err == nil || !strings.Contains(err.Error(), "different configuration") {
		t.Fatalf("got %v", err)
	}
	disabled, err := service.SetEnabled(ctx, 8, false)
	if err != nil || disabled.Enabled {
		t.Fatal(err)
	}
	again, err := service.SetEnabled(ctx, 8, false)
	if err != nil || !again.Equal(disabled) {
		t.Fatal(err)
	}
	if err := service.RemoveRoute(ctx, 8); err != nil {
		t.Fatal(err)
	}
	if err := service.RemoveRoute(ctx, 8); err != nil {
		t.Fatal(err)
	}
}

func TestSetKeepsIDAndUpdatesInviteLinks(t *testing.T) {
	ctx := context.Background()
	routes := mustRoutes()
	sources := newFakeSources()
	service, err := NewForwarderManagementService(routes, ForwarderManagementConfig{Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	commands, err := NewForwarderCommands(service, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commands.Handle(ctx, ControlCommand{RawArguments: "add @source @target"}); err != nil {
		t.Fatal(err)
	}
	updated, err := commands.Handle(ctx, ControlCommand{RawArguments: "set 1 @source @target copy"})
	if err != nil || updated.Text != "Route 1 is updated." {
		t.Fatalf("%q %v", updated.Text, err)
	}
	stored, err := routes.ListAll(ctx)
	if err != nil || len(stored) != 1 || stored[0].ID != 1 || stored[0].Mode != ForwardModeCopy {
		t.Fatalf("%#v %v", stored, err)
	}

	sourceLink := "https://t.me/+source_hash"
	targetLink := "https://t.me/+target_hash"
	sourceIdentity, err := NewChatIdentityOptional(-1001, "", sourceLink)
	if err != nil {
		t.Fatal(err)
	}
	targetIdentity, err := NewChatIdentityOptional(-2001, "", targetLink)
	if err != nil {
		t.Fatal(err)
	}
	sources.identities[sourceLink] = sourceIdentity
	sources.identities[targetLink] = targetIdentity
	accesses := NewInMemoryChatAccessRepository(nil)
	routes = mustRoutes()
	service, err = NewForwarderManagementService(routes, ForwarderManagementConfig{Sources: sources, Accesses: accesses})
	if err != nil {
		t.Fatal(err)
	}
	commands, err = NewForwarderCommands(service, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := commands.Handle(ctx, ControlCommand{RawArguments: "add @source @target"}); err != nil {
		t.Fatal(err)
	}
	updated, err = commands.Handle(ctx, ControlCommand{RawArguments: "set 1 " + sourceLink + " " + targetLink})
	if err != nil || updated.Text != "Route 1 is updated." {
		t.Fatalf("%q %v", updated.Text, err)
	}
	saved, err := accesses.GetMany(ctx, []int64{-1001, -2001})
	if err != nil || len(saved) != 2 {
		t.Fatalf("%#v %v", saved, err)
	}
	if saved[0].ChatID != -2001 || saved[0].Title != "Target group" || saved[0].InviteLink != targetLink || saved[0].Username != "" {
		t.Fatalf("target %#v", saved[0])
	}
	if saved[1].ChatID != -1001 || saved[1].Title != "Source channel" || saved[1].InviteLink != sourceLink || saved[1].Username != "" {
		t.Fatalf("source %#v", saved[1])
	}

	sources.identities["-1001"], err = NewChatIdentityOptional(-1001, "", "")
	if err != nil {
		t.Fatal(err)
	}
	updated, err = commands.Handle(ctx, ControlCommand{RawArguments: "set 1 -1001 @target copy"})
	if err != nil || updated.Text != "Route 1 is updated." {
		t.Fatalf("%q %v", updated.Text, err)
	}
	saved, err = accesses.GetMany(ctx, []int64{-1001, -2001})
	if err != nil || len(saved) != 2 || saved[0].InviteLink != targetLink || saved[1].InviteLink != sourceLink {
		t.Fatalf("set without invites should keep previous links: %#v, err=%v", saved, err)
	}
}

func TestAddingRoutePreparesForumTopic(t *testing.T) {
	ctx := context.Background()
	routes := mustRoutes()
	gateway := newFakeGateway()
	gateway.forums[-2001] = true
	gateway.titles[-1001] = "Source channel"
	topics := NewManagedTopicService(NewInMemoryManagedTopicRepository(nil), gateway)
	service, err := NewForwarderManagementService(routes, ForwarderManagementConfig{Topics: topics})
	if err != nil {
		t.Fatal(err)
	}
	route := mustRoute(7, mustSource(-1001, SourceConfig{}), mustDestination(-2001, DestinationConfig{}))
	if _, err := service.AddRoute(ctx, route); err != nil {
		t.Fatal(err)
	}
	if len(gateway.created) != 1 || gateway.created[0].chatID != -2001 || gateway.created[0].title != "Source channel" {
		t.Fatalf("created %#v", gateway.created)
	}

	sources := newFakeSources()
	sources.topicTitles[7] = "Announcements"
	gateway = newFakeGateway()
	gateway.forums[-2001] = true
	topics = NewManagedTopicService(NewInMemoryManagedTopicRepository(nil), gateway)
	routes = mustRoutes()
	service, err = NewForwarderManagementService(routes, ForwarderManagementConfig{Topics: topics, Sources: sources})
	if err != nil {
		t.Fatal(err)
	}
	topicRoute := mustRoute(7, mustSource(-1001, SourceConfig{TopicID: intPtr(7)}), mustDestination(-2001, DestinationConfig{}))
	if _, err := service.AddRoute(ctx, topicRoute); err != nil {
		t.Fatal(err)
	}
	if len(gateway.created) != 1 || gateway.created[0].title != "Source channel/Announcements" {
		t.Fatalf("created %#v", gateway.created)
	}
}

func TestRemoveRouteCleanupOptionsAndGuards(t *testing.T) {
	ctx := context.Background()

	t.Run("default remove skips remote cleanup and removes orphaned poll cursor", func(t *testing.T) {
		polled1 := mustRoute(1, mustSource(-1001, SourceConfig{Polled: true, PollEvery: 5 * time.Minute}), mustDestination(-2001, DestinationConfig{}))
		polled2 := mustRoute(2, mustSource(-1001, SourceConfig{Polled: true, PollEvery: 10 * time.Minute}), mustDestination(-2002, DestinationConfig{}))
		routes := mustRoutes(polled1, polled2)
		cursor, err := NewPollCursor(-1001, 55)
		if err != nil {
			t.Fatal(err)
		}
		cursors := NewInMemoryPollCursorRepository([]PollCursor{cursor})
		sources := newFakeSources()
		gateway := newFakeGateway()
		topic, err := NewManagedTopic(-1001, -2001, 500, "Source", nil)
		if err != nil {
			t.Fatal(err)
		}
		topicRepo := NewInMemoryManagedTopicRepository([]ManagedTopic{topic})
		topics := NewManagedTopicService(topicRepo, gateway)
		service, err := NewForwarderManagementService(routes, ForwarderManagementConfig{
			Topics:  topics,
			Sources: sources,
			Cursors: cursors,
		})
		if err != nil {
			t.Fatal(err)
		}
		commands, err := NewForwarderCommands(service, nil)
		if err != nil {
			t.Fatal(err)
		}

		res, err := commands.Handle(ctx, ControlCommand{RawArguments: "remove 1"})
		if err != nil || res.Text != "Route 1 is removed." {
			t.Fatalf("got %q err %v", res.Text, err)
		}
		if len(sources.leftChats) != 0 || len(gateway.deletedTopic) != 0 {
			t.Fatalf("default remove must not call remote cleanup: left=%v topics=%v", sources.leftChats, gateway.deletedTopic)
		}
		if _, ok, err := cursors.Get(ctx, -1001); err != nil || !ok {
			t.Fatalf("cursor should stay while route 2 still polls -1001: ok=%t err=%v", ok, err)
		}

		res, err = commands.Handle(ctx, ControlCommand{RawArguments: "remove 2"})
		if err != nil || res.Text != "Route 2 is removed." {
			t.Fatalf("got %q err %v", res.Text, err)
		}
		if _, ok, err := cursors.Get(ctx, -1001); err != nil || ok {
			t.Fatalf("cursor should be removed once no polled route remains: ok=%t err=%v", ok, err)
		}
	})

	t.Run("remove with --leave and --delete-topic cleans up when unreferenced", func(t *testing.T) {
		route := mustRoute(1, mustSource(-1001, SourceConfig{}), mustDestination(-2001, DestinationConfig{}))
		routes := mustRoutes(route)
		sources := newFakeSources()
		gateway := newFakeGateway()
		topic, err := NewManagedTopic(-1001, -2001, 501, "Source channel", nil)
		if err != nil {
			t.Fatal(err)
		}
		topicRepo := NewInMemoryManagedTopicRepository([]ManagedTopic{topic})
		topics := NewManagedTopicService(topicRepo, gateway)
		service, err := NewForwarderManagementService(routes, ForwarderManagementConfig{
			Topics:  topics,
			Sources: sources,
		})
		if err != nil {
			t.Fatal(err)
		}
		commands, err := NewForwarderCommands(service, nil)
		if err != nil {
			t.Fatal(err)
		}

		res, err := commands.Handle(ctx, ControlCommand{RawArguments: "remove 1 --leave --delete-topic"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "Route 1 is removed.") ||
			!strings.Contains(res.Text, "话题清理: 已删除自动话题 Source channel (#501)") ||
			!strings.Contains(res.Text, "退出频道: 已退出源频道") {
			t.Fatalf("unexpected reply: %q", res.Text)
		}
		if len(sources.leftChats) != 1 || sources.leftChats[0] != -1001 {
			t.Fatalf("leftChats=%v", sources.leftChats)
		}
		if len(gateway.deletedTopic) != 1 || gateway.deletedTopic[0].chatID != -2001 || gateway.deletedTopic[0].topicID != 501 {
			t.Fatalf("deletedTopic=%#v", gateway.deletedTopic)
		}
		if _, ok, err := topicRepo.Get(ctx, -1001, nil, -2001); err != nil || ok {
			t.Fatalf("managed topic row should be removed: ok=%t err=%v", ok, err)
		}

		// Idempotent second removal with flags should report missing route and skip remote calls.
		again, err := commands.Handle(ctx, ControlCommand{RawArguments: "remove 1 --leave --delete-topic"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(again.Text, "Route 1 is removed.") || !strings.Contains(again.Text, "未找到该路由记录") {
			t.Fatalf("unexpected idempotent reply: %q", again.Text)
		}
		if len(sources.leftChats) != 1 || len(gateway.deletedTopic) != 1 {
			t.Fatalf("idempotent remove should not repeat remote calls")
		}
	})

	t.Run("skips leave and topic deletion when shared or external references exist", func(t *testing.T) {
		r1 := mustRoute(1, mustSource(-1001, SourceConfig{}), mustDestination(-2001, DestinationConfig{}))
		r2 := mustRoute(2, mustSource(-1001, SourceConfig{}), mustDestination(-2001, DestinationConfig{}))
		r2.Enabled = false
		r3 := mustRoute(3, mustSource(-1002, SourceConfig{}), mustDestination(-2002, DestinationConfig{TopicID: intPtr(99)}))
		r4 := mustRoute(4, mustSource(-1003, SourceConfig{Polled: true, PollEvery: 5 * time.Minute}), mustDestination(-2002, DestinationConfig{}))
		r5 := mustRoute(5, mustSource(12345, SourceConfig{}), mustDestination(-2002, DestinationConfig{}))
		routes := mustRoutes(r1, r2, r3, r4, r5)

		sources := newFakeSources()
		gateway := newFakeGateway()
		topic, _ := NewManagedTopic(-1001, -2001, 501, "Shared", nil)
		topicRepo := NewInMemoryManagedTopicRepository([]ManagedTopic{topic})
		topics := NewManagedTopicService(topicRepo, gateway)
		summaryChats := map[int64]bool{-1002: true}
		service, err := NewForwarderManagementService(routes, ForwarderManagementConfig{
			Topics:  topics,
			Sources: sources,
			ExternalChatInUse: func(_ context.Context, chatID int64) (bool, error) {
				return summaryChats[chatID], nil
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		commands, err := NewForwarderCommands(service, nil)
		if err != nil {
			t.Fatal(err)
		}

		// Route 1 shares source and managed topic with disabled route 2.
		res, err := commands.Handle(ctx, ControlCommand{RawArguments: "remove 1 --leave --delete-topic"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "话题清理(跳过): 自动话题仍被其他路由复用，未删除") ||
			!strings.Contains(res.Text, "退出频道(跳过): 源频道仍被其他路由引用，未退出") {
			t.Fatalf("shared guard reply: %q", res.Text)
		}

		// Route 3 has explicit destination topic and source used by summarizer.
		res, err = commands.Handle(ctx, ControlCommand{RawArguments: "remove 3 --leave --delete-topic"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "话题清理(跳过): 路由使用的是手动指定话题，未删除") ||
			!strings.Contains(res.Text, "退出频道(跳过): 源频道仍被总结规则引用，未退出") {
			t.Fatalf("explicit/summarizer guard reply: %q", res.Text)
		}

		// Route 4 is a polled source without managed topic record.
		res, err = commands.Handle(ctx, ControlCommand{RawArguments: "remove 4 --leave --delete-topic"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "话题清理(跳过): 该路由没有自动创建的话题记录") ||
			!strings.Contains(res.Text, "退出频道(跳过): 轮询源未自动加入，跳过退出") {
			t.Fatalf("polled guard reply: %q", res.Text)
		}

		// Route 5 is a private user chat.
		res, err = commands.Handle(ctx, ControlCommand{RawArguments: "remove 5 --leave"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "退出频道(跳过): 私聊不支持退出") {
			t.Fatalf("private chat guard reply: %q", res.Text)
		}
		if len(sources.leftChats) != 0 || len(gateway.deletedTopic) != 0 {
			t.Fatalf("no remote calls expected: left=%v topics=%v", sources.leftChats, gateway.deletedTopic)
		}
	})

	t.Run("remote failures keep route deleted and report errors clearly", func(t *testing.T) {
		r1 := mustRoute(1, mustSource(-1001, SourceConfig{}), mustDestination(-2001, DestinationConfig{}))
		r2 := mustRoute(2, mustSource(-1002, SourceConfig{}), mustDestination(-2001, DestinationConfig{}))
		routes := mustRoutes(r1, r2)
		sources := newFakeSources()
		sources.failLeave = NewPermanentDeliveryError("当前账号是该频道/群组的创建者，无法退出")
		gateway := newFakeGateway()
		gateway.failDelTopic = NewPermanentDeliveryError("CHAT_ADMIN_REQUIRED")
		topic1, _ := NewManagedTopic(-1001, -2001, 601, "T1", nil)
		topic2, _ := NewManagedTopic(-1002, -2001, 602, "T2", nil)
		topicRepo := NewInMemoryManagedTopicRepository([]ManagedTopic{topic1, topic2})
		topics := NewManagedTopicService(topicRepo, gateway)
		service, err := NewForwarderManagementService(routes, ForwarderManagementConfig{
			Topics:  topics,
			Sources: sources,
		})
		if err != nil {
			t.Fatal(err)
		}
		commands, err := NewForwarderCommands(service, nil)
		if err != nil {
			t.Fatal(err)
		}

		res, err := commands.Handle(ctx, ControlCommand{RawArguments: "remove 1 --leave --delete-topic"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "Route 1 is removed.") ||
			!strings.Contains(res.Text, "话题清理失败: CHAT_ADMIN_REQUIRED") ||
			!strings.Contains(res.Text, "退出频道失败: 当前账号是该频道/群组的创建者，无法退出") {
			t.Fatalf("failure reply: %q", res.Text)
		}
		// Route 1 is gone, but topic1 stays recorded because Telegram deletion failed.
		if _, err := service.GetRoute(ctx, 1); err == nil {
			t.Fatal("route 1 should be deleted despite cleanup failures")
		}
		if _, ok, err := topicRepo.Get(ctx, -1001, nil, -2001); err != nil || !ok {
			t.Fatalf("failed topic delete must preserve managed topic row: ok=%t err=%v", ok, err)
		}

		// Missing topic in Telegram cleans up stale local row; already-left channel reports skipped.
		gateway.failDelTopic = MessageNotFound{}
		sources.failLeave = nil
		sources.leaveResult = LeaveChatAlreadyLeft
		res, err = commands.Handle(ctx, ControlCommand{RawArguments: "remove 2 --leave --delete-topic"})
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(res.Text, "话题清理(跳过): 自动话题 T2 (#602) 在 Telegram 中已不存在，已清理本地记录") ||
			!strings.Contains(res.Text, "退出频道(跳过): 当前账号已不在该源频道中") {
			t.Fatalf("already-gone reply: %q", res.Text)
		}
		if _, ok, err := topicRepo.Get(ctx, -1002, nil, -2001); err != nil || ok {
			t.Fatalf("stale managed topic row should be cleaned up: ok=%t err=%v", ok, err)
		}
	})

	t.Run("remove option parsing errors", func(t *testing.T) {
		service, err := NewForwarderManagementService(mustRoutes(), ForwarderManagementConfig{})
		if err != nil {
			t.Fatal(err)
		}
		commands, err := NewForwarderCommands(service, nil)
		if err != nil {
			t.Fatal(err)
		}
		cases := []struct {
			args string
			want string
		}{
			{args: "remove 1 --unknown", want: "未知选项: --unknown"},
			{args: "remove 1 --leave --leave", want: "--leave 不能重复指定"},
			{args: "remove 1 --delete-topic --delete-topic", want: "--delete-topic 不能重复指定"},
			{args: "remove 1 2", want: "路由参数数量不正确"},
			{args: "remove --leave", want: "路由参数数量不正确"},
			{args: "remove nope --leave", want: "invalid literal for int() with base 10: 'nope'"},
		}
		for _, tc := range cases {
			got, err := commands.Handle(ctx, ControlCommand{RawArguments: tc.args})
			if err != nil || got.Text != tc.want {
				t.Fatalf("%q got %q err %v, want %q", tc.args, got.Text, err, tc.want)
			}
		}
	})
}
