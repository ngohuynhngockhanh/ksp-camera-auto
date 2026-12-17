package eventbus

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/eventstore"
)

const (
	telegramPairCodeTTL      = 120 * time.Second
	defaultTelegramPollSec   = 25
	defaultDisarmDuration    = 30 * time.Minute
	maxDisarmDuration        = 24 * time.Hour
	telegramPairCodeAlphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
)

// TelegramBotOptions wires dependencies for the 2-way interactive Telegram Bot.
type TelegramBotOptions struct {
	BotToken              string
	APIBase               string // Default "https://api.telegram.org"; injectable for hermetic httptest
	HTTPClient            *http.Client
	Config                config.TelegramBotConfig
	Inventory             *config.Inventory
	Bus                   *Bus
	EventStore            *eventstore.Store
	SnapshotFetcher       func(ctx context.Context, deviceID string, channel int) ([]byte, error)
	OnAllowedChatsChanged func(chats []string)
	OnAudit               func(actor, action, target string, ok bool, detail string)
	Now                   func() time.Time
	PollTimeoutSec        int // Long-poll timeout passed to getUpdates (default 25s)
}

// TelegramBotStatus is a sanitized runtime snapshot (NEVER includes the bot token).
type TelegramBotStatus struct {
	Enabled          bool     `json:"enabled"`
	Polling          bool     `json:"polling"`
	Running          bool     `json:"running"`
	BotTokenSet      bool     `json:"bot_token_set"`
	Armed            bool     `json:"armed"`
	DisarmedUntil    string   `json:"disarmed_until,omitempty"`
	PairedChats      []string `json:"paired_chats"`
	PairedChatsCount int      `json:"paired_chats_count"`
	QuietHoursStart  string   `json:"quiet_hours_start,omitempty"`
	QuietHoursEnd    string   `json:"quiet_hours_end,omitempty"`
	InQuietHours     bool     `json:"in_quiet_hours"`
	PairCodeActive   bool     `json:"pair_code_active"`
	PairExpiresAt    string   `json:"pair_expires_at,omitempty"`
	LastUpdateID     int64    `json:"last_update_id"`
	CommandsHandled  int64    `json:"commands_handled"`
	CallbacksHandled int64    `json:"callbacks_handled"`
	LastPollError    string   `json:"last_poll_error,omitempty"`
}

// TelegramBot implements 2-way Telegram interaction via Bot API long-polling
// (getUpdates): /pair (120s code), /status, /snap <cam>, /arm, /disarm [30m|1h],
// inline feedback callbacks synced to eventstore, and quiet-hours suppression.
type TelegramBot struct {
	mu            sync.RWMutex
	token         string
	apiBase       string
	httpClient    *http.Client
	cfg           config.TelegramBotConfig
	inv           *config.Inventory
	bus           *Bus
	eventStore    *eventstore.Store
	snapFetcher   func(ctx context.Context, deviceID string, channel int) ([]byte, error)
	onChatsChange func([]string)
	onAudit       func(actor, action, target string, ok bool, detail string)
	nowFn         func() time.Time
	pollTimeout   int

	allowedChats     map[string]struct{}
	pairCode         string
	pairExpiresAt    time.Time
	disarmedUntil    time.Time
	offset           int64
	lastUpdateID     int64
	commandsHandled  int64
	callbacksHandled int64
	lastPollError    string

	running bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewTelegramBot constructs a 2-way Telegram Bot instance. Call Start(ctx) to
// launch background long-polling or PollOnce(ctx) in tests.
func NewTelegramBot(opts TelegramBotOptions) *TelegramBot {
	base := strings.TrimRight(strings.TrimSpace(opts.APIBase), "/")
	if base == "" {
		base = defaultTelegramAPIBase
	}
	pollSec := opts.PollTimeoutSec
	if pollSec < 0 {
		pollSec = 0
	} else if pollSec == 0 && opts.APIBase == "" {
		pollSec = defaultTelegramPollSec
	}
	cl := opts.HTTPClient
	if cl == nil {
		cl = &http.Client{Timeout: time.Duration(pollSec+10) * time.Second}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	chats := make(map[string]struct{}, len(opts.Config.AllowedChatIDs))
	for _, id := range opts.Config.AllowedChatIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			chats[trimmed] = struct{}{}
		}
	}

	return &TelegramBot{
		token:         decryptSecret(opts.BotToken),
		apiBase:       base,
		httpClient:    cl,
		cfg:           opts.Config,
		inv:           opts.Inventory,
		bus:           opts.Bus,
		eventStore:    opts.EventStore,
		snapFetcher:   opts.SnapshotFetcher,
		onChatsChange: opts.OnAllowedChatsChanged,
		onAudit:       opts.OnAudit,
		nowFn:         nowFn,
		pollTimeout:   pollSec,
		allowedChats:  chats,
	}
}

