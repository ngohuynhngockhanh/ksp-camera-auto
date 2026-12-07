package eventbus

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"
)

const (
	defaultWebhookTimeoutSec = 5
	defaultWebhookRetryDelay = 200 * time.Millisecond
	webhookMaxRetries        = 1
)

func (b *Bus) webhookWorkerLoop(ctx context.Context) {
	defer b.sinkWG.Done()
	for {
		ev, ok := b.webhookQueue.Pop(ctx)
		if !ok {
			return
		}
		b.deliverWebhookEvent(ctx, ev)
	}
}

func (b *Bus) deliverWebhookEvent(ctx context.Context, ev Event) {
	if ctx.Err() != nil {
		return
	}
	b.mu.RLock()
	cfg := b.cfg
	cl := b.httpClient
	retryDelay := b.webhookRetryDelay
	b.mu.RUnlock()

	if !cfg.WebhookEnabled {
		return
	}
	targetURL := strings.TrimSpace(cfg.WebhookURL)
	if targetURL == "" {
		return
	}
	if !matchesEventTypeFilter(ev.EventType, cfg.WebhookEventTypes) {
		return
	}

	outEv := ev
	outEv.SnapshotB64 = ""
	outEv.BackgroundB64 = ""
	outEv.SnapshotBytes = nil

	body, err := json.Marshal(outEv)
	if err != nil {
		return
	}

	secret := decryptSecret(cfg.WebhookSecret)
	var signature string
	if secret != "" {
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write(body)
		signature = "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}

	timeoutSec := cfg.WebhookTimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = defaultWebhookTimeoutSec
	}
	attemptTimeout := time.Duration(timeoutSec) * time.Second
	if retryDelay <= 0 {
		retryDelay = defaultWebhookRetryDelay
	}

	for attempt := 0; attempt <= webhookMaxRetries; attempt++ {
		if ctx.Err() != nil {
			return
		}
		reqCtx, cancel := context.WithTimeout(ctx, attemptTimeout)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodPost, targetURL, bytes.NewReader(body))
		if err != nil {
			cancel()
			return
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "kspcam-eventbus/2")
		req.Header.Set("X-Kspcam-Event-ID", outEv.ID)
		req.Header.Set("X-Kspcam-Event-Type", outEv.EventType)
		if signature != "" {
			req.Header.Set("X-Kspcam-Signature", signature)
		}

		resp, doErr := cl.Do(req)
		cancel()
		if doErr == nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			_ = resp.Body.Close()

			if resp.StatusCode >= 200 && resp.StatusCode < 300 {
				b.mu.Lock()
				b.webhookSent++
				b.mu.Unlock()
				return
			}
			// Do not retry permanent 4xx errors (except 429 Too Many Requests).
			if resp.StatusCode >= 400 && resp.StatusCode < 500 && resp.StatusCode != http.StatusTooManyRequests {
				return
			}
		}

		if attempt < webhookMaxRetries {
			timer := time.NewTimer(retryDelay)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}
