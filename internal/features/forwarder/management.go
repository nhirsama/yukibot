package forwarder

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"sync"
)

// ChatReferenceChecker reports whether another feature still uses chatID.
type ChatReferenceChecker func(ctx context.Context, chatID int64) (bool, error)

// ForwarderManagementConfig supplies optional route-management dependencies.
type ForwarderManagementConfig struct {
	Topics            *ManagedTopicService
	Sources           TelegramSourceGateway
	Cursors           PollCursorRepository
	Accesses          ChatAccessRepository
	ExternalChatInUse ChatReferenceChecker
}

// ForwarderManagementService adds, replaces, and prepares forwarding routes.
type ForwarderManagementService struct {
	routes            RouteRepository
	topics            *ManagedTopicService
	sources           TelegramSourceGateway
	cursors           PollCursorRepository
	accesses          ChatAccessRepository
	externalChatInUse ChatReferenceChecker
	addMu             sync.Mutex
}

// NewForwarderManagementService returns the route-management use case.
func NewForwarderManagementService(routes RouteRepository, cfg ForwarderManagementConfig) (*ForwarderManagementService, error) {
	if routes == nil {
		return nil, valueErr("route repository is required")
	}
	return &ForwarderManagementService{
		routes:            routes,
		topics:            cfg.Topics,
		sources:           cfg.Sources,
		cursors:           cfg.Cursors,
		accesses:          cfg.Accesses,
		externalChatInUse: cfg.ExternalChatInUse,
	}, nil
}

// ResolveChat resolves a reference through the source gateway, or parses a numeric ID.
func (s *ForwarderManagementService) ResolveChat(ctx context.Context, reference string) (ChatIdentity, error) {
	if err := ctx.Err(); err != nil {
		return ChatIdentity{}, err
	}
	if s.sources != nil {
		return s.sources.ResolveChat(ctx, reference)
	}
	chatID, err := strconv.ParseInt(reference, 10, 64)
	if err != nil {
		return ChatIdentity{}, valueErr("chat reference must be a numeric ID")
	}
	return NewChatIdentityOptional(chatID, "", "")
}

// ListRoutes returns every stored route.
func (s *ForwarderManagementService) ListRoutes(ctx context.Context) ([]Route, error) {
	return s.routes.ListAll(ctx)
}

// RememberChatAccesses stores join metadata for the resolved endpoints.
func (s *ForwarderManagementService) RememberChatAccesses(ctx context.Context, identities []ChatIdentity) error {
	if s.accesses == nil {
		return nil
	}
	for _, identity := range identities {
		title := ""
		if s.sources != nil {
			if value, ok := s.sources.ChatTitle(identity.ChatID); ok {
				title = value
			}
		}
		if err := s.accesses.Save(ctx, ChatAccess{
			ChatID:     identity.ChatID,
			Title:      title,
			Username:   identity.Username,
			InviteLink: identity.InviteLink,
		}); err != nil {
			return err
		}
	}
	return nil
}

// RouteTitles returns the source and destination titles, or empty strings.
func (s *ForwarderManagementService) RouteTitles(route Route) (string, string) {
	if s.sources == nil {
		return "", ""
	}
	source, _ := s.sources.ChatTitle(route.Source.ChatID)
	destination, _ := s.sources.ChatTitle(route.Destination.ChatID)
	return source, destination
}

// GetRoute returns one route or RouteNotFoundError.
func (s *ForwarderManagementService) GetRoute(ctx context.Context, routeID int) (Route, error) {
	routes, err := s.routes.ListAll(ctx)
	if err != nil {
		return Route{}, err
	}
	for _, route := range routes {
		if route.ID == routeID {
			return route, nil
		}
	}
	return Route{}, RouteNotFoundError{msg: fmt.Sprintf("route %d does not exist", routeID)}
}