func (tb *TelegramBot) now() time.Time {
	tb.mu.RLock()
	fn := tb.nowFn
	tb.mu.RUnlock()
	if fn != nil {
		return fn()
	}
	return time.Now()
}

// SetConfig updates bot runtime settings and token cleanly.
func (tb *TelegramBot) SetConfig(cfg config.TelegramBotConfig, botToken string) {
	tb.mu.Lock()
	tb.cfg = cfg
	if strings.TrimSpace(botToken) != "" {
		tb.token = decryptSecret(botToken)
	}
	for _, id := range cfg.AllowedChatIDs {
		if trimmed := strings.TrimSpace(id); trimmed != "" {
			tb.allowedChats[trimmed] = struct{}{}
		}
	}
	tb.mu.Unlock()
}

// Start launches the background getUpdates long-polling loop if not already running.
func (tb *TelegramBot) Start(ctx context.Context) {
	tb.mu.Lock()
	if tb.running || !tb.cfg.Enabled || !tb.cfg.Polling || tb.token == "" {
		tb.mu.Unlock()
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	runCtx, cancel := context.WithCancel(ctx)
	tb.cancel = cancel
	tb.running = true
	tb.wg.Add(1)
	tb.mu.Unlock()

	go tb.pollLoop(runCtx)
}

// Stop terminates the background polling loop and waits for exit.
func (tb *TelegramBot) Stop() {
	tb.mu.Lock()
	cancel := tb.cancel
	tb.cancel = nil
	tb.running = false
	tb.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	tb.wg.Wait()
}

func (tb *TelegramBot) pollLoop(ctx context.Context) {
	defer tb.wg.Done()
	defer func() {
		tb.mu.Lock()
		tb.running = false
		tb.mu.Unlock()
	}()

	backoff := 1 * time.Second
	for {
		if ctx.Err() != nil {
			return
		}
		if err := tb.PollOnce(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			tb.mu.Lock()
			tb.lastPollError = tb.scrubTokenLocked(err.Error())
			tb.mu.Unlock()
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
			if backoff < 30*time.Second {
				backoff *= 2
			}
			continue
		}
		backoff = 1 * time.Second
	}
}

func (tb *TelegramBot) scrubTokenLocked(msg string) string {
	if tb.token != "" && strings.Contains(msg, tb.token) {
		return strings.ReplaceAll(msg, tb.token, "***")
	}
	return msg
}

// StartPairing generates a one-time 6-character pairing code valid for 120 seconds.
func (tb *TelegramBot) StartPairing() (string, time.Time) {
	code := generatePairCode(6)
	exp := tb.now().UTC().Add(telegramPairCodeTTL)
	tb.mu.Lock()
	tb.pairCode = code
	tb.pairExpiresAt = exp
	tb.mu.Unlock()
	return code, exp
}

func generatePairCode(length int) string {
	b := make([]byte, length)
	_, _ = rand.Read(b)
	out := make([]byte, length)
	for i := 0; i < length; i++ {
		out[i] = telegramPairCodeAlphabet[int(b[i])%len(telegramPairCodeAlphabet)]
	}
	return string(out)
}

// Arm immediately enables alert delivery (clears any active disarm timer).
func (tb *TelegramBot) Arm() {
	tb.mu.Lock()
	tb.disarmedUntil = time.Time{}
	tb.mu.Unlock()
}

// Disarm pauses alert delivery for dur (default 30m, capped at 24h) and returns the expiry time.
func (tb *TelegramBot) Disarm(dur time.Duration) time.Time {
	if dur <= 0 {
		dur = defaultDisarmDuration
	}
	if dur > maxDisarmDuration {
		dur = maxDisarmDuration
	}
	until := tb.now().UTC().Add(dur)
	tb.mu.Lock()
	tb.disarmedUntil = until
	tb.mu.Unlock()
	return until
}

// ShouldSuppressAlert reports whether outbound alert notifications should be
// suppressed due to an active /disarm timer or configured Quiet Hours.
func (tb *TelegramBot) ShouldSuppressAlert(now time.Time) (bool, string) {
	if now.IsZero() {
		now = tb.now()
	}
	tb.mu.RLock()
	disarmedUntil := tb.disarmedUntil
	qStart := strings.TrimSpace(tb.cfg.QuietHoursStart)
	qEnd := strings.TrimSpace(tb.cfg.QuietHoursEnd)
	tb.mu.RUnlock()

	if !disarmedUntil.IsZero() && now.Before(disarmedUntil) {
		return true, "disarmed"
	}
	if inQuietHoursWindow(now, qStart, qEnd) {
		return true, "quiet_hours"
	}
	return false, ""
}

// inQuietHoursWindow checks whether now's local/wall clock HH:MM falls inside [startHHMM, endHHMM).
// Handles overnight ranges (e.g., 22:00 -> 06:00) as well as same-day ranges (e.g., 12:00 -> 14:00).
func inQuietHoursWindow(now time.Time, startHHMM, endHHMM string) bool {
	sMin, ok1 := parseHHMM(startHHMM)
	eMin, ok2 := parseHHMM(endHHMM)
	if !ok1 || !ok2 || sMin == eMin {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if sMin < eMin {
		return cur >= sMin && cur < eMin
	}
	// Overnight wrap (e.g., 22:00 -> 06:00).
	return cur >= sMin || cur < eMin
}

func parseHHMM(raw string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

// Status returns a sanitized runtime snapshot (zero secrets).
func (tb *TelegramBot) Status() TelegramBotStatus {
	now := tb.now()
	tb.mu.RLock()
	defer tb.mu.RUnlock()

	chats := make([]string, 0, len(tb.allowedChats))
	for id := range tb.allowedChats {
		chats = append(chats, id)
	}
	sort.Strings(chats)

	armed := tb.disarmedUntil.IsZero() || !now.Before(tb.disarmedUntil)
	disarmedStr := ""
	if !armed {
		disarmedStr = tb.disarmedUntil.UTC().Format(time.RFC3339)
	}
	pairActive := tb.pairCode != "" && now.Before(tb.pairExpiresAt)
	pairExpStr := ""
	if pairActive {
		pairExpStr = tb.pairExpiresAt.UTC().Format(time.RFC3339)
	}

	return TelegramBotStatus{
		Enabled:          tb.cfg.Enabled,
		Polling:          tb.cfg.Polling,
		Running:          tb.running,
		BotTokenSet:      tb.token != "",
		Armed:            armed,
		DisarmedUntil:    disarmedStr,
		PairedChats:      chats,
		PairedChatsCount: len(chats),
		QuietHoursStart:  tb.cfg.QuietHoursStart,
		QuietHoursEnd:    tb.cfg.QuietHoursEnd,
		InQuietHours:     inQuietHoursWindow(now, tb.cfg.QuietHoursStart, tb.cfg.QuietHoursEnd),
		PairCodeActive:   pairActive,
		PairExpiresAt:    pairExpStr,
		LastUpdateID:     tb.lastUpdateID,
		CommandsHandled:  tb.commandsHandled,
		CallbacksHandled: tb.callbacksHandled,
		LastPollError:    tb.lastPollError,
	}
}

// NormalizeTelegramFeedback maps Telegram inline button labels onto canonical
// eventstore feedback values ("confirmed", "false_positive", "known_person", "guest").
func NormalizeTelegramFeedback(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "confirmed":
		return "confirmed", true
	case "false_alarm", "false_positive":
		return "false_positive", true
	case "family", "known_person":
		return "known_person", true
	case "guest":
		return "guest", true
	default:
		return "", false
	}
}

// BuildFeedbackReplyMarkup creates the 2x2 Telegram inline_keyboard markup for
// operator verification feedback on a security event alert.
func BuildFeedbackReplyMarkup(eventID string) map[string]any {
	id := strings.TrimSpace(eventID)
	return map[string]any{
		"inline_keyboard": [][]map[string]string{
			{
				{"text": "✅ Xác nhận", "callback_data": "fb:confirmed:" + id},
				{"text": "❌ Báo giả", "callback_data": "fb:false_alarm:" + id},
			},
			{
				{"text": "👨‍👩‍👧 Gia đình", "callback_data": "fb:family:" + id},
				{"text": "🙋 Khách", "callback_data": "fb:guest:" + id},
			},
		},
	}
}

// Telegram Bot API JSON envelopes for getUpdates.
type tgGetUpdatesResp struct {
	OK          bool       `json:"ok"`
	Description string     `json:"description,omitempty"`
	Result      []tgUpdate `json:"result"`
}

type tgUpdate struct {
	UpdateID      int64            `json:"update_id"`
	Message       *tgMessage       `json:"message,omitempty"`
	CallbackQuery *tgCallbackQuery `json:"callback_query,omitempty"`
}

type tgMessage struct {
	MessageID int64  `json:"message_id"`
	Chat      tgChat `json:"chat"`
	From      tgUser `json:"from"`
	Text      string `json:"text"`
}

type tgChat struct {
	ID int64 `json:"id"`
}

type tgUser struct {
	ID       int64  `json:"id"`
	Username string `json:"username,omitempty"`
}

type tgCallbackQuery struct {
	ID      string     `json:"id"`
	From    tgUser     `json:"from"`
	Message *tgMessage `json:"message,omitempty"`
	Data    string     `json:"data"`
}

// PollOnce executes one getUpdates request and processes all returned updates.
func (tb *TelegramBot) PollOnce(ctx context.Context) error {
	tb.mu.RLock()
	token := tb.token
	base := tb.apiBase
	offset := tb.offset
	timeoutSec := tb.pollTimeout
	cl := tb.httpClient
	tb.mu.RUnlock()

	if token == "" {
		return errors.New("telegram bot token is empty")
	}

	q := url.Values{}
	if offset > 0 {
		q.Set("offset", strconv.FormatInt(offset, 10))
	}
	q.Set("timeout", strconv.Itoa(timeoutSec))
	q.Set("allowed_updates", `["message","callback_query"]`)

	endpoint := fmt.Sprintf("%s/bot%s/getUpdates?%s", base, token, q.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return err
	}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	_ = resp.Body.Close()
	if readErr != nil {
		return readErr
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("telegram getUpdates HTTP %d", resp.StatusCode)
	}

	var parsed tgGetUpdatesResp
	if err := json.Unmarshal(body, &parsed); err != nil {
		return fmt.Errorf("decode getUpdates: %w", err)
	}
	if !parsed.OK {
		return fmt.Errorf("telegram api error: %s", parsed.Description)
	}

	for _, upd := range parsed.Result {
		tb.mu.Lock()
		if upd.UpdateID >= tb.offset {
			tb.offset = upd.UpdateID + 1
			tb.lastUpdateID = upd.UpdateID
		}
		tb.lastPollError = ""
		tb.mu.Unlock()

		if upd.Message != nil {
			tb.handleMessage(ctx, upd.Message)
		}
		if upd.CallbackQuery != nil {
			tb.handleCallbackQuery(ctx, upd.CallbackQuery)
		}
	}
	return nil
}

func (tb *TelegramBot) isChatAllowed(chatID string) bool {
	tb.mu.RLock()
	defer tb.mu.RUnlock()
	_, ok := tb.allowedChats[strings.TrimSpace(chatID)]
	return ok
}

func (tb *TelegramBot) audit(actor, action, target string, ok bool, detail string) {
	tb.mu.RLock()
	fn := tb.onAudit
	tb.mu.RUnlock()
	if fn != nil {
		fn(actor, action, target, ok, detail)
	}
}

func (tb *TelegramBot) handleMessage(ctx context.Context, msg *tgMessage) {
	text := strings.TrimSpace(msg.Text)
	if text == "" || !strings.HasPrefix(text, "/") {
		return
	}
	chatID := strconv.FormatInt(msg.Chat.ID, 10)
	fields := strings.Fields(text)
	cmd := strings.ToLower(fields[0])
	if at := strings.IndexByte(cmd, '@'); at >= 0 {
		cmd = cmd[:at]
	}
	args := fields[1:]

	// /pair is the ONLY command allowed from an unpaired chat.
	if cmd == "/pair" {
		tb.handlePairCommand(ctx, chatID, args)
		return
	}
	if !tb.isChatAllowed(chatID) {
		tb.audit("telegram:"+chatID, "telegram.unauthorized", cmd, false, "unpaired chat")
		_ = tb.sendText(ctx, chatID, "⛔ Chat chưa được ghép đôi. Vui lòng tạo mã trong kspcam và gửi <code>/pair &lt;MÃ&gt;</code> trong vòng 120 giây.")
		return
	}

	tb.mu.Lock()
	tb.commandsHandled++
	tb.mu.Unlock()

	switch cmd {
	case "/status":
		tb.handleStatusCommand(ctx, chatID)
	case "/snap":
		tb.handleSnapCommand(ctx, chatID, strings.TrimSpace(strings.Join(args, " ")))
	case "/arm":
		tb.Arm()
		tb.audit("telegram:"+chatID, "telegram.arm", "alerts", true, "armed")
		_ = tb.sendText(ctx, chatID, "🛡️ <b>Đã bật cảnh báo (ARM)</b>. Hệ thống sẽ gửi thông báo sự kiện bình thường.")
	case "/disarm":
		tb.handleDisarmCommand(ctx, chatID, args)
	case "/start", "/help":
		_ = tb.sendText(ctx, chatID,
			"<b>Lệnh điều khiển kspcam Bot:</b>\n"+
				"• <code>/status</code> — Xem trạng thái hệ thống\n"+
				"• <code>/snap &lt;camera&gt;</code> — Chụp ảnh trực tiếp từ camera\n"+
				"• <code>/arm</code> — Bật lại cảnh báo ngay\n"+
				"• <code>/disarm [30m|1h]</code> — Tạm tắt cảnh báo theo thời gian\n"+
				"• <code>/pair &lt;MÃ&gt;</code> — Ghép đôi chat mới (hiệu lực 120 giây)")
	default:
		_ = tb.sendText(ctx, chatID, "Lệnh không hợp lệ. Gửi <code>/help</code> để xem danh sách lệnh.")
	}
}

func (tb *TelegramBot) handlePairCommand(ctx context.Context, chatID string, args []string) {
	if len(args) == 0 {
		_ = tb.sendText(ctx, chatID, "Vui lòng nhập mã ghép đôi: <code>/pair &lt;MÃ&gt;</code>")
		return
	}
	submitted := strings.ToUpper(strings.TrimSpace(args[0]))
	now := tb.now()

	tb.mu.Lock()
	expected := tb.pairCode
	expires := tb.pairExpiresAt
	valid := expected != "" && now.Before(expires) && subtle.ConstantTimeCompare([]byte(submitted), []byte(expected)) == 1
	var updatedChats []string
	var onChange func([]string)
	if valid {
		tb.pairCode = ""
		tb.pairExpiresAt = time.Time{}
		tb.allowedChats[chatID] = struct{}{}
		tb.commandsHandled++
		updatedChats = make([]string, 0, len(tb.allowedChats))
		for id := range tb.allowedChats {
			updatedChats = append(updatedChats, id)
		}
		sort.Strings(updatedChats)
		onChange = tb.onChatsChange
	}
	tb.mu.Unlock()

	if !valid {
		tb.audit("telegram:"+chatID, "telegram.pair", chatID, false, "invalid or expired pair code")
		_ = tb.sendText(ctx, chatID, "❌ Mã ghép đôi không đúng hoặc đã hết hạn (120 giây).")
		return
	}
	if onChange != nil {
		onChange(updatedChats)
	}
	tb.audit("telegram:"+chatID, "telegram.pair", chatID, true, "chat paired")
	_ = tb.sendText(ctx, chatID, fmt.Sprintf("✅ <b>Ghép đôi thành công!</b> Chat ID <code>%s</code> đã được cấp quyền điều khiển kspcam.", html.EscapeString(chatID)))
}

func (tb *TelegramBot) handleStatusCommand(ctx context.Context, chatID string) {
	st := tb.Status()
	camCount := 0
	if tb.inv != nil {
		camCount = len(tb.inv.List())
	}
	armLabel := "🛡️ Đang bật (ARMED)"
	if !st.Armed {
		armLabel = "🔕 Tạm tắt tới " + st.DisarmedUntil
	}
	quietLabel := "Không bật"
	if st.QuietHoursStart != "" && st.QuietHoursEnd != "" {
		quietLabel = fmt.Sprintf("%s - %s", st.QuietHoursStart, st.QuietHoursEnd)
		if st.InQuietHours {
			quietLabel += " (đang trong giờ yên lặng)"
		}
	}

	var sb strings.Builder
	fmt.Fprintf(&sb, "<b>📊 Trạng thái kspcam</b>\n")
	fmt.Fprintf(&sb, "• Cảnh báo: %s\n", html.EscapeString(armLabel))
	fmt.Fprintf(&sb, "• Giờ yên lặng: %s\n", html.EscapeString(quietLabel))
	fmt.Fprintf(&sb, "• Camera trong kho: <b>%d</b>\n", camCount)
	if tb.bus != nil {
		bs := tb.bus.Status()
		conn := 0
		for _, c := range bs.Collectors {
			if c.Connected {
				conn++
			}
		}
		fmt.Fprintf(&sb, "• Bộ thu sự kiện: <b>%d/%d</b> kết nối (%d sự kiện)\n", conn, len(bs.Collectors), bs.TotalEvents)
	}
	fmt.Fprintf(&sb, "• Chat đã ghép đôi: <b>%d</b>", st.PairedChatsCount)
	_ = tb.sendText(ctx, chatID, sb.String())
}

func (tb *TelegramBot) handleSnapCommand(ctx context.Context, chatID, query string) {
	if query == "" {
		_ = tb.sendText(ctx, chatID, "Cú pháp: <code>/snap &lt;tên hoặc ID camera&gt;</code>")
		return
	}
	dev, ok := tb.findCamera(query)
	if !ok {
		_ = tb.sendText(ctx, chatID, fmt.Sprintf("❌ Không tìm thấy camera khớp với <code>%s</code>.", html.EscapeString(query)))
		return
	}
	tb.mu.RLock()
	fetcher := tb.snapFetcher
	tb.mu.RUnlock()
	if fetcher == nil {
		_ = tb.sendText(ctx, chatID, "⚠️ Chức năng chụp ảnh trực tiếp chưa được kết nối.")
		return
	}
	img, err := fetcher(ctx, dev.ID, 0)
	if err != nil || len(img) == 0 {
		errMsg := "không nhận được dữ liệu JPEG"
		if err != nil {
			errMsg = err.Error()
		}
		_ = tb.sendText(ctx, chatID, fmt.Sprintf("❌ Lỗi chụp ảnh từ <b>%s</b>: %s", html.EscapeString(dev.ID), html.EscapeString(errMsg)))
		return
	}
	label := dev.Name
	if label == "" {
		label = dev.ID
	}
	caption := fmt.Sprintf("📷 <b>%s</b> (<code>%s</code>)\n<i>%s</i>",
		html.EscapeString(label), html.EscapeString(dev.ID), tb.now().UTC().Format(time.RFC3339))
	if err := tb.sendPhoto(ctx, chatID, dev.ID, caption, img); err != nil {
		_ = tb.sendText(ctx, chatID, "❌ Gửi ảnh thất bại: "+html.EscapeString(err.Error()))
		return
	}
	tb.audit("telegram:"+chatID, "telegram.snap", dev.ID, true, "snapshot sent")
}

func (tb *TelegramBot) findCamera(query string) (config.Device, bool) {
	if tb.inv == nil {
		return config.Device{}, false
	}
	if d, ok := tb.inv.Get(query); ok {
		return d, true
	}
	qLower := strings.ToLower(strings.TrimSpace(query))
	qFold := eventstore.FoldVietnamese(query)
	devs := tb.inv.List()
	// Pass 1: exact name or ID case-insensitive match.
	for _, d := range devs {
		if strings.EqualFold(d.ID, query) || strings.EqualFold(d.Name, query) {
			return d, true
		}
	}
	// Pass 2: folded substring match.
	for _, d := range devs {
		if strings.Contains(strings.ToLower(d.ID), qLower) ||
			strings.Contains(eventstore.FoldVietnamese(d.Name), qFold) {
			return d, true
		}
	}
	return config.Device{}, false
}

func (tb *TelegramBot) handleDisarmCommand(ctx context.Context, chatID string, args []string) {
	dur := defaultDisarmDuration
	if len(args) > 0 {
		parsed, err := time.ParseDuration(strings.ToLower(strings.TrimSpace(args[0])))
		if err != nil || parsed <= 0 {
			_ = tb.sendText(ctx, chatID, "❌ Thời lượng không hợp lệ. Ví dụ: <code>/disarm 30m</code> hoặc <code>/disarm 1h</code>.")
			return
		}
		dur = parsed
	}
	until := tb.Disarm(dur)
	tb.audit("telegram:"+chatID, "telegram.disarm", "alerts", true, "until="+until.Format(time.RFC3339))
	_ = tb.sendText(ctx, chatID, fmt.Sprintf("🔕 <b>Đã tạm tắt cảnh báo</b> đến <code>%s</code>. Gửi <code>/arm</code> để bật lại ngay.", until.Format(time.RFC3339)))
}

func (tb *TelegramBot) handleCallbackQuery(ctx context.Context, cb *tgCallbackQuery) {
	chatID := ""
	if cb.Message != nil && cb.Message.Chat.ID != 0 {
		chatID = strconv.FormatInt(cb.Message.Chat.ID, 10)
	} else if cb.From.ID != 0 {
		chatID = strconv.FormatInt(cb.From.ID, 10)
	}
	if !tb.isChatAllowed(chatID) {
		_ = tb.answerCallback(ctx, cb.ID, "⛔ Chat chưa được cấp quyền.")
		return
	}

	// Expected formats: "fb:<label>:<eventID>" or "feedback:<label>:<eventID>"
	parts := strings.SplitN(strings.TrimSpace(cb.Data), ":", 3)
	if len(parts) != 3 || (parts[0] != "fb" && parts[0] != "feedback") {
		_ = tb.answerCallback(ctx, cb.ID, "Dữ liệu nút không hợp lệ.")
		return
	}
	rawLabel := parts[1]
	eventID := strings.TrimSpace(parts[2])
	canon, ok := NormalizeTelegramFeedback(rawLabel)
	if !ok || eventID == "" {
		_ = tb.answerCallback(ctx, cb.ID, "Nhãn phản hồi không hợp lệ.")
		return
	}

	tb.mu.Lock()
	tb.callbacksHandled++
	st := tb.eventStore
	tb.mu.Unlock()

	if st == nil {
		_ = tb.answerCallback(ctx, cb.ID, "Kho sự kiện SQLite chưa bật.")
		return
	}
	actor := "telegram:" + chatID
	if _, err := st.UpdateEventFeedback(ctx, eventID, canon, actor); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			_ = tb.answerCallback(ctx, cb.ID, "Không tìm thấy sự kiện.")
			return
		}
		_ = tb.answerCallback(ctx, cb.ID, "Lỗi lưu phản hồi.")
		return
	}
	tb.audit(actor, "event.feedback", eventID, true, "feedback="+canon)
	_ = tb.answerCallback(ctx, cb.ID, "✅ Đã đánh dấu: "+canon)
}

