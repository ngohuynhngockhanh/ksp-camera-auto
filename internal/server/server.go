// Package server hosts the web UI and its HTTP API. It provides session-cookie
// login (single admin account from config) and serves the embedded static UI.
package server

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/camera"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventbus"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/ipprotect"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mcp"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/mqttrelay"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/redbida"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/scheduler"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/shinobi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/traffic"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/web"
)

const sessionCookie = "kspcam_session"

// Server is the HTTP server and its dependencies.
type Server struct {
	cfg                       config.Config
	inv                       *config.Inventory
	shinobi                   *shinobi.Client
	mcp                       *mcp.Server
	mux                       *http.ServeMux
	static                    fs.FS
	session                   *sessionStore
	limiter                   *loginLimiter
	snaps                     *snapCache
	dlKey                     []byte // HMAC key for short-lived tokenized playback/download links (QR)
	nvrWatch                  *nvrWatchdog
	antiA                     *antiAGuardian
	redbida                   *redbida.Service
	traffic                   *traffic.Manager
	events                    *eventbus.Bus
	eventStore                *eventstore.Store
	mqttRelay                 *mqttrelay.Manager
	startedAt                 time.Time
	version                   string
	telegramTestAPIBase       string
	uploadsDir                string
	uploadsStop               chan struct{}
	bridge                    *nvrBridge
	bridgeStream              *bridgeStreamHub
	bridgeChannelProbeTimeout time.Duration
	scheduler                 *scheduler.Scheduler
	liveHub                   *livehub.Hub
	proxyState                *serverProxyState
	gzCache                   ipprotect.GzipCache
}

