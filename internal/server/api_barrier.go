package server

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

const defaultAIEdgeBarrierBaseURL = "http://127.0.0.1:8588"

var (
	barrierSyncMu            sync.RWMutex
	barrierAIEdgeBaseOverride string // optional test override (set "" for env/default, "disabled" to skip)
)

// setBarrierAIEdgeBaseURL overrides the optional inut-ai-edge :8588 base URL
// used by tests for hermetic httptest verification.
func setBarrierAIEdgeBaseURL(url string) {
	barrierSyncMu.Lock()
	barrierAIEdgeBaseOverride = strings.TrimRight(strings.TrimSpace(url), "/")
	barrierSyncMu.Unlock()
}

func resolveBarrierAIEdgeBaseURL() string {
	barrierSyncMu.RLock()
	ov := barrierAIEdgeBaseOverride
	barrierSyncMu.RUnlock()
	if ov != "" {
		if strings.EqualFold(ov, "disabled") {
			return ""
		}
		return ov
	}
	if env := strings.TrimRight(strings.TrimSpace(os.Getenv("KSPCAM_AI_EDGE_URL")), "/"); env != "" {
		if strings.EqualFold(env, "disabled") {
			return ""
		}
		return env
	}
	return defaultAIEdgeBarrierBaseURL
}

type barrierPlateUpsertReq struct {
	// Canonical snake_case fields (1:1 with inut-ai-edge :8588)
	PlateNorm string `json:"plate_norm"`
	PlateRaw  string `json:"plate_raw"`
	ListType  string `json:"list_type"`
	OwnerName string `json:"owner_name"`
	Note      string `json:"note"`
	ExpiresAt int64  `json:"expires_at"`

	// Accepted camelCase / shorthand aliases on POST
	Plate      string `json:"plate"`
	PlateNormC string `json:"plateNorm"`
	PlateRawC  string `json:"plateRaw"`
	ListTypeC  string `json:"listType"`
	OwnerNameC string `json:"ownerName"`
	ExpiresAtC int64  `json:"expiresAt"`
}