func (tb *TelegramBot) sendText(ctx context.Context, chatID, htmlText string) error {
	tb.mu.RLock()
	token := tb.token
	base := tb.apiBase
	cl := tb.httpClient
	tb.mu.RUnlock()

	req, err := buildTelegramMessageRequest(ctx, base, token, chatID, htmlText)
	if err != nil {
		return err
	}
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("telegram sendMessage HTTP %d", resp.StatusCode)
	}
	return nil
}

func (tb *TelegramBot) sendPhoto(ctx context.Context, chatID, deviceID, caption string, photo []byte) error {
	tb.mu.RLock()
	token := tb.token
	base := tb.apiBase
	cl := tb.httpClient
	tb.mu.RUnlock()

	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("chat_id", chatID)
	_ = mw.WriteField("caption", caption)
	_ = mw.WriteField("parse_mode", "HTML")
	part, err := mw.CreateFormFile("photo", sanitizeTopicSegment(deviceID)+".jpg")
	if err != nil {
		return err
	}
	if _, err := part.Write(photo); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}

	endpoint := fmt.Sprintf("%s/bot%s/sendPhoto", base, token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("telegram sendPhoto HTTP %d", resp.StatusCode)
	}
	return nil
}

func (tb *TelegramBot) answerCallback(ctx context.Context, callbackID, text string) error {
	tb.mu.RLock()
	token := tb.token
	base := tb.apiBase
	cl := tb.httpClient
	tb.mu.RUnlock()

	payload, err := json.Marshal(map[string]any{
		"callback_query_id": callbackID,
		"text":              text,
	})
	if err != nil {
		return err
	}
	endpoint := fmt.Sprintf("%s/bot%s/answerCallbackQuery", base, token)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := cl.Do(req)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	return nil
}
