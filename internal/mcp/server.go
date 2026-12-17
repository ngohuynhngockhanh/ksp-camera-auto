package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/redbida"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/shinobi"
)

// EventProvisionResult describes the outcome of 1-click camera webhook
// provisioning (Hikvision HttpHostNotification, Uniview LAPI Event/Subscription,
// Raysharp EventPush, or ONVIF WS-BaseNotification).
type EventProvisionResult struct {
	OK             bool   `json:"ok"`
	ID             string `json:"id"`
	Vendor         string `json:"vendor"`
	WebhookURL     string `json:"webhook_url"`
	SubscriptionID string `json:"subscription_id,omitempty"`
	Termination    string `json:"termination,omitempty"`
	Message        string `json:"message,omitempty"`
}

// EventProvisionFunc provisions a camera to push alarm webhooks back to kspcam.
type EventProvisionFunc func(ctx context.Context, deviceID, callbackHost string, callbackPort int, protocol string) (EventProvisionResult, error)

// Server implements the core Model Context Protocol (MCP) server.
type Server struct {
	cfg               *config.Config
	inv               *config.Inventory
	shinobi           *shinobi.Client
	redbida           *redbida.Service
	registry          *Registry
	events            *eventbus.Bus
	eventStore        *eventstore.Store
	eventProvisioner  EventProvisionFunc
	mqttRelay         MQTTRelayService
	telegramBotStatus TelegramBotStatusProvider
	haDiscoveryStatus HADiscoveryStatusProvider
	healthSummaryFn   func(ctx context.Context) map[string]any
	mu                sync.RWMutex
	sessions          map[string]*Session
}

// NewServer initializes a new MCP server and registers all standard tools.
func NewServer(cfg *config.Config, inv *config.Inventory, shinobiClient *shinobi.Client, redbidaService ...*redbida.Service) *Server {
	if cfg == nil {
		defaultCfg := config.Default()
		cfg = &defaultCfg
	}

	var rSvc *redbida.Service
	if len(redbidaService) > 0 && redbidaService[0] != nil {
		rSvc = redbidaService[0]
	} else if cfg.Redbida.Enabled {
		broker := redbida.NewMQTTBroker(redbida.MQTTOptions{
			Host: cfg.Redbida.BrokerHost, Port: cfg.Redbida.BrokerPort,
			ReadTopic: cfg.Redbida.ReadTopic, ReadAckTopic: cfg.Redbida.ReadAckTopic,
			WriteTopic: cfg.Redbida.WriteTopic, WriteAckTopic: cfg.Redbida.WriteAckTopic,
			Timeout: time.Duration(cfg.Redbida.TimeoutSeconds) * time.Second,
		})
		rSvc = redbida.NewService(broker, redbida.NewCatalog(cfg.Redbida.KeyDir), cfg.Redbida.MaxBatchKeys)
	}

	registry := NewRegistry()
	registerCameraInventoryTools(registry, cfg, inv)
	registerCameraConfigTools(registry, cfg, inv)
	registerPictureTools(registry, cfg, inv)
	registerIVMSTools(registry, cfg, inv)
	registerSmartPSSTools(registry, cfg, inv)
	registerDiscoveryDiagnosisTools(registry, cfg, inv)
	registerShinobiTools(registry, cfg, inv, shinobiClient)
	registerRedbidaTools(registry, cfg, rSvc)
	registerAntiATools(registry, cfg, inv)
	registerTrafficTools(registry, cfg, inv, nil)
	registerFirmwareTools(registry, cfg, inv)

	srv := &Server{
		cfg:      cfg,
		inv:      inv,
		shinobi:  shinobiClient,
		redbida:  rSvc,
		registry: registry,
		sessions: make(map[string]*Session),
	}
	registerAIAndEventTools(registry, cfg, inv, srv)
	registerMQTTTools(registry, srv)
	srv.RegisterW1Tools()
	srv.RegisterW2Tools()
	srv.RegisterW3Tools()
	srv.RegisterW4Tools()
	return srv
}

// SetEventBus binds an active EventBus instance to the MCP server.
func (s *Server) SetEventBus(b *eventbus.Bus) {
	s.mu.Lock()
	s.events = b
	s.mu.Unlock()
}

// EventBus returns the bound EventBus instance (if any).
func (s *Server) EventBus() *eventbus.Bus {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.events
}

// SetEventStore binds a persistent SQLite WAL EventStore to the MCP server.
func (s *Server) SetEventStore(st *eventstore.Store) {
	s.mu.Lock()
	s.eventStore = st
	s.mu.Unlock()
}