// AddRoute stores a new route. The same configuration is idempotent.
func (s *ForwarderManagementService) AddRoute(ctx context.Context, route Route) (Route, error) {
	if err := ctx.Err(); err != nil {
		return Route{}, err
	}
	routes, err := s.routes.ListAll(ctx)
	if err != nil {
		return Route{}, err
	}
	for _, existing := range routes {
		if existing.ID != route.ID {
			continue
		}
		if existing.Equal(route) {
			if err := s.prepareSource(ctx, existing); err != nil {
				return Route{}, err
			}
			if err := s.prepareTopic(ctx, existing); err != nil {
				return Route{}, err
			}
			return existing, nil
		}
		return Route{}, valueErr(fmt.Sprintf("route %d already exists with different configuration", route.ID))
	}
	if err := s.prepareSource(ctx, route); err != nil {
		return Route{}, err
	}
	if err := s.routes.Add(ctx, route); err != nil {
		return Route{}, err
	}
	if err := s.prepareTopic(ctx, route); err != nil {
		return Route{}, err
	}
	return route, nil
}

// AddGeneratedRoute allocates an ID, or returns the route that already matches the draft.
func (s *ForwarderManagementService) AddGeneratedRoute(ctx context.Context, draft RouteDraft) (Route, error) {
	s.addMu.Lock()
	defer s.addMu.Unlock()
	if err := ctx.Err(); err != nil {
		return Route{}, err
	}
	routes, err := s.routes.ListAll(ctx)
	if err != nil {
		return Route{}, err
	}
	for _, existing := range routes {
		if !draft.Matches(existing) {
			continue
		}
		if err := s.prepareSource(ctx, existing); err != nil {
			return Route{}, err
		}
		if err := s.prepareTopic(ctx, existing); err != nil {
			return Route{}, err
		}
		return existing, nil
	}
	provisional, err := draft.Bind(1)
	if err != nil {
		return Route{}, err
	}
	if err := s.prepareSource(ctx, provisional); err != nil {
		return Route{}, err
	}
	route, err := s.routes.AddAuto(ctx, draft)
	if err != nil {
		return Route{}, err
	}
	if err := s.prepareTopic(ctx, route); err != nil {
		return Route{}, err
	}
	return route, nil
}

// ReplaceRoute updates an existing route and prepares its source and topic.
func (s *ForwarderManagementService) ReplaceRoute(ctx context.Context, route Route) (Route, error) {
	if _, err := s.GetRoute(ctx, route.ID); err != nil {
		return Route{}, err
	}
	if err := s.prepareSource(ctx, route); err != nil {
		return Route{}, err
	}
	if err := s.routes.Replace(ctx, route); err != nil {
		var missing KeyError
		if errors.As(err, &missing) {
			return Route{}, RouteNotFoundError{msg: fmt.Sprintf("route %d does not exist", route.ID)}
		}
		return Route{}, err
	}
	if err := s.prepareTopic(ctx, route); err != nil {
		return Route{}, err
	}
	return route, nil
}

// SetEnabled enables or disables one route.
func (s *ForwarderManagementService) SetEnabled(ctx context.Context, routeID int, enabled bool) (Route, error) {
	route, err := s.GetRoute(ctx, routeID)
	if err != nil {
		return Route{}, err
	}
	route.Enabled = enabled
	if enabled {
		if err := s.prepareSource(ctx, route); err != nil {
			return Route{}, err
		}
	}
	if err := s.routes.Replace(ctx, route); err != nil {
		return Route{}, err
	}
	if err := s.prepareTopic(ctx, route); err != nil {
		return Route{}, err
	}
	return route, nil
}

// RemoveRouteOptions selects optional remote cleanup actions when removing a route.
type RemoveRouteOptions struct {
	LeaveSource bool
	DeleteTopic bool
}

// CleanupStatus is the result of one optional post-removal cleanup action.
type CleanupStatus string

const (
	CleanupNotRequested CleanupStatus = ""
	CleanupDone         CleanupStatus = "done"
	CleanupSkipped      CleanupStatus = "skipped"
	CleanupFailed       CleanupStatus = "failed"
)

// CleanupOutcome records what happened for one optional cleanup action.
type CleanupOutcome struct {
	Status CleanupStatus
	Detail string
}

// RemoveRouteResult reports route removal and optional cleanup results.
type RemoveRouteResult struct {
	RouteID int
	Removed bool
	Topic   CleanupOutcome
	Leave   CleanupOutcome
}

