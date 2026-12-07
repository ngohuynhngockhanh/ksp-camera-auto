package tvt

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/coder/websocket"
)

const maxConfigBackupBytes = 64 << 20 // 64 MiB safety cap

// ConfigBackupResult holds sanitized metadata for an exported NVMS-9000
// configuration backup. OpaquePayload is intentionally excluded from JSON
// serialization (`json:"-"`) so raw config bytes never leak over HTTP/MCP APIs.
type ConfigBackupResult struct {
	Format        string    `json:"format"`
	FileName      string    `json:"fileName,omitempty"`
	SizeBytes     int       `json:"sizeBytes"`
	SHA256        string    `json:"sha256"`
	ExportedAt    time.Time `json:"exportedAt"`
	OpaquePayload []byte    `json:"-"`
}

// ExportConfigBackupXML triggers POST /exportConfig and downloads the binary
// configuration archive over NVMS-9000's WebSocket transfer endpoint
// (ws://<host>:<port>/requestWebsocketConnection?sessionID=<sid>,
// /device/file/download/start file_id="config_file"), stripping the WebSocket
// binary frame header and computing SHA-256 + exact byte length.
func (c *Client) ExportConfigBackupXML(ctx context.Context) (*ConfigBackupResult, error) {
	respData, err := c.CallXML(ctx, "exportConfig", "")
	if err != nil {
		return nil, err
	}
	var env struct {
		Status    string `xml:"status"`
		ErrorCode string `xml:"errorCode"`
		Content   struct {
			FileID   string `xml:"fileId"`
			FileName string `xml:"fileName"`
		} `xml:"content"`
	}
	if err := xml.Unmarshal(respData, &env); err != nil {
		return nil, fmt.Errorf("tvt exportConfig decode: %w", err)
	}
	if err := xmlStatusErr("exportConfig", env.Status, env.ErrorCode); err != nil {
		return nil, err
	}

	fileID := strings.TrimSpace(env.Content.FileID)
	if fileID == "" {
		fileID = "config_file"
	}
	fileName := strings.TrimSpace(env.Content.FileName)
	if fileName == "" {
		fileName = "tvt_config_backup.cfg"
	}

	c.mu.Lock()
	sid := c.sessionID
	base := c.baseURL
	var transport http.RoundTripper
	if c.httpClient != nil {
		transport = c.httpClient.Transport
	}
	timeout := c.timeout
	c.mu.Unlock()

	if sid == "" {
		return nil, fmt.Errorf("tvt exportConfig: %w: missing sessionID", ErrSessionTimeout)
	}

	wsBase := base
	switch {
	case strings.HasPrefix(wsBase, "https://"):
		wsBase = "wss://" + strings.TrimPrefix(wsBase, "https://")
	case strings.HasPrefix(wsBase, "http://"):
		wsBase = "ws://" + strings.TrimPrefix(wsBase, "http://")
	default:
		wsBase = "ws://" + wsBase
	}
	wsURL := fmt.Sprintf("%s/requestWebsocketConnection?sessionID=%s",
		strings.TrimRight(wsBase, "/"), url.QueryEscape(sid))

	wsCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		if timeout < 30*time.Second {
			timeout = 30 * time.Second
		}
		wsCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	headers := http.Header{}
	headers.Set("Cookie", "sessionId="+sid)
	wsHTTPClient := &http.Client{Transport: transport}

	conn, _, err := websocket.Dial(wsCtx, wsURL, &websocket.DialOptions{
		HTTPClient: wsHTTPClient,
		HTTPHeader: headers,
	})
	if err != nil {
		return nil, fmt.Errorf("tvt exportConfig ws dial: %w", err)
	}
	defer conn.Close(websocket.StatusNormalClosure, "done")
	conn.SetReadLimit(maxConfigBackupBytes + 64<<10)

	startMsg, _ := json.Marshal(map[string]any{
		"url": "/device/file/download/start",
		"data": map[string]any{
			"file_id": fileID,
		},
	})
	if err := conn.Write(wsCtx, websocket.MessageText, startMsg); err != nil {
		return nil, fmt.Errorf("tvt exportConfig ws start write: %w", err)
	}

	sendConfirm := func(seq int64) {
		ack, _ := json.Marshal(map[string]any{
			"url": "/device/file/download/confirm",
			"data": map[string]any{
				"file_id": fileID,
				"seq":     seq,
			},
		})
		_ = conn.Write(wsCtx, websocket.MessageText, ack)
	}
	sendStop := func() {
		stopMsg, _ := json.Marshal(map[string]any{
			"url": "/device/file/download/stop",
			"data": map[string]any{
				"file_id": fileID,
			},
		})
		_ = conn.Write(wsCtx, websocket.MessageText, stopMsg)
	}

	var (
		buf          bytes.Buffer
		expectedSize int64
	)

	for {
		msgType, frame, rerr := conn.Read(wsCtx)
		if rerr != nil {
			cs := websocket.CloseStatus(rerr)
			if buf.Len() > 0 && (cs == websocket.StatusNormalClosure || cs == websocket.StatusGoingAway || errors.Is(rerr, io.EOF)) {
				break
			}
			return nil, fmt.Errorf("tvt exportConfig ws read: %w", rerr)
		}

		switch msgType {
		case websocket.MessageText:
			var ctrl map[string]any
			if json.Unmarshal(frame, &ctrl) != nil {
				continue
			}
			if err := checkWSControlError(ctrl); err != nil {
				return nil, err
			}
			if fn := extractWSString(ctrl, "file_name", "fileName"); fn != "" {
				fileName = fn
			}
			if sz := extractWSInt64(ctrl, "file_size", "fileSize", "size"); sz > 0 && expectedSize == 0 {
				expectedSize = sz
			}
			if seq, hasSeq := extractWSSeq(ctrl); hasSeq && !isWSDownloadComplete(ctrl, int64(buf.Len()), expectedSize) {
				sendConfirm(seq)
			}
			if isWSDownloadComplete(ctrl, int64(buf.Len()), expectedSize) {
				sendStop()
				goto done
			}

		case websocket.MessageBinary:
			meta, payload := stripNVMSWSBinaryFrame(frame)
			if len(payload) > 0 {
				if buf.Len()+len(payload) > maxConfigBackupBytes {
					return nil, fmt.Errorf("tvt exportConfig: backup exceeds %d byte limit", maxConfigBackupBytes)
				}
				buf.Write(payload)
			}
			if meta != nil {
				if err := checkWSControlError(meta); err != nil {
					return nil, err
				}
				if fn := extractWSString(meta, "file_name", "fileName"); fn != "" {
					fileName = fn
				}
				if sz := extractWSInt64(meta, "file_size", "fileSize", "total_size"); sz > 0 && expectedSize == 0 {
					expectedSize = sz
				}
				if seq, hasSeq := extractWSSeq(meta); hasSeq {
					sendConfirm(seq)
				}
				if isWSDownloadComplete(meta, int64(buf.Len()), expectedSize) {
					sendStop()
					goto done
				}
			}
			if expectedSize > 0 && int64(buf.Len()) >= expectedSize {
				sendStop()
				goto done
			}
		}
	}

done:
	raw := buf.Bytes()
	if len(raw) == 0 {
		return nil, fmt.Errorf("tvt exportConfig: empty backup payload")
	}
	sum := sha256.Sum256(raw)
	return &ConfigBackupResult{
		Format:        "tvt-nvms-config",
		FileName:      fileName,
		SizeBytes:     len(raw),
		SHA256:        hex.EncodeToString(sum[:]),
		ExportedAt:    time.Now().UTC(),
		OpaquePayload: raw,
	}, nil
}