// New builds a Server with routes registered.
func New(cfg config.Config, inv *config.Inventory) (*Server, error) {
	static, err := web.Static()
	if err != nil {
		return nil, err
	}
	s := &Server{
		cfg:        cfg,
		inv:        inv,
		mux:        http.NewServeMux(),
		static:     static,
		session:    newSessionStore(12 * time.Hour),
		limiter:    newLoginLimiter(cfg.Server.LoginMaxAttempts, time.Duration(cfg.Server.LoginLockoutMinutes)*time.Minute),
		snaps:      newSnapCache(),
		dlKey:      make([]byte, 32),
		startedAt:  time.Now(),
		version:    resolveServerBuildVersion(""),
		proxyState: newServerProxyState(cfg.Proxy.ToProxyConfig(), cfg.ConfigPath),
	}
	if cfg.ConfigPath != "" {
		proxy.SetGlobal(s.proxyConfig())
	}
	if cfg.Shinobi.APIURL != "" && cfg.Shinobi.APIKey != "" {
		s.shinobi = shinobi.NewClient(cfg.Shinobi.APIURL, cfg.Shinobi.APIKey, cfg.Shinobi.GroupKey)
	}
	if cfg.Redbida.Enabled {
		broker := redbida.NewMQTTBroker(redbida.MQTTOptions{
			Host: cfg.Redbida.BrokerHost, Port: cfg.Redbida.BrokerPort,
			ReadTopic: cfg.Redbida.ReadTopic, ReadAckTopic: cfg.Redbida.ReadAckTopic,
			WriteTopic: cfg.Redbida.WriteTopic, WriteAckTopic: cfg.Redbida.WriteAckTopic,
			Timeout: time.Duration(cfg.Redbida.TimeoutSeconds) * time.Second,
		})
		s.redbida = redbida.NewService(broker, redbida.NewCatalog(cfg.Redbida.KeyDir), cfg.Redbida.MaxBatchKeys)
	}
	s.mcp = mcp.NewServer(&cfg, inv, s.shinobi, s.redbida)
	if _, err := rand.Read(s.dlKey); err != nil {
		return nil, fmt.Errorf("gen download key: %w", err)
	}
	// A Dahua/KBVision device configured on 37777 that only answers on 8888:
	// hard-set the discovered port so every later dial (snapshot, playback,
	// .dav download) goes straight there instead of re-failing 37777 first.
	camera.OnDahuaPortFallback = func(id string, port int) {
		d, ok := inv.Get(id)
		if !ok || d.Port == port {
			return
		}
		log.Printf("dahua %s (%s): config port %d unreachable, answers on %d — saving", id, d.Host, d.Port, port)
		d.Port = port
		if err := inv.Upsert(d); err != nil {
			log.Printf("dahua %s: save fallback port: %v", id, err)
		} else if s.events != nil {
			s.events.SyncInventory()
		}
	}
	s.traffic = traffic.NewManager(inv)
	if cfg.EventStore.Enabled || strings.TrimSpace(cfg.EventStore.DBPath) != "" {
		dbPath := strings.TrimSpace(cfg.EventStore.DBPath)
		if dbPath == "" {
			if strings.TrimSpace(cfg.ConfigPath) != "" {
				dbPath = config.DefaultEventDBPath(cfg.ConfigPath)
			} else {
				dbPath = ":memory:"
			}
		}
		st, stErr := eventstore.Open(dbPath, eventstore.Options{
			RetentionDays: cfg.EventStore.RetentionDays,
			MaxEvents:     cfg.EventStore.MaxEvents,
			MaxAuditRows:  cfg.EventStore.MaxAuditRows,
		})
		if stErr != nil {
			log.Printf("eventstore: open %s failed (continuing without SQLite persistence): %v", dbPath, stErr)
		} else {
			s.eventStore = st
		}
	}
	eventbus.RegisterAllVendorCollectors()
	s.events = eventbus.New(cfg.Events, inv)
	s.events.SetOnConfigSave(s.saveEventsConfigToDisk)
	s.events.SetSnapshotFetcher(s.fetchEventSnapshot)
	if s.eventStore != nil {
		s.events.SetStoreHook(s.persistBusEvent)
	}
	if s.redbida != nil || s.shinobi != nil {
		s.events.AddHook(s.handleInternalBridgeEventHook)
	}
	// Multi-broker MQTT Relay Manager inherits normalized BoxID dynamically via
	// SetConfig(..., s.events.GetConfig()) so runtime events.box_id edits propagate.
	s.mqttRelay = mqttrelay.New(mqttrelay.Options{
		Version:           s.version,
		DeviceLookup:      s.inv.Get,
		DeviceList:        s.inv.List,
		TelemetryProvider: s.mqttTelemetrySnapshot,
		CommandHandler:    s.handleMQTTCommand,
		ProxyDialer:       s.mqttProxyDialer,
	})
	s.mqttRelay.SetConfig(cfg.MQTT, s.events.GetConfig())
	s.mqttRelay.Start()
	s.events.SetMQTTRelay(s.mqttRelay)
	s.events.Start(context.Background())
	s.mcp.SetEventBus(s.events)
	s.mcp.SetEventProvisioner(s.provisionCameraWebhookMCP)
	s.mcp.SetMQTTRelay(s.newMCPMQTTRelayAdapter())
	antiACfgPath := cfg.ConfigPath
	if antiACfgPath == "" {
		antiACfgPath = "config.yaml"
	}
	s.antiA = newAntiAGuardian(s, inv, antiACfgPath, cfg.AntiA)
	s.antiA.start(context.Background())
	uploadsDir := config.DefaultUploadsDir(cfg.ConfigPath)
	if err := os.MkdirAll(uploadsDir, 0755); err != nil {
		uploadsDir = "uploads"
		_ = os.MkdirAll(uploadsDir, 0755)
	}
	s.uploadsDir = uploadsDir
	s.uploadsStop = make(chan struct{})
	s.startUploadsCleaner(24 * time.Hour)
	s.bridge = newNVRBridge(s)
	s.bridgeStream = newBridgeStreamHub(s, cfg.Bridge.MaxLiveStreams)
	s.liveHub = livehub.New(
		s.newLiveSourceFactory(),
		livehub.Config{
			MaxStreams:    cfg.LiveHub.MaxStreams,
			MaxSubStreams: cfg.LiveHub.MaxSubStreams,
		},
	)
	if cfg.Scheduler.Enabled {
		sFile := cfg.Scheduler.SchedulesFile
		if sFile == "" {
			sFile = "schedules.json"
		}
		if !filepath.IsAbs(sFile) && sFile == "schedules.json" && cfg.CamerasFile != "" {
			if camDir := filepath.Dir(cfg.CamerasFile); camDir != "" && camDir != "." {
				sFile = filepath.Join(camDir, sFile)
			}
		}
		sched, err := scheduler.NewScheduler(sFile, inv)
		if err != nil {
			log.Printf("scheduler: init failed: %v", err)
		} else {
			s.scheduler = sched
			s.scheduler.Start()
		}
	}
	s.routes()
	s.nvrWatch = newNVRWatchdog(s)
	return s, nil
}

// Close stops background workers owned by the server.
func (s *Server) Close() {
	if s.nvrWatch != nil {
		s.nvrWatch.stop()
	}
	if s.antiA != nil {
		s.antiA.stop()
	}
	s.CleanupW1State()
	s.stopW2Workers()
	s.cleanupW3State()
	if s.events != nil {
		s.events.Close()
	}
	if s.eventStore != nil {
		_ = s.eventStore.Close()
	}
	if s.mqttRelay != nil {
		s.mqttRelay.Close()
	}
	if s.uploadsStop != nil {
		close(s.uploadsStop)
	}
	if s.bridge != nil {
		s.bridge.Close()
	}
	if s.bridgeStream != nil {
		s.bridgeStream.Close()
	}
	if s.scheduler != nil {
		s.scheduler.Stop()
	}
	if s.liveHub != nil {
		s.liveHub.Close()
	}
}

// EventStore returns the persistent SQLite WAL store (events FTS5, audit_logs,
// emap, barrier_plates, heatmap_hourly), or nil when disabled.
func (s *Server) EventStore() *eventstore.Store {
	if s == nil {
		return nil
	}
	return s.eventStore
}