// RemoveRoute deletes a route. A missing route is not an error.
func (s *ForwarderManagementService) RemoveRoute(ctx context.Context, routeID int) error {
	_, err := s.RemoveRouteWithOptions(ctx, routeID, RemoveRouteOptions{})
	return err
}

// RemoveRouteWithOptions deletes a route, cleans up orphaned poll cursors, and runs optional remote cleanup.
func (s *ForwarderManagementService) RemoveRouteWithOptions(ctx context.Context, routeID int, options RemoveRouteOptions) (RemoveRouteResult, error) {
	if err := ctx.Err(); err != nil {
		return RemoveRouteResult{}, err
	}
	result := RemoveRouteResult{RouteID: routeID}
	route, err := s.GetRoute(ctx, routeID)
	if err != nil {
		var missing RouteNotFoundError
		if errors.As(err, &missing) {
			return result, nil
		}
		return RemoveRouteResult{}, err
	}
	removed, err := s.routes.Remove(ctx, routeID)
	if err != nil {
		return RemoveRouteResult{}, err
	}
	if !removed {
		return result, nil
	}
	result.Removed = true

	remaining, err := s.routes.ListAll(ctx)
	if err != nil {
		return result, err
	}
	if route.Source.IsPolled() && s.cursors != nil && !hasPolledRouteForChat(remaining, route.Source.ChatID) {
		if err := s.cursors.Remove(ctx, route.Source.ChatID); err != nil {
			return result, err
		}
	}
	if options.DeleteTopic {
		outcome, err := s.cleanupManagedTopic(ctx, route, remaining)
		if err != nil {
			return result, err
		}
		result.Topic = outcome
	}
	if options.LeaveSource {
		outcome, err := s.cleanupSourceMembership(ctx, route, remaining)
		if err != nil {
			return result, err
		}
		result.Leave = outcome
	}
	return result, nil
}

func (s *ForwarderManagementService) cleanupManagedTopic(ctx context.Context, route Route, remaining []Route) (CleanupOutcome, error) {
	if route.Destination.HasTopic {
		return CleanupOutcome{Status: CleanupSkipped, Detail: "路由使用的是手动指定话题，未删除"}, nil
	}
	if s.topics == nil {
		return CleanupOutcome{Status: CleanupSkipped, Detail: "未启用自动话题管理，跳过删除"}, nil
	}
	if hasSharedManagedTopic(remaining, route) {
		return CleanupOutcome{Status: CleanupSkipped, Detail: "自动话题仍被其他路由复用，未删除"}, nil
	}
	deleted, err := s.topics.Delete(ctx, route)
	if err != nil {
		if isCancel(err) {
			return CleanupOutcome{}, err
		}
		return CleanupOutcome{Status: CleanupFailed, Detail: err.Error()}, nil
	}
	switch deleted.State {
	case TopicDeleteDeleted:
		return CleanupOutcome{
			Status: CleanupDone,
			Detail: fmt.Sprintf("已删除自动话题 %s (#%d)", deleted.Title, deleted.TopicID),
		}, nil
	case TopicDeleteAlreadyDeleted:
		return CleanupOutcome{
			Status: CleanupSkipped,
			Detail: fmt.Sprintf("自动话题 %s (#%d) 在 Telegram 中已不存在，已清理本地记录", deleted.Title, deleted.TopicID),
		}, nil
	case TopicDeleteExplicit:
		return CleanupOutcome{Status: CleanupSkipped, Detail: "路由使用的是手动指定话题，未删除"}, nil
	case TopicDeleteNotFound:
		return CleanupOutcome{Status: CleanupSkipped, Detail: "该路由没有自动创建的话题记录"}, nil
	case TopicDeleteGeneral:
		return CleanupOutcome{Status: CleanupSkipped, Detail: "不能删除 General 话题"}, nil
	default:
		return CleanupOutcome{Status: CleanupSkipped, Detail: "未执行话题删除"}, nil
	}
}