// stripNVMSWSBinaryFrame strips NVMS-9000's WebSocket binary transfer header
// (supporting both the "1111" magic 16-byte binary header and the 4-byte
// length-prefixed JSON header) and returns any parsed header metadata plus raw
// payload bytes.
func stripNVMSWSBinaryFrame(frame []byte) (map[string]any, []byte) {
	// Format A: TVT DATA_HEAD_FLAG "1111" (0x31313131) fixed 16-byte header:
	//   [0:4]   magic "1111"
	//   [4:8]   version/frameType (uint32 LE)
	//   [8:12]  jsonHeaderLen (uint32 LE)
	//   [12:16] payloadLen (uint32 LE)
	//   [16 : 16+jsonHeaderLen] optional JSON header
	//   [16+jsonHeaderLen : ...] payload bytes
	if len(frame) >= 16 && string(frame[:4]) == "1111" {
		hdrLen := int(binary.LittleEndian.Uint32(frame[8:12]))
		dataLen := int(binary.LittleEndian.Uint32(frame[12:16]))
		if hdrLen >= 0 && 16+hdrLen <= len(frame) {
			var meta map[string]any
			if hdrLen >= 2 {
				_ = json.Unmarshal(frame[16:16+hdrLen], &meta)
			}
			rest := frame[16+hdrLen:]
			if dataLen > 0 && dataLen <= len(rest) {
				rest = rest[:dataLen]
			}
			return meta, rest
		}
	}

	// Format B: 4-byte header length (LE or BE) followed by UTF-8 JSON header and raw payload.
	if len(frame) >= 6 {
		for _, hdrLen := range []uint32{
			binary.LittleEndian.Uint32(frame[:4]),
			binary.BigEndian.Uint32(frame[:4]),
		} {
			if hdrLen >= 2 && int(4+hdrLen) <= len(frame) && frame[4] == '{' && frame[4+hdrLen-1] == '}' {
				var meta map[string]any
				if json.Unmarshal(frame[4:4+hdrLen], &meta) == nil {
					return meta, frame[4+hdrLen:]
				}
			}
		}
	}

	return nil, frame
}