func (s *Server) persistBusEvent(ev eventbus.Event) {
	if s == nil || s.eventStore == nil {
		return
	}
	canon := eventbus.NormalizeEventType(ev.EventType)
	ts := ev.ReceivedAt
	if ev.Timestamp != "" {
		if parsed, err := time.Parse(time.RFC3339, ev.Timestamp); err == nil {
			ts = parsed
		}
	}
	if ts.IsZero() {
		ts = time.Now().UTC()
	}
	ts = ts.UTC()

	rec := eventstore.StoredEvent{
		ID:           ev.ID,
		BoxID:        ev.BoxID,
		DeviceID:     ev.DeviceID,
		DeviceName:   ev.DeviceName,
		Vendor:       ev.Vendor,
		Host:         ev.Host,
		Channel:      ev.Channel,
		EventType:    canon,
		SubType:      ev.SubType,
		State:        ev.State,
		Source:       ev.Source,
		Summary:      ev.Summary,
		Plate:        eventMetaString(ev.Metadata, "plate", "plate_norm", "plate_raw", "license_plate"),
		TrackID:      eventMetaString(ev.Metadata, "track_id", "trackId"),
		Confidence:   eventMetaFloat(ev.Metadata, "confidence", "fire_conf", "score"),
		Direction:    eventMetaString(ev.Metadata, "direction"),
		HasSnapshot:  ev.HasSnapshot,
		SnapshotPath: ev.SnapshotURL,
		Metadata:     ev.Metadata,
		TSUnix:       ts.Unix(),
		TSISO:        ts.Format(time.RFC3339),
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.eventStore.InsertEvent(ctx, rec)

	if canon == eventbus.EventHeatmapSnapshot {
		if grid, ok := eventMetaHeatmapGrid(ev.Metadata); ok && ev.DeviceID != "" {
			_ = s.eventStore.UpsertHeatmapBucket(ctx, ev.DeviceID, ev.Channel, ts.Unix(), grid, true)
		}
	}
}

func eventMetaString(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k].(string); ok && strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func eventMetaFloat(m map[string]any, keys ...string) float64 {
	for _, k := range keys {
		switch v := m[k].(type) {
		case float64:
			return v
		case float32:
			return float64(v)
		case int:
			return float64(v)
		case int64:
			return float64(v)
		}
	}
	return 0
}

func eventMetaHeatmapGrid(m map[string]any) ([]int, bool) {
	if len(m) == 0 {
		return nil, false
	}
	raw, ok := m["grid_16x9"]
	if !ok || raw == nil {
		return nil, false
	}
	switch arr := raw.(type) {
	case []int:
		if len(arr) != eventstore.HeatmapCells {
			return nil, false
		}
		out := make([]int, eventstore.HeatmapCells)
		copy(out, arr)
		return out, true
	case []float64:
		if len(arr) != eventstore.HeatmapCells {
			return nil, false
		}
		out := make([]int, eventstore.HeatmapCells)
		for i, v := range arr {
			out[i] = int(v)
		}
		return out, true
	case []any:
		if len(arr) != eventstore.HeatmapCells {
			return nil, false
		}
		out := make([]int, eventstore.HeatmapCells)
		for i, elem := range arr {
			switch v := elem.(type) {
			case float64:
				out[i] = int(v)
			case int:
				out[i] = v
			case int64:
				out[i] = int(v)
			default:
				return nil, false
			}
		}
		return out, true
	default:
		return nil, false
	}
}

// Handler returns the root HTTP handler, attaching iNut JSC IP-protection
// headers/guards and this Server's active outbound proxy configuration.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if ipprotect.Intercept(w, r) {
			return
		}
		ctx := proxy.WithConfig(r.Context(), s.proxyConfig())
		s.mux.ServeHTTP(w, r.WithContext(ctx))
	})
}

