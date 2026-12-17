package server

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

const (
	// maxCSVImportCameras bounds a single CSV import batch to 200 channels.
	maxCSVImportCameras = 200
)

var cameraCSVColumns = []string{
	"id", "name", "vendor", "ip", "port", "rtsp_port", "http_port", "username", "channel", "location", "tags",
}

// extractDeviceLocationAndHTTPPort extracts location/http_port metadata stored
// in tags (e.g. "location:Lobby", "http_port:8080") while returning the remaining
// user tags cleanly.
func extractDeviceLocationAndHTTPPort(d config.Device) (httpPort int, location string, userTags []string) {
	for _, raw := range d.Tags {
		t := strings.TrimSpace(raw)
		if t == "" {
			continue
		}
		low := strings.ToLower(t)
		switch {
		case strings.HasPrefix(low, "location:"):
			if location == "" {
				location = strings.TrimSpace(t[len("location:"):])
			}
		case strings.HasPrefix(low, "loc:"):
			if location == "" {
				location = strings.TrimSpace(t[len("loc:"):])
			}
		case strings.HasPrefix(low, "http_port:"):
			if p, err := strconv.Atoi(strings.TrimSpace(t[len("http_port:"):])); err == nil && p > 0 && p <= 65535 {
				httpPort = p
			}
		default:
			userTags = append(userTags, t)
		}
	}
	if httpPort == 0 && (d.Port == 80 || d.Port == 443 || d.Port == 8080 || d.Port == 8081) {
		httpPort = d.Port
	}
	return httpPort, location, userTags
}

func mergeDeviceTags(userTags []string, location string, httpPort int, existingTags []string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, len(userTags)+2)
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" {
			return
		}
		k := strings.ToLower(t)
		if _, dup := seen[k]; dup {
			return
		}
		seen[k] = struct{}{}
		out = append(out, t)
	}
	for _, t := range userTags {
		add(t)
	}
	// Preserve any MAC tag learned by DHCP IP recovery on matching existing device.
	for _, t := range existingTags {
		low := strings.ToLower(strings.TrimSpace(t))
		if strings.HasPrefix(low, "mac:") || strings.HasPrefix(low, "mac=") {
			add(t)
		}
	}
	if loc := strings.TrimSpace(location); loc != "" {
		add("location:" + loc)
	}
	if httpPort > 0 && httpPort <= 65535 {
		add("http_port:" + strconv.Itoa(httpPort))
	}
	return out
}