func wsDataMap(m map[string]any) map[string]any {
	if sub, ok := m["data"].(map[string]any); ok {
		return sub
	}
	return m
}

func checkWSControlError(m map[string]any) error {
	for _, container := range []map[string]any{m, wsDataMap(m)} {
		if raw, ok := container["code"]; ok && raw != nil {
			switch v := raw.(type) {
			case float64:
				if int(v) != 0 && int(v) != 200 {
					return fmt.Errorf("tvt exportConfig ws error code=%.0f", v)
				}
			case string:
				sv := strings.TrimSpace(v)
				if sv != "" && sv != "0" && sv != "200" && !strings.EqualFold(sv, "success") {
					return mapNVMSError("exportConfig", sv)
				}
			}
		}
	}
	return nil
}

func extractWSString(m map[string]any, keys ...string) string {
	for _, container := range []map[string]any{wsDataMap(m), m} {
		for _, k := range keys {
			if s, ok := container[k].(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func extractWSInt64(m map[string]any, keys ...string) int64 {
	for _, container := range []map[string]any{wsDataMap(m), m} {
		for _, k := range keys {
			switch v := container[k].(type) {
			case float64:
				return int64(v)
			case int64:
				return v
			case int:
				return int64(v)
			case string:
				if n := parseFlexibleInt64(v); n != 0 {
					return n
				}
			}
		}
	}
	return 0
}

func extractWSSeq(m map[string]any) (int64, bool) {
	for _, container := range []map[string]any{wsDataMap(m), m} {
		if raw, ok := container["seq"]; ok && raw != nil {
			switch v := raw.(type) {
			case float64:
				return int64(v), true
			case int64:
				return v, true
			case int:
				return int64(v), true
			}
		}
	}
	return 0, false
}

func isWSDownloadComplete(m map[string]any, gotBytes, expectedSize int64) bool {
	if u := strings.ToLower(extractWSString(m, "url")); strings.Contains(u, "/download/end") || strings.Contains(u, "/download/stop") {
		return true
	}
	switch strings.ToLower(extractWSString(m, "status", "state")) {
	case "end", "finish", "finished", "complete", "completed", "done":
		return true
	}
	for _, container := range []map[string]any{wsDataMap(m), m} {
		if b, ok := container["end"].(bool); ok && b {
			return true
		}
		if b, ok := container["eof"].(bool); ok && b {
			return true
		}
		if p, ok := container["progress"].(float64); ok && p >= 100 && gotBytes > 0 {
			return true
		}
	}
	return expectedSize > 0 && gotBytes >= expectedSize
}