// EventStore returns the bound EventStore instance (if any).
func (s *Server) EventStore() *eventstore.Store {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.eventStore
}

// SetTelegramBotStatusProvider binds a read-only Telegram Bot status callback.
func (s *Server) SetTelegramBotStatusProvider(fn TelegramBotStatusProvider) {
	s.mu.Lock()
	s.telegramBotStatus = fn
	s.mu.Unlock()
}

func (s *Server) telegramBotStatusProvider() TelegramBotStatusProvider {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.telegramBotStatus
}

// SetHADiscoveryStatusProvider binds a read-only Home Assistant discovery status callback.
func (s *Server) SetHADiscoveryStatusProvider(fn HADiscoveryStatusProvider) {
	s.mu.Lock()
	s.haDiscoveryStatus = fn
	s.mu.Unlock()
}

func (s *Server) haDiscoveryStatusProvider() HADiscoveryStatusProvider {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.haDiscoveryStatus
}

// SetHealthSummaryProvider binds an optional runtime telemetry supplier for kspcam://health/summary.
func (s *Server) SetHealthSummaryProvider(fn func(ctx context.Context) map[string]any) {
	s.mu.Lock()
	s.healthSummaryFn = fn
	s.mu.Unlock()
}

func (s *Server) healthSummaryProvider() func(ctx context.Context) map[string]any {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.healthSummaryFn
}

// SetEventProvisioner binds the server's tokenized webhook provisioning callback
// used by the kspcam_events_provision MCP tool.
func (s *Server) SetEventProvisioner(fn EventProvisionFunc) {
	s.mu.Lock()
	s.eventProvisioner = fn
	s.mu.Unlock()
}

// EventProvisioner returns the bound webhook provisioning callback (if any).
func (s *Server) EventProvisioner() EventProvisionFunc {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.eventProvisioner
}

// SetMQTTRelay binds the multi-broker MQTT Relay service backend used by the
// 6 kspcam_mqtt_* MCP tools.
func (s *Server) SetMQTTRelay(r MQTTRelayService) {
	s.mu.Lock()
	s.mqttRelay = r
	s.mu.Unlock()
}

// MQTTRelay returns the bound MQTT Relay service backend (if any).
func (s *Server) MQTTRelay() MQTTRelayService {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mqttRelay
}

// Registry returns the underlying Tool Registry.
func (s *Server) Registry() *Registry {
	return s.registry
}

func (s *Server) safeDeviceList() []config.Device {
	if s == nil || s.inv == nil {
		return nil
	}
	return s.inv.List()
}

// isNotificationRequest reports whether req is a JSON-RPC 2.0 notification.
func isNotificationRequest(req JSONRPCRequest) bool {
	if req.ID == nil && strings.HasPrefix(req.Method, "notifications/") {
		return true
	}
	return req.Method == "notifications/initialized" && req.ID == nil
}