func (s *Server) routes() {
	// Public endpoints.
	s.mux.HandleFunc("/login", s.handleLogin)
	s.mux.HandleFunc("/logout", s.handleLogout)
	s.mux.HandleFunc("/manifest.webmanifest", s.handlePublicStaticAsset("manifest.webmanifest", "application/manifest+json"))
	s.mux.HandleFunc("/sw.js", s.handlePublicStaticAsset("sw.js", "application/javascript; charset=utf-8"))
	s.mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok"))
	})
	s.mux.HandleFunc("/api/system/metrics", s.handleSystemMetrics)

	// MCP (Model Context Protocol) Server endpoints.
	s.registerRescueMCPTools()
	mcpHandler := s.mcp.HTTPHandler()
	s.mux.Handle("/mcp", mcpHandler)
	s.mux.Handle("/mcp/", mcpHandler)
	s.mux.Handle("/mcp/messages", mcpHandler)

	// Internal Loopback / X-Kspcam-Key NVR & Cam-SD Playback/Live Bridge (:2028 <-> :8080 / :2023).
	s.mux.HandleFunc("/api/v1/bridge/status", s.handleBridgeStatus)
	s.mux.HandleFunc("/api/v1/bridge/recordings", s.handleBridgeRecordings)
	s.mux.HandleFunc("/api/v1/bridge/clip.mp4", s.handleBridgeClipMP4)
	s.mux.HandleFunc("/api/v1/bridge/hls/playlist.m3u8", s.handleBridgeHLSPlaylist)
	s.mux.HandleFunc("/api/v1/bridge/hls/init.mp4", s.handleBridgeHLSInit)
	s.mux.HandleFunc("/api/v1/bridge/hls/seg.m4s", s.handleBridgeHLSSegment)
	s.mux.HandleFunc("/api/v1/bridge/hls/status", s.handleBridgeHLSStatus)
	s.mux.HandleFunc("/api/v1/bridge/hls/", s.handleBridgeHLSRelative)
	s.mux.HandleFunc("/api/v1/bridge/export-progress", s.handleBridgeExportProgress)
	s.mux.HandleFunc("/api/v1/bridge/flush-cache", s.handleBridgeFlushCache)
	s.mux.HandleFunc("/api/v1/bridge/stream", s.handleBridgeStream)
	s.mux.HandleFunc("/api/v1/bridge/channels", s.handleBridgeChannels)

	// Authenticated JSON API. api() gates on the session and caps the request
	// body (DoS guard on constrained boxes).
	api := func(h http.HandlerFunc) http.Handler {
		return s.requireAuth(limitBody(8<<20, h))
	}
	s.mux.Handle("/api/cameras", api(s.handleCameras))
	s.mux.Handle("/api/cameras/delete", api(s.handleCamerasDelete))
	s.mux.Handle("/api/cameras/delete-bulk", api(s.handleCamerasDeleteBulk))
	s.mux.Handle("/api/probe", api(s.handleProbe))
	s.mux.Handle("/api/fps-capability", api(s.handleFPSCapability))
	s.mux.Handle("/api/apply", api(s.handleApply))
	s.mux.Handle("/api/scan", api(s.handleScan))
	s.mux.Handle("/api/import", api(s.handleImport))
	s.mux.Handle("/api/password", api(s.handlePassword))
	s.mux.Handle("/api/password/backup", api(s.handlePasswordBackup))
	s.mux.Handle("/api/password/restore", api(s.handlePasswordRestore))
	s.mux.Handle("/api/snapshot", api(s.handleSnapshot))
	s.mux.Handle("/api/live", api(s.handleLive))
	s.mux.Handle("/api/live/ws", s.requireAuth(http.HandlerFunc(s.handleLiveWS)))
	s.mux.Handle("/api/nvr/scan", api(s.handleNVRScan))
	s.mux.Handle("/api/nvr/link", api(s.handleNVRLink))
	s.mux.Handle("/api/nvr/channels", api(s.handleNVRChannels))
	s.mux.Handle("/api/nvr/health", api(s.handleNVRHealth))
	s.mux.Handle("/api/nvr/health/check", api(s.handleNVRHealthCheck))
	s.mux.Handle("/api/nvr/watchdog", api(s.handleNVRWatchdog))
	s.mux.Handle("/api/channel-names", api(s.handleChannelNames))
	s.mux.Handle("/api/channel-info", api(s.handleChannelInfo))
	s.mux.Handle("/api/channel-name", api(s.handleChannelName))
	s.mux.Handle("/api/osd", api(s.handleOSD))
	s.mux.Handle("/api/picture", api(s.handlePicture))
	s.mux.Handle("/api/network", api(s.handleNetwork))
	s.mux.Handle("/api/wifi", api(s.handleWiFi))
	s.mux.Handle("/api/wifi-scan", api(s.handleWiFiScan))
	s.mux.Handle("/api/scan/try-password", api(s.handleTryPassword))
	s.mux.Handle("/api/ptz", api(s.handlePTZ))
	s.mux.Handle("/api/reboot", api(s.handleReboot))
	s.mux.Handle("/api/storage", api(s.handleStorage))
	s.mux.Handle("/api/autoreboot", api(s.handleAutoReboot))
	s.mux.Handle("/api/device-time", api(s.handleDeviceTime))
	s.mux.Handle("/api/config", api(s.handleConfig))
	s.mux.Handle("/api/settings/proxy", api(s.handleProxySettings))
	s.mux.Handle("/api/proxy/test", api(s.handleProxyTest))
	s.mux.Handle("/api/recordings", api(s.handleRecordings))
	s.mux.Handle("/api/playback-token", api(s.handlePlaybackToken))
	s.mux.Handle("/api/export-progress", api(s.handleExportProgress))
	s.mux.Handle("/api/shinobi/status", api(s.handleShinobiStatus))
	s.mux.Handle("/api/shinobi/monitors", api(s.handleShinobiMonitors))
	s.mux.Handle("/api/shinobi/sync-to-shinobi", api(s.handleShinobiSyncToShinobi))
	s.mux.Handle("/api/shinobi/sync-from-shinobi", api(s.handleShinobiSyncFromShinobi))
	s.mux.Handle("/api/shinobi/videos", api(s.handleShinobiVideos))
	s.mux.Handle("/api/rescue/status", api(s.handleBoxRescueStatus))
	s.mux.Handle("/api/rescue/activate", api(s.handleBoxRescueActivate))
	s.mux.Handle("/api/rescue/deactivate", api(s.handleBoxRescueDeactivate))
	s.mux.Handle("/api/anti-a", api(s.handleAntiA))
	s.mux.Handle("/api/anti-a/trigger", api(s.handleAntiATrigger))
	s.mux.Handle("/api/firmware/inspect", s.requireAuth(limitBody(36<<20, http.HandlerFunc(s.handleFirmwareInspect))))
	s.mux.Handle("/api/firmware/preflight", api(s.handleFirmwarePreflight))
	s.mux.Handle("/api/firmware/apply", api(s.handleFirmwareApply))
	s.mux.Handle("/api/network/traffic/interfaces", api(s.handleTrafficInterfaces))
	s.mux.Handle("/api/network/traffic/snapshot", api(s.handleTrafficSnapshot))
	s.mux.Handle("/api/network/traffic/stream", api(s.handleTrafficStream))
	s.mux.Handle("/api/ai/capabilities", api(s.handleAICapabilities))
	s.mux.Handle("/api/ai/setting", api(s.handleAISetting))
	s.mux.Handle("/api/ai/linkage", api(s.handleAILinkage))
	s.mux.Handle("/api/ai/event-push", api(s.handleAIEventPush))
	s.mux.Handle("/api/raysharp/raw", api(s.handleRaysharpRaw))
	s.mux.Handle("/api/events/status", api(s.handleEventsStatus))
	s.mux.Handle("/api/events/config", api(s.handleEventsConfig))
	s.mux.Handle("/api/events/list", api(s.handleEventsList))
	s.mux.Handle("/api/events/stream", api(s.handleEventsStream))
	s.mux.Handle("/api/events/snapshot", api(s.handleEventsSnapshot))
	s.mux.Handle("/api/events/poll", api(s.handleEventsPollNow))
	s.mux.Handle("/api/events/provision", api(s.handleEventsProvision))
	s.mux.Handle("/api/events/test-sink", api(s.handleEventsTestSink))
	s.mux.Handle("/api/mqtt/profiles", api(s.handleMQTTProfiles))
	s.mux.Handle("/api/mqtt/config", api(s.handleMQTTConfig))
	s.mux.Handle("/api/mqtt/test", api(s.handleMQTTTest))
	s.mux.Handle("/api/mqtt/preview", api(s.handleMQTTPreview))
	s.mux.Handle("/api/mqtt/recent", api(s.handleMQTTRecent))
	s.mux.Handle("/api/mqtt/profiles/reconnect", api(s.handleMQTTProfileReconnect))
	s.mux.Handle("/api/mqtt/profiles/flush-spool", api(s.handleMQTTProfileFlushSpool))
	s.mux.Handle("/api/events/ingest", limitBody(maxEventsIngestBodyBytes, http.HandlerFunc(s.handleEventsIngest)))
	s.mux.Handle("/api/events/webhook/raysharp", limitBody(8<<20, http.HandlerFunc(s.handleRaysharpWebhook)))
	s.mux.Handle("/api/events/webhook/hikvision", limitBody(8<<20, http.HandlerFunc(s.handleHikvisionWebhook)))
	s.mux.Handle("/api/events/webhook/uniview", limitBody(8<<20, http.HandlerFunc(s.handleUniviewWebhook)))
	s.mux.Handle("/api/events/webhook/onvif", limitBody(8<<20, http.HandlerFunc(s.handleONVIFWebhook)))
	s.mux.Handle("/api/scheduler/jobs", api(s.handleSchedulerJobs))
	s.mux.Handle("/api/scheduler/jobs/update", api(s.handleSchedulerJobUpdate))
	s.mux.Handle("/api/scheduler/jobs/delete", api(s.handleSchedulerJobDelete))
	s.mux.Handle("/api/scheduler/jobs/toggle", api(s.handleSchedulerJobToggle))
	s.mux.Handle("/api/scheduler/jobs/run", api(s.handleSchedulerJobRun))
	s.mux.Handle("/api/scheduler/history", api(s.handleSchedulerHistory))
	s.registerIVMSABRoutes(s.mux)
	s.registerIVMSDRoutes(s.mux)
	s.registerSmartPSSRoutes(s.mux)
	s.mux.HandleFunc("/logo.png", s.handleLogoFile)
	s.mux.Handle("/api/upload-logo", api(s.handleUploadLogo))
	s.mux.HandleFunc("/uploads/", s.handleUploads)
	if s.redbida != nil {
		s.mux.Handle("/api/redbida/catalog", api(s.handleRedbidaCatalog))
		s.mux.Handle("/api/redbida/refresh", api(s.handleRedbidaRefresh))
		s.mux.Handle("/api/redbida/apply", api(s.handleRedbidaApply))
		s.mux.Handle("/api/redbida/upload-logo", api(s.handleUploadLogo))
		s.mux.Handle("/api/redbida/time-status", api(s.handleRedbidaTimeStatus))
	}
	// /api/playback accepts EITHER a session OR a valid signed token (so a phone
	// scanning the QR download link, with no session cookie, can still fetch it).
	s.mux.Handle("/api/playback", limitBody(8<<20, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.authed(r) || s.validPlaybackToken(r) {
			s.handlePlayback(w, r)
			return
		}
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})))

	// Wave 1–2 integrated API route modules (W1 EventStore/Audit/Kiosk/Telegram/HA,
	// W2 Per-NIC Scan/IP-Recovery/CSV/PTZ-Patrol/Backup/OTA, W3 Talk/VMS-Uplink,
	// W4 Forensic/E-Map/Topology/Analytics/Barrier).
	s.registerW1Routes(s.mux)
	s.BindW1MCPProviders()
	s.registerW2Routes(s.mux)
	s.registerW3Routes(s.mux)
	s.registerW4Routes(s.mux)

	// Authenticated app + static assets.
	fileServer := staticAssetMiddleware(s.static, http.FileServer(http.FS(s.static)))
	s.mux.Handle("/", s.requireAuth(fileServer))
}

