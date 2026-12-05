package server

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/livehub"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

type serverProxyState struct {
	mu      sync.RWMutex
	saveMu  sync.Mutex
	cfg     proxy.Config
	cfgPath string
}

func newServerProxyState(cfg proxy.Config, cfgPath string) *serverProxyState {
	cp := cfg
	if cfg.Strict != nil {
		v := *cfg.Strict
		cp.Strict = &v
	}
	return &serverProxyState{cfg: cp, cfgPath: cfgPath}
}

func (s *Server) ensureProxyState() *serverProxyState {
	if s.proxyState == nil {
		s.proxyState = newServerProxyState(s.cfg.Proxy.ToProxyConfig(), s.cfg.ConfigPath)
	}
	return s.proxyState
}

// SetConfigPath overrides the config.yaml path used when persisting runtime
// settings updates (such as POST /api/settings/proxy).
func (s *Server) SetConfigPath(path string) {
	ps := s.ensureProxyState()
	ps.mu.Lock()
	ps.cfgPath = path
	ps.mu.Unlock()
	if s.antiA != nil && path != "" {
		s.antiA.mu.Lock()
		s.antiA.cfgPath = path
		s.antiA.mu.Unlock()
	}
}

func (s *Server) proxyConfig() proxy.Config {
	if s == nil {
		return proxy.Global()
	}
	if s.proxyState == nil {
		return s.cfg.Proxy.ToProxyConfig()
	}
	s.proxyState.mu.RLock()
	cfg := s.proxyState.cfg
	if cfg.Strict != nil {
		v := *cfg.Strict
		cfg.Strict = &v
	}
	s.proxyState.mu.RUnlock()
	return cfg
}

func (s *Server) setProxyConfig(cfg proxy.Config) {
	cp := cfg
	if cfg.Strict != nil {
		v := *cfg.Strict
		cp.Strict = &v
	}
	ps := s.ensureProxyState()
	ps.mu.Lock()
	ps.cfg = cp
	cfgPath := ps.cfgPath
	ps.mu.Unlock()
	if cfgPath != "" {
		proxy.SetGlobal(cp)
	}
}

func (s *Server) proxyContext(ctx context.Context) context.Context {
	return proxy.WithConfig(ctx, s.proxyConfig())
}

func (s *Server) proxyContextForDevice(ctx context.Context, dev config.Device) context.Context {
	return proxy.WithContext(ctx, s.proxyConfig(), dev.Proxy)
}

func (s *Server) dialContextForDevice(dev config.Device, timeout time.Duration) func(ctx context.Context, network, addr string) (net.Conn, error) {
	rd := proxy.NewRouterDialer(s.proxyConfig(), dev.Proxy, timeout)
	return rd.DialContext
}

func (s *Server) dahuaDialOptions(dev config.Device, timeout time.Duration) dahua.DialOptions {
	rd := proxy.NewRouterDialer(s.proxyConfig(), dev.Proxy, timeout)
	pURL, useProxy, err := rd.Resolve(dev.Host)
	var proxyKey [32]byte
	if useProxy && err == nil {
		proxyKey = proxy.KeyHash(pURL)
	}
	return dahua.DialOptions{
		Dial:     rd.DialContext,
		Proxied:  useProxy,
		ProxyKey: proxyKey,
		Timeout:  timeout,
	}
}

func (s *Server) hik8000LiveOptionsForDevice(dev config.Device) hik8000.Options {
	opts := hik8000LiveOptions(dev)
	opts.DialFunc = hik8000.WrapDialContext(s.dialContextForDevice(dev, hik8000.DefaultTimeout))
	return opts
}

func (s *Server) rtspOptionsForDevice(dev config.Device) livehub.RTSPOptions {
	return livehub.RTSPOptions{
		Username:    dev.Username,
		Password:    dev.Password,
		DialContext: s.dialContextForDevice(dev, 8*time.Second),
	}
}

type proxySettingsView struct {
	Enabled     bool   `json:"enabled"`
	URL         string `json:"url"`
	HasPassword bool   `json:"hasPassword"`
	NoProxy     string `json:"noProxy"`
	Strict      bool   `json:"strict"`
}

func toProxySettingsView(cfg proxy.Config) proxySettingsView {
	return proxySettingsView{
		Enabled:     cfg.Enabled,
		URL:         proxy.RedactURL(cfg.URL),
		HasPassword: proxy.HasPassword(cfg.URL),
		NoProxy:     cfg.NoProxy,
		Strict:      cfg.IsStrict(),
	}
}

type proxySettingsReq struct {
	Enabled *bool   `json:"enabled"`
	URL     *string `json:"url"`
	NoProxy *string `json:"noProxy"`
	Strict  *bool   `json:"strict"`
}