// ProcessRequest executes an incoming JSON-RPC 2.0 request and generates the matching response.
// If the message is a notification, isNotification returns true and the response should not be sent.
func (s *Server) ProcessRequest(ctx context.Context, req JSONRPCRequest) (resp JSONRPCResponse, isNotification bool) {
	resp = JSONRPCResponse{
		JSONRPC: JSONRPCVersion,
		ID:      req.ID,
	}

	if req.JSONRPC != "" && req.JSONRPC != JSONRPCVersion {
		resp.Error = NewJSONRPCError(CodeInvalidRequest, fmt.Sprintf("invalid jsonrpc version %q (expected %q)", req.JSONRPC, JSONRPCVersion), nil)
		return resp, false
	}

	if strings.TrimSpace(req.Method) == "" {
		resp.Error = NewJSONRPCError(CodeInvalidRequest, "missing jsonrpc method", nil)
		return resp, false
	}

	// Per MCP 2025-03-26 & JSON-RPC 2.0, all notifications/* without an ID produce no JSON body.
	if isNotificationRequest(req) {
		return resp, true
	}

	switch req.Method {
	case "initialize":
		var params InitializeParams
		if len(req.Params) > 0 {
			if err := json.Unmarshal(req.Params, &params); err != nil {
				resp.Error = NewJSONRPCError(CodeInvalidParams, "failed to parse initialize params: "+err.Error(), nil)
				return resp, false
			}
		}

		negotiated := NegotiateProtocolVersion(params.ProtocolVersion)
		res := InitializeResult{
			ProtocolVersion: negotiated,
			Capabilities: ServerCapabilities{
				Tools: &ToolsCapability{
					ListChanged: false,
				},
				Resources: &ResourcesCapability{
					Subscribe:   false,
					ListChanged: false,
				},
				Prompts: &PromptsCapability{
					ListChanged: false,
				},
			},
			ServerInfo: ServerInfo{
				Name:    "kspcam",
				Version: "2.0.0",
			},
		}
		resp.Result = res
		return resp, false

	case "notifications/initialized":
		// Legacy tolerance if client sent notifications/initialized even with a dummy ID.
		return resp, true

	case "ping":
		resp.Result = map[string]any{}
		return resp, false

	case "tools/list":
		tools := s.registry.List()
		resp.Result = ToolsListResult{
			Tools: tools,
		}
		return resp, false

	case "tools/call":
		if len(req.Params) == 0 {
			resp.Error = NewJSONRPCError(CodeInvalidParams, "tools/call requires params", nil)
			return resp, false
		}
		var params ToolCallParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			resp.Error = NewJSONRPCError(CodeInvalidParams, "failed to parse tools/call params: "+err.Error(), nil)
			return resp, false
		}
		if strings.TrimSpace(params.Name) == "" {
			resp.Error = NewJSONRPCError(CodeInvalidParams, "tools/call requires non-empty tool name", nil)
			return resp, false
		}

		toolResult, err := s.registry.Call(ctx, params.Name, params.Arguments)
		if err != nil {
			if len(toolResult.Content) == 0 {
				toolResult = NewErrorResult(err.Error())
			} else {
				toolResult.IsError = true
			}
		}

		resp.Result = toolResult
		return resp, false

	case "resources/list":
		resp.Result = ResourcesListResult{
			Resources: s.listResources(),
		}
		return resp, false

	case "resources/read":
		if len(req.Params) == 0 {
			resp.Error = NewJSONRPCError(CodeInvalidParams, "resources/read requires params", nil)
			return resp, false
		}
		var params ResourceReadParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			resp.Error = NewJSONRPCError(CodeInvalidParams, "failed to parse resources/read params: "+err.Error(), nil)
			return resp, false
		}
		res, rpcErr := s.readResource(ctx, params.URI)
		if rpcErr != nil {
			resp.Error = rpcErr
			return resp, false
		}
		resp.Result = res
		return resp, false

	case "prompts/list":
		resp.Result = PromptsListResult{
			Prompts: s.listPrompts(),
		}
		return resp, false

	case "prompts/get":
		if len(req.Params) == 0 {
			resp.Error = NewJSONRPCError(CodeInvalidParams, "prompts/get requires params", nil)
			return resp, false
		}
		var params PromptGetParams
		if err := json.Unmarshal(req.Params, &params); err != nil {
			resp.Error = NewJSONRPCError(CodeInvalidParams, "failed to parse prompts/get params: "+err.Error(), nil)
			return resp, false
		}
		res, rpcErr := s.getPrompt(params.Name, params.Arguments)
		if rpcErr != nil {
			resp.Error = rpcErr
			return resp, false
		}
		resp.Result = res
		return resp, false

	default:
		if strings.HasPrefix(req.Method, "notifications/") && req.ID == nil {
			return resp, true
		}
		resp.Error = NewJSONRPCError(CodeMethodNotFound, fmt.Sprintf("method %q not found", req.Method), nil)
		return resp, false
	}
}

// ProcessMessage processes raw byte message and returns serialized JSON response.
func (s *Server) ProcessMessage(ctx context.Context, msg []byte) ([]byte, bool, error) {
	var req JSONRPCRequest
	if err := json.Unmarshal(msg, &req); err != nil {
		errResp := JSONRPCResponse{
			JSONRPC: JSONRPCVersion,
			Error:   NewJSONRPCError(CodeParseError, "parse error: "+err.Error(), nil),
		}
		b, _ := json.Marshal(errResp)
		return b, false, nil
	}

	resp, isNotification := s.ProcessRequest(ctx, req)
	if isNotification {
		return nil, true, nil
	}

	b, err := json.Marshal(resp)
	if err != nil {
		log.Printf("mcp marshal response error: %v", err)
		return nil, false, err
	}

	return b, false, nil
}

// HTTPHandler returns the HTTP handler for /mcp and /mcp/messages.
func (s *Server) HTTPHandler() http.Handler {
	return NewHTTPHandler(s, s.cfg.MCP)
}