func (s *Server) handlePublicStaticAsset(assetPath, contentType string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		raw, err := fs.ReadFile(s.static, assetPath)
		if err != nil {
			http.NotFound(w, r)
			return
		}
		if contentType != "" {
			w.Header().Set("Content-Type", contentType)
		}
		if assetPath == "sw.js" {
			w.Header().Set("Service-Worker-Allowed", "/")
		}
		w.Header().Set("Cache-Control", "no-cache")
		w.WriteHeader(http.StatusOK)
		if r.Method != http.MethodHead {
			_, _ = w.Write(raw)
		}
	}
}

// requireAuth gates a handler behind a valid session, redirecting to the login
// page otherwise. The login page itself is served publicly from /login.
func (s *Server) requireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		role := s.sessionRole(r)
		if role == "" {
			// Serve the login page for HTML navigations; 401 for API calls.
			if wantsHTML(r) {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
				return
			}
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		// A viewer may only reach the review/download API surface; the HTML app
		// still loads (its JS then hides admin views).
		if role == "viewer" && strings.HasPrefix(r.URL.Path, "/api/") && !viewerAllowed(r.URL.Path, r.Method) {
			http.Error(w, "chỉ tài khoản xem lại — không có quyền này", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// viewerAllowed is the read-only account's API allowlist (the "Xem lại" review
// + download surface). Everything else behind requireAuth is admin-only.
func viewerAllowed(path, method string) bool {
	switch path {
	case "/api/config", "/api/cameras", "/api/recordings", "/api/live", "/api/live/ws", "/api/snapshot", "/api/nvr/channels", "/api/export-progress":
		return method == http.MethodGet
	case "/api/network/traffic/interfaces", "/api/network/traffic/snapshot", "/api/network/traffic/stream":
		return method == http.MethodGet
	case "/api/redbida/catalog", "/api/redbida/time-status":
		return method == http.MethodGet
	case "/api/events/status", "/api/events/list", "/api/events/stream", "/api/events/snapshot", "/api/events/search":
		return method == http.MethodGet
	case "/api/kiosk/config", "/api/emap/floors", "/api/emap/pins", "/api/emap/journey", "/api/topology",
		"/api/reports/summary", "/api/reports/heatmap", "/api/reports/export", "/api/barrier/plates":
		return method == http.MethodGet
	case "/api/mqtt/profiles":
		return method == http.MethodGet
	case "/api/record-schedule", "/api/audio", "/api/osd-config", "/api/privacy-mask", "/api/motion",
		"/api/exceptions", "/api/ezviz-cloud", "/api/cloud-p2p", "/api/network-advanced", "/api/security", "/api/capabilities",
		"/api/storage/smart", "/api/system/telemetry", "/api/nvr/channels/live", "/api/ptz/presets":
		return method == http.MethodGet
	case "/api/playback-token":
		return true
	}
	if strings.HasPrefix(path, "/api/emap/floors/") && method == http.MethodGet {
		return true
	}
	return false
}

// staticAssetMiddleware adds deterministic ETags (with 304 Not Modified),
// Cache-Control revalidation, and gzip compression for embedded text assets.
func staticAssetMiddleware(staticFS fs.FS, next http.Handler) http.Handler {
	bootHash := computeStaticHash(staticFS)
	var gzCache ipprotect.GzipCache
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			next.ServeHTTP(w, r)
			return
		}
		clean := path.Clean("/" + r.URL.Path)
		fsPath := strings.TrimPrefix(clean, "/")
		if fsPath == "" {
			fsPath = "index.html"
		}
		if st, err := fs.Stat(staticFS, fsPath); err == nil {
			targetPath := fsPath
			if st.IsDir() {
				idxPath := path.Join(fsPath, "index.html")
				if _, idxErr := fs.Stat(staticFS, idxPath); idxErr != nil {
					next.ServeHTTP(w, r)
					return
				}
				targetPath = idxPath
			}
			etag := fmt.Sprintf("W/\"%s-%s\"", bootHash, clean)
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", "public, max-age=0, must-revalidate")
			w.Header().Set("Vary", "Accept-Encoding")
			if ifNoneMatchMatches(r.Header.Get("If-None-Match"), etag) {
				w.WriteHeader(http.StatusNotModified)
				return
			}
			if r.Method == http.MethodGet && r.Header.Get("Range") == "" &&
				isCompressibleStaticExt(targetPath) && ipprotect.AcceptsGzip(r.Header.Get("Accept-Encoding")) {
				if raw, readErr := fs.ReadFile(staticFS, targetPath); readErr == nil {
					if ct := mime.TypeByExtension(path.Ext(targetPath)); ct != "" {
						w.Header().Set("Content-Type", ct)
					}
					if gz := gzCache.Compress(targetPath, raw); len(gz) > 0 {
						w.Header().Set("Content-Encoding", "gzip")
						w.WriteHeader(http.StatusOK)
						_, _ = w.Write(gz)
						return
					}
				}
				gw := &gzipStaticWriter{ResponseWriter: w}
				defer gw.Close()
				next.ServeHTTP(gw, r)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func computeStaticHash(staticFS fs.FS) string {
	h := sha256.New()
	var files []string
	_ = fs.WalkDir(staticFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		files = append(files, p)
		return nil
	})
	sort.Strings(files)
	for _, p := range files {
		_, _ = io.WriteString(h, p)
		_, _ = io.WriteString(h, "\x00")
		if f, err := staticFS.Open(p); err == nil {
			_, _ = io.Copy(h, f)
			_ = f.Close()
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

func ifNoneMatchMatches(headerVal, etag string) bool {
	if headerVal == "" {
		return false
	}
	for _, part := range strings.Split(headerVal, ",") {
		p := strings.TrimSpace(part)
		if p == "*" || p == etag || strings.TrimPrefix(p, "W/") == strings.TrimPrefix(etag, "W/") {
			return true
		}
	}
	return false
}

func isCompressibleStaticExt(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".html", ".css", ".js", ".mjs", ".json", ".svg":
		return true
	default:
		return false
	}
}

func acceptsGzip(acceptEncoding string) bool {
	for _, part := range strings.Split(acceptEncoding, ",") {
		enc := strings.TrimSpace(strings.SplitN(part, ";", 2)[0])
		if strings.EqualFold(enc, "gzip") {
			return true
		}
	}
	return false
}

type gzipStaticWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
	useGzip     bool
}

func (g *gzipStaticWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	if code == http.StatusOK && g.ResponseWriter.Header().Get("Content-Encoding") == "" {
		g.useGzip = true
		g.ResponseWriter.Header().Del("Content-Length")
		g.ResponseWriter.Header().Set("Content-Encoding", "gzip")
		g.gz = gzip.NewWriter(g.ResponseWriter)
	}
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipStaticWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	if g.useGzip && g.gz != nil {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipStaticWriter) Close() {
	if g.gz != nil {
		_ = g.gz.Close()
	}
}

// limitBody caps the request body size to guard constrained boxes against
// memory-exhaustion via oversized JSON payloads.
func limitBody(n int64, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, n)
		next.ServeHTTP(w, r)
	})
}

// loginLimiter throttles failed logins per client IP to blunt online brute
// force against an internet-exposed login. maxAttempts/lockout are set from
// config.Server.LoginMaxAttempts/LoginLockoutMinutes (see newLoginLimiter).
type loginLimiter struct {
	mu          sync.Mutex
	fail        map[string]*attempt
	maxAttempts int
	lockout     time.Duration
}
type attempt struct {
	count int
	until time.Time
}

// newLoginLimiter builds a limiter with the given threshold/lockout window.
// maxAttempts <= 0 falls back to 5, lockout <= 0 falls back to 30 minutes —
// config.Default() already sets both, so this only guards a caller that
// builds a loginLimiter directly with a zero-value config.
func newLoginLimiter(maxAttempts int, lockout time.Duration) *loginLimiter {
	if maxAttempts <= 0 {
		maxAttempts = 5
	}
	if lockout <= 0 {
		lockout = 30 * time.Minute
	}
	return &loginLimiter{fail: map[string]*attempt{}, maxAttempts: maxAttempts, lockout: lockout}
}

// blocked reports whether ip is currently locked out. Also opportunistically
// prunes ip's entry once its lockout has fully expired, so the map doesn't
// grow forever from IPs that failed once and never came back.
func (l *loginLimiter) blocked(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.fail[ip]
	if a == nil {
		return false
	}
	if time.Now().After(a.until) {
		delete(l.fail, ip)
		return false
	}
	return a.count >= l.maxAttempts
}

func (l *loginLimiter) fail1(ip string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.fail[ip]
	if a == nil {
		a = &attempt{}
		l.fail[ip] = a
	}
	a.count++
	a.until = time.Now().Add(l.lockout)
}

func (l *loginLimiter) reset(ip string) {
	l.mu.Lock()
	delete(l.fail, ip)
	l.mu.Unlock()
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// isHTTPS reports whether the request reached us over TLS (directly or via a
// trusted reverse proxy) so the session cookie can be marked Secure.
func isHTTPS(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// wantsHTML reports whether the request looks like a browser navigation (so we
// can redirect to the login page) rather than an API/fetch call (which gets 401).
func wantsHTML(r *http.Request) bool {
	accept := r.Header.Get("Accept")
	return accept == "" || strings.Contains(accept, "text/html")
}

func (s *Server) authed(r *http.Request) bool { return s.sessionRole(r) != "" }

// sessionRole returns the request's session role ("admin"/"viewer") or "".
func (s *Server) sessionRole(r *http.Request) string {
	if c, err := r.Cookie(sessionCookie); err == nil {
		if role := s.session.role(c.Value); role != "" {
			return role
		}
	}
	// Trusted local Yamux reverse-proxy from inut-bida-agent on loopback.
	// Strictly requires loopback Host + well-formed HMAC/SSO metadata + fresh ts
	// so external requests forwarded by FRPC HTTP vhost cannot forge staff SSO.
	if isValidStaffProxyRequest(r) {
		role := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Inut-SSO-Role")))
		if role == "viewer" {
			return "viewer"
		}
		return "admin"
	}
	if u, p, ok := r.BasicAuth(); ok {
		if role, valid := s.checkCreds(u, p); valid {
			return role
		}
	}
	return ""
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		// Already logged in? go to app.
		if s.authed(r) {
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		s.serveStatic(w, r, "login.html")
	case http.MethodPost:
		ip := loginRateLimitIP(r)
		if s.limiter.blocked(ip) {
			http.Redirect(w, r, "/login?err=locked", http.StatusSeeOther)
			return
		}
		if err := r.ParseForm(); err != nil {
			http.Error(w, "bad form", http.StatusBadRequest)
			return
		}
		user := r.PostFormValue("username")
		pass := r.PostFormValue("password")
		if role, ok := s.checkCreds(user, pass); ok {
			s.limiter.reset(ip)
			token := s.session.create(role)
			http.SetCookie(w, &http.Cookie{
				Name:     sessionCookie,
				Value:    token,
				Path:     "/",
				HttpOnly: true,
				Secure:   isHTTPS(r),
				SameSite: http.SameSiteLaxMode,
			})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		s.limiter.fail1(ip)
		http.Redirect(w, r, "/login?err=1", http.StatusSeeOther)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(sessionCookie); err == nil {
		s.session.destroy(c.Value)
	}
	http.SetCookie(w, &http.Cookie{Name: sessionCookie, Value: "", Path: "/", MaxAge: -1})
	http.Redirect(w, r, "/login", http.StatusSeeOther)
}

// checkCreds validates the login. The username is compared in constant time;
// the password is checked against a bcrypt hash when server.password_hash is
// set, else against the plaintext server.password (constant time).
func (s *Server) checkCreds(user, pass string) (role string, ok bool) {
	// Admin: full access.
	if subtle.ConstantTimeCompare([]byte(user), []byte(s.cfg.Server.Username)) == 1 {
		if h := s.cfg.Server.PasswordHash; h != "" {
			if bcrypt.CompareHashAndPassword([]byte(h), []byte(pass)) == nil {
				return "admin", true
			}
		} else if subtle.ConstantTimeCompare([]byte(pass), []byte(s.cfg.Server.Password)) == 1 {
			return "admin", true
		}
	}
	// Viewer: review + download only. Defaults to viewer/inut12345 when unset so
	// the read-only account works out of the box.
	vu, vp := s.cfg.Server.ViewerUsername, s.cfg.Server.ViewerPassword
	if vu == "" {
		vu = "viewer"
	}
	if vp == "" {
		vp = "inut12345"
	}
	if subtle.ConstantTimeCompare([]byte(user), []byte(vu)) == 1 &&
		subtle.ConstantTimeCompare([]byte(pass), []byte(vp)) == 1 {
		return "viewer", true
	}
	return "", false
}

func (s *Server) serveStatic(w http.ResponseWriter, r *http.Request, name string) {
	data, err := fs.ReadFile(s.static, name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	s.gzCache.ServeBytes(w, r, name, "text/html; charset=utf-8", data)
}

// --- session store ---

type sessEntry struct {
	role string // "admin" or "viewer"
	exp  time.Time
}

type sessionStore struct {
	mu   sync.Mutex
	ttl  time.Duration
	toks map[string]sessEntry
}

func newSessionStore(ttl time.Duration) *sessionStore {
	return &sessionStore{ttl: ttl, toks: map[string]sessEntry{}}
}

func (st *sessionStore) create(role string) string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	tok := hex.EncodeToString(b)
	st.mu.Lock()
	st.toks[tok] = sessEntry{role: role, exp: time.Now().Add(st.ttl)}
	st.mu.Unlock()
	return tok
}

func (st *sessionStore) valid(tok string) bool { return st.role(tok) != "" }

// role returns the session's role ("admin"/"viewer"), or "" if the token is
// missing/expired.
func (st *sessionStore) role(tok string) string {
	if tok == "" {
		return ""
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	e, ok := st.toks[tok]
	if !ok {
		return ""
	}
	if time.Now().After(e.exp) {
		delete(st.toks, tok)
		return ""
	}
	return e.role
}

func (st *sessionStore) destroy(tok string) {
	st.mu.Lock()
	delete(st.toks, tok)
	st.mu.Unlock()
}
