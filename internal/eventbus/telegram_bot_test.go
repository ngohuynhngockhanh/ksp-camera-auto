package eventbus

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

type fakeTelegramAPI struct {
	mu           sync.Mutex
	updatesQueue []tgUpdate
	sentMessages []map[string]any
	sentPhotos   int
	cbAnswers    []map[string]any
}

func (f *fakeTelegramAPI) enqueue(upds ...tgUpdate) {
	f.mu.Lock()
	f.updatesQueue = append(f.updatesQueue, upds...)
	f.mu.Unlock()
}

func (f *fakeTelegramAPI) handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		switch {
		case strings.HasSuffix(path, "/getUpdates"):
			f.mu.Lock()
			out := append([]tgUpdate(nil), f.updatesQueue...)
			f.updatesQueue = nil
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(tgGetUpdatesResp{OK: true, Result: out})

		case strings.HasSuffix(path, "/sendMessage"):
			raw, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			f.mu.Lock()
			f.sentMessages = append(f.sentMessages, m)
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))

		case strings.HasSuffix(path, "/sendPhoto"):
			_, _ = io.ReadAll(r.Body)
			f.mu.Lock()
			f.sentPhotos++
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"result":{}}`))

		case strings.HasSuffix(path, "/answerCallbackQuery"):
			raw, _ := io.ReadAll(r.Body)
			var m map[string]any
			_ = json.Unmarshal(raw, &m)
			f.mu.Lock()
			f.cbAnswers = append(f.cbAnswers, m)
			f.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"ok":true,"result":true}`))

		default:
			http.NotFound(w, r)
		}
	})
}