// handleProxySettings serves GET and POST /api/settings/proxy (Admin only).
// Always returns a redacted proxy URL and never leaks credentials.
func (s *Server) handleProxySettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, toProxySettingsView(s.proxyConfig()))
		return
	case http.MethodPost:
		var req proxySettingsReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		ps := s.ensureProxyState()
		ps.saveMu.Lock()
		defer ps.saveMu.Unlock()

		cur := s.proxyConfig()
		next := cur
		if req.Enabled != nil {
			next.Enabled = *req.Enabled
		}
		if req.NoProxy != nil {
			next.NoProxy = strings.TrimSpace(*req.NoProxy)
		}
		if req.Strict != nil {
			v := *req.Strict
			next.Strict = &v
		} else if next.Strict == nil {
			v := true
			next.Strict = &v
		}
		if req.URL != nil {
			rawSubmitted := strings.TrimSpace(*req.URL)
			if proxy.IsDirect(rawSubmitted) {
				writeErr(w, http.StatusBadRequest, "global proxy URL cannot be direct/none; disable global proxy instead")
				return
			}
			merged, err := proxy.MergePreservedPassword(rawSubmitted, cur.URL)
			if err != nil {
				writeErr(w, http.StatusBadRequest, proxy.SanitizeString(err.Error(), rawSubmitted, cur.URL))
				return
			}
			merged = strings.TrimSpace(merged)
			if merged != "" {
				if err := proxy.ValidateURL(merged); err != nil {
					writeErr(w, http.StatusBadRequest, proxy.SanitizeString(err.Error(), merged))
					return
				}
			}
			next.URL = merged
		}
		if next.Enabled && strings.TrimSpace(next.URL) == "" {
			writeErr(w, http.StatusBadRequest, "proxy URL is required when outbound proxy is enabled")
			return
		}

		ps.mu.RLock()
		cfgPath := ps.cfgPath
		ps.mu.RUnlock()
		fallbackCfg := s.cfg

		if cfgPath != "" {
			diskProxy := config.ProxyConfig{
				Enabled: next.Enabled,
				URL:     next.URL,
				NoProxy: next.NoProxy,
				Strict:  next.Strict,
			}
			if err := config.SaveProxyConfig(cfgPath, diskProxy, fallbackCfg); err != nil {
				writeErr(w, http.StatusInternalServerError, "save proxy config: "+proxy.SanitizeString(err.Error(), next.URL))
				return
			}
		}

		s.setProxyConfig(next)
		writeJSON(w, http.StatusOK, toProxySettingsView(next))
		return
	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

type proxyTestReq struct {
	Proxy    string `json:"proxy"`
	Target   string `json:"target"`
	DeviceID string `json:"deviceId"`
}

// handleProxyTest serves POST /api/proxy/test (Admin only).
// Accepts {proxy, target, deviceId}. When proxy has a masked "***" password or
// is empty, safely resolves stored credentials from the specified device or
// global proxy config without ever exposing secrets in the response.
func (s *Server) handleProxyTest(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var req proxyTestReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}

	submitted := strings.TrimSpace(req.Proxy)
	target := strings.TrimSpace(req.Target)
	deviceID := strings.TrimSpace(req.DeviceID)
	globalCfg := s.proxyConfig()

	var devStored string
	if deviceID != "" && s.inv != nil {
		if dev, ok := s.inv.Get(deviceID); ok {
			devStored = strings.TrimSpace(dev.Proxy)
		}
	}

	var testURL string
	switch {
	case submitted == "":
		if deviceID != "" && devStored != "" {
			testURL = devStored
		} else if strings.TrimSpace(globalCfg.URL) != "" {
			testURL = strings.TrimSpace(globalCfg.URL)
		} else {
			writeErr(w, http.StatusBadRequest, "proxy URL is required")
			return
		}
	case proxy.IsDirect(submitted):
		testURL = submitted
	default:
		// Try device stored proxy first (if testing from camera modal), then global stored proxy.
		primaryStored := globalCfg.URL
		secondaryStored := ""
		if deviceID != "" {
			primaryStored = devStored
			secondaryStored = globalCfg.URL
		}
		merged, err := proxy.MergePreservedPassword(submitted, primaryStored)
		if err != nil && secondaryStored != "" {
			merged, err = proxy.MergePreservedPassword(submitted, secondaryStored)
		}
		if err != nil {
			writeJSON(w, http.StatusOK, proxy.TestResult{
				OK:     false,
				Target: target,
				Proxy:  proxy.RedactURL(submitted),
				Error:  proxy.SanitizeString(err.Error(), submitted, devStored, globalCfg.URL),
			})
			return
		}
		testURL = merged
	}

	if !proxy.IsDirect(testURL) {
		if err := proxy.ValidateURL(testURL); err != nil {
			writeJSON(w, http.StatusOK, proxy.TestResult{
				OK:     false,
				Target: target,
				Proxy:  proxy.RedactURL(testURL),
				Error:  proxy.SanitizeString(err.Error(), testURL),
			})
			return
		}
	}

	tCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	res := proxy.TestProxy(tCtx, testURL, target)
	res.Error = proxy.SanitizeString(res.Error, testURL, submitted, devStored, globalCfg.URL)
	res.Proxy = proxy.RedactURL(testURL)
	writeJSON(w, http.StatusOK, res)
}