func (s *ForwarderManagementService) cleanupSourceMembership(ctx context.Context, route Route, remaining []Route) (CleanupOutcome, error) {
	if route.Source.IsPolled() {
		return CleanupOutcome{Status: CleanupSkipped, Detail: "轮询源未自动加入，跳过退出"}, nil
	}
	if route.Source.ChatID > 0 {
		return CleanupOutcome{Status: CleanupSkipped, Detail: "私聊不支持退出"}, nil
	}
	if s.sources == nil {
		return CleanupOutcome{Status: CleanupSkipped, Detail: "当前不可用 Telegram 客户端，跳过退出"}, nil
	}
	if hasRouteForChat(remaining, route.Source.ChatID) {
		return CleanupOutcome{Status: CleanupSkipped, Detail: "源频道仍被其他路由引用，未退出"}, nil
	}
	if s.externalChatInUse != nil {
		inUse, err := s.externalChatInUse(ctx, route.Source.ChatID)
		if err != nil {
			if isCancel(err) {
				return CleanupOutcome{}, err
			}
			return CleanupOutcome{Status: CleanupFailed, Detail: "检查其他模块引用失败，为安全起见未退出: " + err.Error()}, nil
		}
		if inUse {
			return CleanupOutcome{Status: CleanupSkipped, Detail: "源频道仍被总结规则引用，未退出"}, nil
		}
	}
	leaveResult, err := s.sources.LeaveChat(ctx, route.Source)
	if err != nil {
		if isCancel(err) {
			return CleanupOutcome{}, err
		}
		return CleanupOutcome{Status: CleanupFailed, Detail: err.Error()}, nil
	}
	switch leaveResult {
	case LeaveChatLeft:
		return CleanupOutcome{Status: CleanupDone, Detail: "已退出源频道"}, nil
	case LeaveChatAlreadyLeft:
		return CleanupOutcome{Status: CleanupSkipped, Detail: "当前账号已不在该源频道中"}, nil
	case LeaveChatUnsupported:
		return CleanupOutcome{Status: CleanupSkipped, Detail: "该会话类型不支持自动退出"}, nil
	default:
		return CleanupOutcome{Status: CleanupSkipped, Detail: "未执行退出频道"}, nil
	}
}

func hasPolledRouteForChat(routes []Route, chatID int64) bool {
	for _, route := range routes {
		if route.Source.ChatID == chatID && route.Source.IsPolled() {
			return true
		}
	}
	return false
}

func hasRouteForChat(routes []Route, chatID int64) bool {
	for _, route := range routes {
		if route.Source.ChatID == chatID || route.Destination.ChatID == chatID {
			return true
		}
	}
	return false
}

func hasSharedManagedTopic(routes []Route, target Route) bool {
	_, targetKey := managedTopicKey(target)
	for _, route := range routes {
		if route.Destination.HasTopic {
			continue
		}
		_, key := managedTopicKey(route)
		if key == targetKey {
			return true
		}
	}
	return false
}

func (s *ForwarderManagementService) prepareTopic(ctx context.Context, route Route) error {
	if !route.Enabled || s.topics == nil {
		return nil
	}
	var title *string
	if s.sources != nil {
		value, ok, err := s.sources.SourceTitle(ctx, route.Source)
		if err != nil {
			return err
		}
		if ok {
			title = &value
		}
	}
	_, err := s.topics.Resolve(ctx, route, title)
	return err
}

func (s *ForwarderManagementService) prepareSource(ctx context.Context, route Route) error {
	if !route.Enabled || s.sources == nil {
		return nil
	}
	if err := s.sources.EnsureSource(ctx, route.Source, !route.Source.IsPolled()); err != nil {
		return err
	}
	if !route.Source.IsPolled() || s.cursors == nil {
		return nil
	}
	if _, ok, err := s.cursors.Get(ctx, route.Source.ChatID); err != nil || ok {
		return err
	}
	latest, err := s.sources.LatestMessageID(ctx, route.Source)
	if err != nil {
		return err
	}
	cursor, err := NewPollCursor(route.Source.ChatID, latest)
	if err != nil {
		return err
	}
	return s.cursors.Save(ctx, cursor)
}