func TestTelegramBot_PairStatusSnapArmDisarmCallbacksAndQuietHours(t *testing.T) {
	dir := t.TempDir()
	inv, err := config.LoadInventory(filepath.Join(dir, "cameras.yaml"))
	if err != nil {
		t.Fatalf("load inventory: %v", err)
	}
	_ = inv.Upsert(config.Device{
		ID:     "cam-san-1",
		Name:   "Sân Trước Đèn",
		Vendor: config.VendorDahua,
		Host:   "192.168.1.40",
		Port:   37777,
	})

	st, err := eventstore.Open(filepath.Join(dir, "kspcam.sqlite"), eventstore.Options{})
	if err != nil {
		t.Fatalf("open eventstore: %v", err)
	}
	defer st.Close()

	ctx := context.Background()
	for _, id := range []string{"ev-cb-1", "ev-cb-2", "ev-cb-3", "ev-cb-4"} {
		if err := st.InsertEvent(ctx, eventstore.StoredEvent{
			ID:        id,
			DeviceID:  "cam-san-1",
			EventType: "human",
			Summary:   "Test event " + id,
			TSUnix:    time.Now().Unix(),
		}); err != nil {
			t.Fatalf("insert event %s: %v", id, err)
		}
	}

	fake := &fakeTelegramAPI{}
	ts := httptest.NewServer(fake.handler())
	defer ts.Close()

	clockMu := sync.Mutex{}
	nowVal := time.Date(2026, 12, 17, 15, 0, 0, 0, time.UTC)
	getNow := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return nowVal
	}
	setNow := func(tm time.Time) {
		clockMu.Lock()
		nowVal = tm
		clockMu.Unlock()
	}

	var pairedPersist []string
	bot := NewTelegramBot(TelegramBotOptions{
		BotToken: "123456:FAKE_TEST_BOT_TOKEN_SECRET",
		APIBase:  ts.URL,
		Config: config.TelegramBotConfig{
			Enabled:         true,
			Polling:         true,
			QuietHoursStart: "22:00",
			QuietHoursEnd:   "06:00",
		},
		Inventory:  inv,
		EventStore: st,
		SnapshotFetcher: func(_ context.Context, deviceID string, _ int) ([]byte, error) {
			if deviceID != "cam-san-1" {
				return nil, context.DeadlineExceeded
			}
			return []byte{0xFF, 0xD8, 0xFF, 0xD9}, nil
		},
		OnAllowedChatsChanged: func(chats []string) {
			pairedPersist = append([]string(nil), chats...)
		},
		Now:            getNow,
		PollTimeoutSec: 0,
	})

	// 1. Unauthorized chat cannot run /status before pairing.
	fake.enqueue(tgUpdate{
		UpdateID: 1,
		Message:  &tgMessage{Chat: tgChat{ID: 999001}, Text: "/status"},
	})
	if err := bot.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce #1: %v", err)
	}
	if len(fake.sentMessages) != 1 || !strings.Contains(fake.sentMessages[0]["text"].(string), "chưa được ghép đôi") {
		t.Fatalf("expected unauthorized rejection message, got %+v", fake.sentMessages)
	}

	// 2. Expired pair code (after 121s) is rejected.
	expiredCode, _ := bot.StartPairing()
	setNow(getNow().Add(121 * time.Second))
	fake.enqueue(tgUpdate{
		UpdateID: 2,
		Message:  &tgMessage{Chat: tgChat{ID: 999001}, Text: "/pair " + expiredCode},
	})
	if err := bot.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce #2: %v", err)
	}
	if bot.Status().PairedChatsCount != 0 {
		t.Fatalf("expired pair code must NOT pair chat")
	}

	// 3. Valid pair code within 120s succeeds and persists chat ID.
	pairCode, _ := bot.StartPairing()
	setNow(getNow().Add(30 * time.Second))
	fake.enqueue(tgUpdate{
		UpdateID: 3,
		Message:  &tgMessage{Chat: tgChat{ID: 999001}, Text: "/pair " + pairCode},
	})
	if err := bot.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce #3: %v", err)
	}
	if bot.Status().PairedChatsCount != 1 || len(pairedPersist) != 1 || pairedPersist[0] != "999001" {
		t.Fatalf("expected chat 999001 paired, status=%+v persisted=%v", bot.Status(), pairedPersist)
	}

	// 4. /status, /snap (Vietnamese folded name match!), /disarm 1h, /arm
	fake.enqueue(
		tgUpdate{UpdateID: 4, Message: &tgMessage{Chat: tgChat{ID: 999001}, Text: "/status"}},
		tgUpdate{UpdateID: 5, Message: &tgMessage{Chat: tgChat{ID: 999001}, Text: "/snap san truoc den"}},
		tgUpdate{UpdateID: 6, Message: &tgMessage{Chat: tgChat{ID: 999001}, Text: "/disarm 1h"}},
	)
	if err := bot.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce #4: %v", err)
	}
	if fake.sentPhotos != 1 {
		t.Fatalf("expected 1 snapshot photo sent via /snap, got %d", fake.sentPhotos)
	}
	if suppressed, reason := bot.ShouldSuppressAlert(getNow()); !suppressed || reason != "disarmed" {
		t.Fatalf("expected suppressed=true reason=disarmed after /disarm 1h, got (%v, %q)", suppressed, reason)
	}

	// /arm re-arms immediately.
	fake.enqueue(tgUpdate{UpdateID: 7, Message: &tgMessage{Chat: tgChat{ID: 999001}, Text: "/arm"}})
	if err := bot.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce #5: %v", err)
	}
	if suppressed, _ := bot.ShouldSuppressAlert(getNow()); suppressed {
		t.Fatalf("expected armed (not suppressed) after /arm")
	}

	// 5. Quiet hours overnight window (22:00 -> 06:00).
	if sup, reason := bot.ShouldSuppressAlert(time.Date(2026, 12, 17, 23, 30, 0, 0, time.UTC)); !sup || reason != "quiet_hours" {
		t.Fatalf("expected 23:30 inside quiet hours 22:00-06:00, got (%v, %q)", sup, reason)
	}
	if sup, reason := bot.ShouldSuppressAlert(time.Date(2026, 12, 18, 3, 15, 0, 0, time.UTC)); !sup || reason != "quiet_hours" {
		t.Fatalf("expected 03:15 inside quiet hours 22:00-06:00, got (%v, %q)", sup, reason)
	}
	if sup, _ := bot.ShouldSuppressAlert(time.Date(2026, 12, 18, 8, 0, 0, 0, time.UTC)); sup {
		t.Fatalf("expected 08:00 outside quiet hours 22:00-06:00")
	}

	// 6. All 4 inline feedback callback buttons sync back to eventstore!
	markup := BuildFeedbackReplyMarkup("ev-cb-1")
	if kb, ok := markup["inline_keyboard"].([][]map[string]string); !ok || len(kb) != 2 {
		t.Fatalf("unexpected reply markup: %+v", markup)
	}
	fake.enqueue(
		tgUpdate{UpdateID: 8, CallbackQuery: &tgCallbackQuery{ID: "cb1", Message: &tgMessage{Chat: tgChat{ID: 999001}}, Data: "fb:confirmed:ev-cb-1"}},
		tgUpdate{UpdateID: 9, CallbackQuery: &tgCallbackQuery{ID: "cb2", Message: &tgMessage{Chat: tgChat{ID: 999001}}, Data: "fb:false_alarm:ev-cb-2"}},
		tgUpdate{UpdateID: 10, CallbackQuery: &tgCallbackQuery{ID: "cb3", Message: &tgMessage{Chat: tgChat{ID: 999001}}, Data: "fb:family:ev-cb-3"}},
		tgUpdate{UpdateID: 11, CallbackQuery: &tgCallbackQuery{ID: "cb4", Message: &tgMessage{Chat: tgChat{ID: 999001}}, Data: "fb:guest:ev-cb-4"}},
	)
	if err := bot.PollOnce(ctx); err != nil {
		t.Fatalf("PollOnce callbacks: %v", err)
	}

	expectedFB := map[string]string{
		"ev-cb-1": "confirmed",
		"ev-cb-2": "false_positive",
		"ev-cb-3": "known_person",
		"ev-cb-4": "guest",
	}
	for id, want := range expectedFB {
		ev, err := st.GetEvent(ctx, id)
		if err != nil {
			t.Fatalf("GetEvent(%s): %v", id, err)
		}
		if ev.Feedback != want || ev.FeedbackBy != "telegram:999001" {
			t.Fatalf("event %s feedback=(%q, %q), want (%q, telegram:999001)", id, ev.Feedback, ev.FeedbackBy, want)
		}
	}

	// 7. Verify zero bot token leak in Status JSON!
	stJSON, _ := json.Marshal(bot.Status())
	if strings.Contains(string(stJSON), "FAKE_TEST_BOT_TOKEN_SECRET") {
		t.Fatalf("bot token leaked in TelegramBotStatus JSON!")
	}
}