func (s *Server) handleBarrierPlates(w http.ResponseWriter, r *http.Request) {
	st := s.EventStore()
	if st == nil {
		writeErr(w, http.StatusServiceUnavailable, "event store chưa được kích hoạt")
		return
	}

	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		listType := strings.ToLower(firstNonEmpty(q.Get("list_type"), q.Get("listType")))
		if listType != "" && !eventstore.ValidBarrierListType(listType) {
			writeErr(w, http.StatusBadRequest, "list_type phải là whitelist, blacklist hoặc vip")
			return
		}
		items, err := st.ListPlates(r.Context(), listType)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		if filterQ := strings.TrimSpace(q.Get("q")); filterQ != "" {
			normQ := eventstore.NormalizePlate(filterQ)
			foldQ := eventstore.FoldVietnamese(filterQ)
			filtered := make([]eventstore.BarrierPlate, 0, len(items))
			for _, it := range items {
				if (normQ != "" && strings.Contains(it.PlateNorm, normQ)) ||
					strings.Contains(eventstore.FoldVietnamese(it.OwnerName), foldQ) ||
					strings.Contains(eventstore.FoldVietnamese(it.Note), foldQ) {
					filtered = append(filtered, it)
				}
			}
			items = filtered
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":     true,
			"total":  len(items),
			"plates": items,
			"items":  items,
		})

	case http.MethodPost:
		var req barrierPlateUpsertReq
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		plateRaw := firstNonEmpty(req.PlateRaw, req.PlateRawC, req.Plate, req.PlateNorm, req.PlateNormC)
		plateNorm := eventstore.NormalizePlate(firstNonEmpty(req.PlateNorm, req.PlateNormC, plateRaw))
		if plateNorm == "" {
			writeErr(w, http.StatusBadRequest, "biển số xe (plate_raw / plate_norm) không hợp lệ")
			return
		}
		listType := strings.ToLower(firstNonEmpty(req.ListType, req.ListTypeC))
		if !eventstore.ValidBarrierListType(listType) {
			writeErr(w, http.StatusBadRequest, "list_type phải là whitelist, blacklist hoặc vip")
			return
		}
		expiresAt := req.ExpiresAt
		if expiresAt == 0 {
			expiresAt = req.ExpiresAtC
		}
		saved, err := st.UpsertPlate(r.Context(), eventstore.BarrierPlate{
			PlateNorm: plateNorm,
			PlateRaw:  plateRaw,
			ListType:  listType,
			OwnerName: firstNonEmpty(req.OwnerName, req.OwnerNameC),
			Note:      strings.TrimSpace(req.Note),
			ExpiresAt: expiresAt,
		})
		if err != nil {
			writeErr(w, http.StatusBadRequest, err.Error())
			return
		}
		s.recordW4Audit(r, "barrier.plate.upsert", saved.PlateNorm, true, "list_type="+saved.ListType)
		s.notifyAIEdgeBarrierSyncAsync(st)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":    true,
			"plate": saved,
		})

	case http.MethodDelete:
		plate := firstNonEmpty(r.URL.Query().Get("plate"), r.URL.Query().Get("plate_norm"))
		if eventstore.NormalizePlate(plate) == "" {
			writeErr(w, http.StatusBadRequest, "thiếu tham số plate cần xóa")
			return
		}
		norm := eventstore.NormalizePlate(plate)
		if err := st.DeletePlate(r.Context(), norm); err != nil {
			writeErr(w, http.StatusInternalServerError, err.Error())
			return
		}
		s.recordW4Audit(r, "barrier.plate.delete", norm, true, "")
		s.notifyAIEdgeBarrierSyncAsync(st)
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":         true,
			"plate_norm": norm,
		})

	default:
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (s *Server) handleBarrierPlateSubpath(w http.ResponseWriter, r *http.Request) {
	st := s.EventStore()
	if st == nil {
		writeErr(w, http.StatusServiceUnavailable, "event store chưa được kích hoạt")
		return
	}
	if r.Method != http.MethodDelete {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	raw := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/barrier/plates/"), "/")
	norm := eventstore.NormalizePlate(raw)
	if norm == "" {
		writeErr(w, http.StatusBadRequest, "biển số xe không hợp lệ")
		return
	}
	if err := st.DeletePlate(r.Context(), norm); err != nil {
		writeErr(w, http.StatusInternalServerError, err.Error())
		return
	}
	s.recordW4Audit(r, "barrier.plate.delete", norm, true, "")
	s.notifyAIEdgeBarrierSyncAsync(st)
	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"plate_norm": norm,
	})
}

// notifyAIEdgeBarrierSyncAsync pushes the current canonical snake_case barrier
// plate list to inut-ai-edge (:8588/api/v1/barrier/sync) in a short-lived
// background goroutine so CRUD responses never block when AI-Edge is offline.
func (s *Server) notifyAIEdgeBarrierSyncAsync(st *eventstore.Store) {
	base := resolveBarrierAIEdgeBaseURL()
	if base == "" || st == nil {
		return
	}
	ctxSnap, cancelSnap := context.WithTimeout(context.Background(), 2*time.Second)
	plates, err := st.ListPlates(ctxSnap, "")
	cancelSnap()
	if err != nil {
		return
	}
	payload, err := json.Marshal(map[string]any{
		"plates": plates,
	})
	if err != nil {
		return
	}
	endpoint := base + "/api/v1/barrier/sync"
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
		if err != nil {
			return
		}
		req.Header.Set("Content-Type", "application/json")
		cl := &http.Client{Timeout: 2 * time.Second}
		resp, err := cl.Do(req)
		if err != nil {
			return
		}
		_ = resp.Body.Close()
	}()
}