// exportCamerasCSVBytes renders inventory devices into a password-free CSV
// using the exact canonical column set. Passwords and proxy secrets are NEVER emitted.
func exportCamerasCSVBytes(devices []config.Device) ([]byte, error) {
	var buf bytes.Buffer
	cw := csv.NewWriter(&buf)
	if err := cw.Write(cameraCSVColumns); err != nil {
		return nil, err
	}
	for _, d := range devices {
		httpPort, location, userTags := extractDeviceLocationAndHTTPPort(d)
		rtspStr := ""
		if d.RTSPPort > 0 {
			rtspStr = strconv.Itoa(d.RTSPPort)
		}
		httpStr := ""
		if httpPort > 0 {
			httpStr = strconv.Itoa(httpPort)
		}
		chStr := ""
		if d.NVRChannel > 0 {
			chStr = strconv.Itoa(d.NVRChannel)
		}
		row := []string{
			d.ID,
			d.Name,
			string(d.Vendor),
			d.Host,
			strconv.Itoa(d.Port),
			rtspStr,
			httpStr,
			d.Username,
			chStr,
			location,
			strings.Join(userTags, ";"),
		}
		if err := cw.Write(row); err != nil {
			return nil, err
		}
	}
	cw.Flush()
	if err := cw.Error(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// handleCamerasCSVExport handles GET /api/cameras/csv.
// Strictly omits all passwords and proxy credentials.
func (s *Server) handleCamerasCSVExport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireAdminRole(w, r) {
		return
	}
	data, err := exportCamerasCSVBytes(s.inv.List())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "export CSV: "+err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="kspcam-cameras.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(data)
}

type csvImportRowError struct {
	Row   int    `json:"row"`
	ID    string `json:"id,omitempty"`
	Error string `json:"error"`
}

type csvImportPreviewRow struct {
	Row               int    `json:"row"`
	Action            string `json:"action"` // "create" | "update"
	ID                string `json:"id"`
	Name              string `json:"name,omitempty"`
	Vendor            string `json:"vendor"`
	IP                string `json:"ip"`
	Port              int    `json:"port"`
	RTSPPort          int    `json:"rtsp_port,omitempty"`
	HTTPPort          int    `json:"http_port,omitempty"`
	Username          string `json:"username,omitempty"`
	Channel           int    `json:"channel,omitempty"`
	Location          string `json:"location,omitempty"`
	PasswordPreserved bool   `json:"password_preserved"`
}

func isValidCSVHost(host string) bool {
	h := strings.TrimSpace(host)
	if h == "" || len(h) > 253 {
		return false
	}
	if strings.Contains(h, "://") || strings.ContainsAny(h, " \t\r\n/@\\") {
		return false
	}
	if ip := net.ParseIP(h); ip != nil {
		return true
	}
	// Accept clean RFC-1123 hostname / LAN DNS label.
	for i := 0; i < len(h); i++ {
		c := h[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

func parseCSVImportPayload(r *http.Request) (csvText string, dryRun bool, defaultPassword string, err error) {
	qDry := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("dry_run")))
	if qDry == "" {
		qDry = strings.ToLower(strings.TrimSpace(r.URL.Query().Get("dryRun")))
	}
	dryRun = qDry == "1" || qDry == "true" || qDry == "yes"

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	switch {
	case strings.HasPrefix(ct, "multipart/form-data"):
		if err := r.ParseMultipartForm(4 << 20); err != nil {
			return "", false, "", fmt.Errorf("parse multipart form: %w", err)
		}
		file, _, ferr := r.FormFile("file")
		if ferr != nil {
			return "", false, "", fmt.Errorf("missing multipart file field: %w", ferr)
		}
		defer file.Close()
		raw, rerr := io.ReadAll(io.LimitReader(file, 4<<20))
		if rerr != nil {
			return "", false, "", rerr
		}
		csvText = string(raw)
		if fv := strings.ToLower(strings.TrimSpace(r.FormValue("dry_run"))); fv == "1" || fv == "true" {
			dryRun = true
		}
		if fv := strings.ToLower(strings.TrimSpace(r.FormValue("dryRun"))); fv == "1" || fv == "true" {
			dryRun = true
		}
		defaultPassword = r.FormValue("default_password")
		if defaultPassword == "" {
			defaultPassword = r.FormValue("defaultPassword")
		}
		return csvText, dryRun, defaultPassword, nil

	case strings.HasPrefix(ct, "text/csv"), strings.HasPrefix(ct, "text/plain"):
		raw, rerr := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if rerr != nil {
			return "", false, "", rerr
		}
		return string(raw), dryRun, "", nil

	default:
		// JSON payload (or fallback raw CSV if body doesn't begin with '{').
		raw, rerr := io.ReadAll(io.LimitReader(r.Body, 4<<20))
		if rerr != nil {
			return "", false, "", rerr
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 {
			return "", false, "", fmt.Errorf("request body is empty")
		}
		if trimmed[0] != '{' {
			return string(raw), dryRun, "", nil
		}
		var body struct {
			CSV                string `json:"csv"`
			DryRun             bool   `json:"dry_run"`
			DryRunAlt          bool   `json:"dryRun"`
			DefaultPassword    string `json:"default_password"`
			DefaultPasswordAlt string `json:"defaultPassword"`
		}
		if jerr := json.Unmarshal(trimmed, &body); jerr != nil {
			return "", false, "", fmt.Errorf("invalid JSON: %w", jerr)
		}
		if body.DryRun || body.DryRunAlt {
			dryRun = true
		}
		defPw := body.DefaultPassword
		if defPw == "" {
			defPw = body.DefaultPasswordAlt
		}
		return body.CSV, dryRun, defPw, nil
	}
}

// handleCamerasCSVImport handles POST /api/cameras/csv/import.
// Validates & imports up to 200 cameras, supports dry_run preview, and strictly
// preserves existing encrypted passwords when updating matching device IDs.
func (s *Server) handleCamerasCSVImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeErr(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if !s.requireAdminRole(w, r) {
		return
	}

	csvText, dryRun, defaultPassword, err := parseCSVImportPayload(r)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err.Error())
		return
	}
	csvText = strings.TrimPrefix(csvText, "\uFEFF")
	if strings.TrimSpace(csvText) == "" {
		writeErr(w, http.StatusBadRequest, "csv content is required")
		return
	}

	cr := csv.NewReader(strings.NewReader(csvText))
	cr.FieldsPerRecord = -1
	cr.TrimLeadingSpace = true

	records, err := cr.ReadAll()
	if err != nil {
		writeErr(w, http.StatusBadRequest, "invalid CSV syntax: "+err.Error())
		return
	}
	if len(records) < 2 {
		writeErr(w, http.StatusBadRequest, "CSV must include a header row and at least one camera row")
		return
	}

	// Build normalized header index map (intentionally ignoring any password column).
	colIdx := make(map[string]int, len(records[0]))
	for i, h := range records[0] {
		key := strings.ToLower(strings.TrimSpace(h))
		key = strings.ReplaceAll(key, "-", "_")
		key = strings.ReplaceAll(key, " ", "_")
		if key == "password" || key == "pass" || key == "passwd" {
			// Password-free CSV policy: never ingest plaintext passwords from CSV columns.
			continue
		}
		colIdx[key] = i
	}
	getCol := func(row []string, keys ...string) string {
		for _, k := range keys {
			if idx, ok := colIdx[k]; ok && idx < len(row) {
				return strings.TrimSpace(row[idx])
			}
		}
		return ""
	}

	// Filter non-empty data rows first and enforce the 200-camera hard limit.
	type indexedRow struct {
		lineNum int
		fields  []string
	}
	dataRows := make([]indexedRow, 0, len(records)-1)
	for i := 1; i < len(records); i++ {
		nonEmpty := false
		for _, f := range records[i] {
			if strings.TrimSpace(f) != "" {
				nonEmpty = true
				break
			}
		}
		if !nonEmpty {
			continue
		}
		dataRows = append(dataRows, indexedRow{lineNum: i + 1, fields: records[i]})
	}
	if len(dataRows) == 0 {
		writeErr(w, http.StatusBadRequest, "CSV contains no camera rows")
		return
	}
	if len(dataRows) > maxCSVImportCameras {
		writeErr(w, http.StatusBadRequest, fmt.Sprintf("CSV exceeds maximum of %d cameras per import (got %d)", maxCSVImportCameras, len(dataRows)))
		return
	}

	seenIDs := make(map[string]int, len(dataRows))
	toApply := make([]config.Device, 0, len(dataRows))
	preview := make([]csvImportPreviewRow, 0, len(dataRows))
	rowErrors := make([]csvImportRowError, 0)
	addedCount, updatedCount := 0, 0

	for _, ir := range dataRows {
		row := ir.fields
		rawID := getCol(row, "id")
		name := getCol(row, "name")
		rawVendor := getCol(row, "vendor")
		host := getCol(row, "ip", "host")
		rawPort := getCol(row, "port")
		rawRTSP := getCol(row, "rtsp_port", "rtspport")
		rawHTTP := getCol(row, "http_port", "httpport")
		username := getCol(row, "username", "user")
		rawChannel := getCol(row, "channel", "nvr_channel")
		location := getCol(row, "location", "loc")
		rawTags := getCol(row, "tags")

		if !isValidCSVHost(host) {
			rowErrors = append(rowErrors, csvImportRowError{Row: ir.lineNum, ID: rawID, Error: fmt.Sprintf("invalid ip/host %q", host)})
			continue
		}
		vendor, ok := config.NormalizeVendor(rawVendor)
		if !ok {
			rowErrors = append(rowErrors, csvImportRowError{Row: ir.lineNum, ID: rawID, Error: fmt.Sprintf("unsupported vendor %q", rawVendor)})
			continue
		}

		port := 0
		if rawPort != "" {
			p, perr := strconv.Atoi(rawPort)
			if perr != nil || p < 1 || p > 65535 {
				rowErrors = append(rowErrors, csvImportRowError{Row: ir.lineNum, ID: rawID, Error: fmt.Sprintf("invalid port %q", rawPort)})
				continue
			}
			port = p
		} else {
			port = s.cfg.Defaults.DefaultPortForVendor(vendor)
		}

		rtspPort := 0
		if rawRTSP != "" {
			p, perr := strconv.Atoi(rawRTSP)
			if perr != nil || p < 0 || p > 65535 {
				rowErrors = append(rowErrors, csvImportRowError{Row: ir.lineNum, ID: rawID, Error: fmt.Sprintf("invalid rtsp_port %q", rawRTSP)})
				continue
			}
			rtspPort = p
		}

		httpPort := 0
		if rawHTTP != "" {
			p, perr := strconv.Atoi(rawHTTP)
			if perr != nil || p < 0 || p > 65535 {
				rowErrors = append(rowErrors, csvImportRowError{Row: ir.lineNum, ID: rawID, Error: fmt.Sprintf("invalid http_port %q", rawHTTP)})
				continue
			}
			httpPort = p
		}

		channel := 0
		if rawChannel != "" {
			ch, cerr := strconv.Atoi(rawChannel)
			if cerr != nil || ch < 0 || ch > 256 {
				rowErrors = append(rowErrors, csvImportRowError{Row: ir.lineNum, ID: rawID, Error: fmt.Sprintf("invalid channel %q", rawChannel)})
				continue
			}
			channel = ch
		}

		id := rawID
		if id == "" {
			id = fmt.Sprintf("%s:%d", host, port)
		}
		if prevLine, dup := seenIDs[id]; dup {
			rowErrors = append(rowErrors, csvImportRowError{Row: ir.lineNum, ID: id, Error: fmt.Sprintf("duplicate id %q (already seen on row %d)", id, prevLine)})
			continue
		}
		seenIDs[id] = ir.lineNum

		var parsedTags []string
		if rawTags != "" {
			for _, part := range strings.FieldsFunc(rawTags, func(r rune) bool { return r == ';' || r == '|' }) {
				if t := strings.TrimSpace(part); t != "" {
					parsedTags = append(parsedTags, t)
				}
			}
		}

		existing, exists := s.inv.Get(id)
		var dev config.Device
		action := "create"
		passwordPreserved := false
		if exists {
			action = "update"
			dev = existing
			// Strictly preserve existing decrypted/encrypted password, proxy, serial, NVR links.
			passwordPreserved = existing.Password != ""
			dev.Host = host
			dev.Port = port
			dev.Vendor = vendor
			if name != "" {
				dev.Name = name
			}
			if rawRTSP != "" {
				dev.RTSPPort = rtspPort
			}
			if username != "" {
				dev.Username = username
			}
			if rawChannel != "" {
				dev.NVRChannel = channel
			}
			dev.Tags = mergeDeviceTags(parsedTags, location, httpPort, existing.Tags)
			updatedCount++
		} else {
			if username == "" {
				username = s.cfg.Defaults.Username
			}
			pw := defaultPassword
			if pw == "" {
				pw = s.cfg.Defaults.Password
			}
			dev = config.Device{
				ID:         id,
				Name:       name,
				Host:       host,
				Port:       port,
				RTSPPort:   rtspPort,
				Vendor:     vendor,
				Username:   username,
				Password:   pw,
				NVRChannel: channel,
				Tags:       mergeDeviceTags(parsedTags, location, httpPort, nil),
			}
			addedCount++
		}

		toApply = append(toApply, dev)
		preview = append(preview, csvImportPreviewRow{
			Row:               ir.lineNum,
			Action:            action,
			ID:                dev.ID,
			Name:              dev.Name,
			Vendor:            string(dev.Vendor),
			IP:                dev.Host,
			Port:              dev.Port,
			RTSPPort:          dev.RTSPPort,
			HTTPPort:          httpPort,
			Username:          dev.Username,
			Channel:           dev.NVRChannel,
			Location:          location,
			PasswordPreserved: passwordPreserved,
		})
	}

	if !dryRun {
		appliedAdded, appliedUpdated := 0, 0
		for idx, dev := range toApply {
			if uerr := s.inv.Upsert(dev); uerr != nil {
				rowErrors = append(rowErrors, csvImportRowError{Row: preview[idx].Row, ID: dev.ID, Error: uerr.Error()})
				continue
			}
			if preview[idx].Action == "update" {
				appliedUpdated++
			} else {
				appliedAdded++
			}
		}
		addedCount = appliedAdded
		updatedCount = appliedUpdated
		if s.events != nil && (addedCount > 0 || updatedCount > 0) {
			s.events.SyncInventory()
		}
		s.writeW2Audit(s.cfg.Server.Username, "admin", clientIP(r), "cameras.csv_import", "inventory", len(rowErrors) == 0,
			fmt.Sprintf("added=%d updated=%d errors=%d", addedCount, updatedCount, len(rowErrors)))
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"ok":         true,
		"dry_run":    dryRun,
		"total_rows": len(dataRows),
		"added":      addedCount,
		"updated":    updatedCount,
		"skipped":    len(rowErrors),
		"errors":     rowErrors,
		"preview":    preview,
	})
}
