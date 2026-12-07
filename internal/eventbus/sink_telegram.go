package eventbus

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"strings"
	"time"
)

const (
	defaultTelegramAPIBase  = "https://api.telegram.org"
	defaultTelegramMinSec   = 10
	telegramHTTPTimeout     = 10 * time.Second
	telegramSnapWaitTimeout = 3500 * time.Millisecond
)

type telegramJob struct {
	ev        Event
	snapReady <-chan struct{}
}

// SetTelegramAPIBase overrides the Telegram Bot API base URL (default
// "https://api.telegram.org"). Intended for tests and custom proxies.
func (b *Bus) SetTelegramAPIBase(baseURL string) {
	b.mu.Lock()
	b.telegramAPIBase = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	b.mu.Unlock()
}

func (b *Bus) telegramWorkerLoop(ctx context.Context) {
	defer b.sinkWG.Done()
	lastSentByDevice := make(map[string]time.Time)

	for {
		job, ok := b.telegramQueue.Pop(ctx)
		if !ok {
			return
		}
		b.deliverTelegramJob(ctx, job, lastSentByDevice)
	}
}

func (b *Bus) deliverTelegramJob(ctx context.Context, job telegramJob, lastSentByDevice map[string]time.Time) {
	if ctx.Err() != nil {
		return
	}
	ev := job.ev
	// Skip clear transitions so Telegram alerts aren't duplicated on alarm end.
	if ev.State == StateEnd {
		return
	}

	b.mu.RLock()
	cfg := b.cfg
	baseURL := b.telegramAPIBase
	cl := b.httpClient
	b.mu.RUnlock()

	if !cfg.TelegramEnabled {
		return
	}
	token := decryptSecret(cfg.TelegramBotToken)
	chatID := strings.TrimSpace(cfg.TelegramChatID)
	if token == "" || chatID == "" {
		return
	}
	if !matchesEventTypeFilter(ev.EventType, cfg.TelegramEventTypes) {
		return
	}

	minSec := cfg.TelegramMinIntervalSec
	if minSec <= 0 {
		minSec = defaultTelegramMinSec
	}
	minInterval := time.Duration(minSec) * time.Second

	devKey := ev.DeviceID
	if devKey == "" {
		devKey = ev.Host
	}
	now := b.now()
	if prev, ok := lastSentByDevice[devKey]; ok && now.Sub(prev) < minInterval {
		return
	}

	// If an on-demand snapshot capture is in flight and photos are enabled,
	// wait briefly for it to land in the LRU before deciding sendPhoto vs sendMessage.
	var photo []byte
	if cfg.TelegramIncludePhoto {
		if job.snapReady != nil && !ev.HasSnapshot {
			timer := time.NewTimer(telegramSnapWaitTimeout)
			select {
			case <-job.snapReady:
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			timer.Stop()
		}
		if raw, ok := b.GetSnapshot(ev.ID); ok && len(raw) > 0 {
			photo = raw
		} else if ev.SnapshotB64 != "" {
			if raw, ok := decodeSnapshotB64(ev.SnapshotB64); ok && len(raw) > 0 {
				photo = raw
			}
		}
	}

	if baseURL == "" {
		baseURL = defaultTelegramAPIBase
	}

	caption := formatTelegramMessage(ev)
	reqCtx, cancel := context.WithTimeout(ctx, telegramHTTPTimeout)
	defer cancel()

	var (
		req *http.Request
		err error
	)
	if cfg.TelegramIncludePhoto && len(photo) > 0 {
		req, err = buildTelegramPhotoRequest(reqCtx, baseURL, token, chatID, ev.ID, caption, photo)
	} else {
		req, err = buildTelegramMessageRequest(reqCtx, baseURL, token, chatID, caption)
	}
	if err != nil {
		return
	}

	resp, err := cl.Do(req)
	if err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()

	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		lastSentByDevice[devKey] = now
		// Prune stale rate-limit keys periodically.
		if len(lastSentByDevice) > 500 {
			for k, ts := range lastSentByDevice {
				if now.Sub(ts) > 10*time.Minute {
					delete(lastSentByDevice, k)
				}
			}
		}
		b.mu.Lock()
		b.telegramSent++
		b.mu.Unlock()
	}
}

func formatTelegramMessage(ev Event) string {
	devLabel := ev.DeviceName
	if devLabel == "" {
		devLabel = ev.DeviceID
	}
	if devLabel == "" {
		devLabel = ev.Host
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "<b>[%s]</b> %s", html.EscapeString(strings.ToUpper(ev.EventType)), html.EscapeString(devLabel))
	if ev.Channel > 0 {
		fmt.Fprintf(&sb, " (CH%d)", ev.Channel)
	}
	if ev.Summary != "" {
		fmt.Fprintf(&sb, "\n%s", html.EscapeString(ev.Summary))
	}
	if ev.Vendor != "" || ev.Timestamp != "" {
		fmt.Fprintf(&sb, "\n<i>%s • %s</i>", html.EscapeString(ev.Vendor), html.EscapeString(ev.Timestamp))
	}
	return sb.String()
}

func buildTelegramMessageRequest(ctx context.Context, baseURL, token, chatID, text string) (*http.Request, error) {
	payload, err := json.Marshal(map[string]any{
		"chat_id":    chatID,
		"text":       text,
		"parse_mode": "HTML",
	})
	if err != nil {
		return nil, err
	}
	endpoint := fmt.Sprintf("%s/bot%s/sendMessage", baseURL, token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

func buildTelegramPhotoRequest(ctx context.Context, baseURL, token, chatID, eventID, caption string, photo []byte) (*http.Request, error) {
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)

	if err := mw.WriteField("chat_id", chatID); err != nil {
		return nil, err
	}
	if err := mw.WriteField("caption", caption); err != nil {
		return nil, err
	}
	if err := mw.WriteField("parse_mode", "HTML"); err != nil {
		return nil, err
	}
	filename := "snapshot.jpg"
	if eventID != "" {
		filename = sanitizeTopicSegment(eventID) + ".jpg"
	}
	part, err := mw.CreateFormFile("photo", filename)
	if err != nil {
		return nil, err
	}
	if _, err := part.Write(photo); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}

	endpoint := fmt.Sprintf("%s/bot%s/sendPhoto", baseURL, token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	return req, nil
}
