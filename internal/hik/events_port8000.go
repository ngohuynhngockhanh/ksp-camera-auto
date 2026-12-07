package hik

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/hik8000"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/proxy"
)

// AlertEvent re-exports isapi.AlertEvent so callers in internal/eventbus need
// not import both hik and isapi directly for HTTP alertStream events.
type AlertEvent = isapi.AlertEvent

// SubscribeAlertStream streams real-time ISAPI EventNotificationAlert messages
// over HTTP(S) Digest from /ISAPI/Event/notification/alertStream.
func (c *Client) SubscribeAlertStream(ctx context.Context, emit func(AlertEvent)) error {
	return c.isapi.SubscribeAlertStream(ctx, emit)
}

// ConfigureHttpHost updates /ISAPI/Event/notification/httpHosts via lossless
// Read-Modify-Write for 1-click Hikvision webhook provisioning.
func (c *Client) ConfigureHttpHost(ctx context.Context, host string, port int, path string, protocol string) error {
	return c.isapi.ConfigureHttpHost(ctx, host, port, path, protocol)
}

// Hikvision Port 8000 / TLS 8443 binary alarm command & push message opcodes
// (verified against HCNetSDK v6.1.9.4 HCNetSDK.h).
const (
	CmdSetupAlarmChan    uint32 = 0x00111000 // NET_DVR_SetupAlarmChan
	CmdSetupAlarmChanV41 uint32 = 0x00111010 // NET_DVR_SetupAlarmChan_V41

	CommAlarm               uint32 = 0x1100 // NET_DVR_ALARMINFO
	CommAlarmRule           uint32 = 0x1102 // NET_VCA_RULE_ALARM
	CommAlarmFace           uint32 = 0x1106 // COMM_ALARM_FACE
	CommAlarmV30            uint32 = 0x4000 // NET_DVR_ALARMINFO_V30
	CommAlarmV40            uint32 = 0x4007 // NET_DVR_ALARMINFO_V40
	CommAlarmFaceDetection  uint32 = 0x4010 // COMM_ALARM_FACE_DETECTION
	CommAlarmSubscribeEvent uint32 = 0x6012 // COMM_ALARM_SUBSCRIBE_EVENT
)

const (
	p8kCmdLogin     uint32 = 0x00010000
	p8kCmdLogout    uint32 = 0x00010100
	p8kCmdKeepAlive uint32 = 0x00010200

	p8kSDKVersion   uint32 = 0x05013d4b
	p8kDevVerStep1  uint32 = 0x020220ce
	p8kDevVerV30    uint32 = 0x0300209c
	p8kIfVerLegacy  byte   = 0x5a
	p8kIfVerModern  byte   = 0x63
	p8kLoginFlags1K byte   = 0x67
	p8kLoginFlags2K byte   = 0x6F
	p8kMaxPayload          = 4 << 20

	defaultPort8000KeepAlive = 25 * time.Second
)

var p8kDefaultCheckSumKey = [16]byte{'D', 'V', 'R', 'S', 'D', 'K', 'C', 'H', 'E', 'C', 'K', 'S', 'U', 'M', '0', '0'}

// Port8000AlarmOptions configures a pure-Go (CGO_ENABLED=0) Hikvision/EZVIZ
// Port 8000 / TLS 8443 binary alarm subscription session.
type Port8000AlarmOptions struct {
	Host              string
	Port              int              // Plain TCP port (defaults to 8000)
	TLSPort           int              // SDK-over-TLS port (defaults to 8443)
	UseTLS            bool             // Force SDK-over-TLS
	AutoTLS           bool             // Try plain TCP first, fallback to TLS on transport failure
	Username          string           // Device username (e.g. "admin")
	Password          string           // Device password (never logged)
	Timeout           time.Duration    // Dial/handshake timeout (defaults to 8s)
	KeepAliveInterval time.Duration    // Short-link 0x10200 keepalive interval (defaults to 25s)
	ClientMAC         *[6]byte         // Optional deterministic client MAC
	DialFunc          hik8000.DialFunc // Optional custom dialer (proxy/tunnel/tests)
}

// Port8000AlarmEvent represents one decoded binary alarm message pushed by a
// Hikvision or EZVIZ device over the Port 8000 / TLS 8443 alarm channel.
type Port8000AlarmEvent struct {
	Command     uint32    `json:"command"`               // e.g. 0x1100, 0x4000, 0x4007, 0x1102
	AlarmType   uint32    `json:"alarmType"`             // HCNetSDK dwAlarmType or VCA event code
	EventType   string    `json:"eventType"`             // Normalized Hikvision event name (e.g. "VMD", "videoloss", "linedetection")
	ChannelID   int       `json:"channelID"`             // 1-based channel ID (0 if system/disk/IO-only)
	DiskNumber  int       `json:"diskNumber,omitempty"`  // 1-based disk index for disk alarms
	InputNumber int       `json:"inputNumber,omitempty"` // 1-based alarm input port for sensor alarms
	RuleName    string    `json:"ruleName,omitempty"`    // VCA rule name for 0x1102 alarms
	Time        time.Time `json:"time"`
	RawPayload  []byte    `json:"-"`
}

type port8000ReadyKey struct{}

// WithPort8000AlarmReady attaches an optional callback invoked by
// SubscribePort8000Alarms only after login and NET_DVR_SetupAlarmChan succeed.
func WithPort8000AlarmReady(ctx context.Context, fn func()) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if fn == nil {
		return ctx
	}
	return context.WithValue(ctx, port8000ReadyKey{}, fn)
}

func firePort8000AlarmReady(ctx context.Context) {
	if ctx == nil {
		return
	}
	if fn, ok := ctx.Value(port8000ReadyKey{}).(func()); ok && fn != nil {
		fn()
	}
}

// SubscribePort8000Alarms connects to a Hikvision/EZVIZ camera on Port 8000
// (or SDK-over-TLS 8443), authenticates via the pure-Go 2-step RSA + Salted
// SHA-256 + HMAC login handshake, opens a persistent binary alarm channel via
// NET_DVR_SetupAlarmChan_V41 (0x111010) with automatic fallback to
// NET_DVR_SetupAlarmChan (0x111000), parses pushed alarm messages
// (0x1100 / 0x4000 / 0x4007 / 0x1102 / 0x1106 / 0x4010 / 0x6012), maintains
// the session with periodic 0x10200 keepalives, and cleanly logs out on ctx
// cancellation.
func SubscribePort8000Alarms(ctx context.Context, opts Port8000AlarmOptions, emit func(Port8000AlarmEvent)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	host := strings.TrimSpace(opts.Host)
	if host == "" {
		return errors.New("hik port8000: host is required")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = hik8000.DefaultTimeout
	}
	kaInterval := opts.KeepAliveInterval
	if kaInterval <= 0 {
		kaInterval = defaultPort8000KeepAlive
	}
	plainPort := opts.Port
	if plainPort <= 0 {
		plainPort = hik8000.DefaultPort
	}
	tlsPort := opts.TLSPort
	if tlsPort <= 0 {
		if opts.UseTLS && opts.Port > 0 {
			tlsPort = opts.Port
		} else {
			tlsPort = hik8000.DefaultTLSPort
		}
	}

	dialFn := opts.DialFunc
	if dialFn == nil {
		dialFn = hik8000.WrapDialContext(proxy.DialContextWithTimeoutFunc(timeout))
	}

	sess, err := p8kLogin(ctx, host, plainPort, tlsPort, opts.UseTLS, opts.AutoTLS, opts.Username, opts.Password, timeout, opts.ClientMAC, dialFn)
	if err != nil {
		return err
	}
	defer func() {
		logoutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = sess.doShortCommand(logoutCtx, p8kCmdLogout, nil)
	}()

	alarmConn, err := sess.openAlarmChannel(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = alarmConn.Close() }()
	firePort8000AlarmReady(ctx)

	// Periodic short-link 0x10200 keepalive keeps the device userID alive while
	// alarmConn blocks waiting for unsolicited alarm push frames.
	kaStop := make(chan struct{})
	kaDone := make(chan struct{})
	go func() {
		defer close(kaDone)
		ticker := time.NewTicker(kaInterval)
		defer ticker.Stop()
		for {
			select {
			case <-kaStop:
				return
			case <-ctx.Done():
				return
			case <-ticker.C:
				kaCtx, cancel := context.WithTimeout(ctx, timeout)
				_ = sess.doShortCommand(kaCtx, p8kCmdKeepAlive, nil)
				cancel()
			}
		}
	}()
	defer func() {
		close(kaStop)
		<-kaDone
	}()

	stopCancel := p8kBindCancel(ctx, func() {
		_ = alarmConn.SetReadDeadline(time.Now())
	})
	defer stopCancel()

	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		rf, rerr := p8kReadFrame(ctx, alarmConn, time.Time{}, p8kMaxPayload)
		if rerr != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return fmt.Errorf("hik port8000 alarm read: %w", rerr)
		}
		if (rf.Flags&0x01000000) != 0 && len(rf.Payload) > 0 {
			p8kDecryptECBInPlace(rf.Payload, sess.sessionKey)
		}
		if len(rf.Payload) == 0 {
			continue
		}
		// Unsolicited alarm pushes carry the COMM_* command code in RawStatus
		// (header[8:12]) or CheckSum (header[4:8]) depending on firmware gen.
		alarmCmd := resolveAlarmCommand(rf.RawStatus, rf.CheckSum, rf.Flags)
		events, perr := ParsePort8000AlarmPacket(alarmCmd, rf.Payload)
		if perr != nil {
			continue
		}
		if emit != nil {
			for _, ev := range events {
				emit(ev)
			}
		}
	}
}

func resolveAlarmCommand(rawStatus, checkSum, flags uint32) uint32 {
	for _, cand := range []uint32{rawStatus, rawStatus & 0x7FFFFFFF, checkSum, flags} {
		switch cand {
		case CommAlarm, CommAlarmRule, CommAlarmFace, CommAlarmV30, CommAlarmV40, CommAlarmFaceDetection, CommAlarmSubscribeEvent:
			return cand
		}
	}
	return rawStatus
}

// ParsePort8000AlarmPacket parses one raw Hikvision Port 8000 binary alarm
// payload for COMM_ALARM (0x1100), COMM_ALARM_V30 (0x4000), COMM_ALARM_V40
// (0x4007), COMM_ALARM_RULE (0x1102), COMM_ALARM_FACE (0x1106),
// COMM_ALARM_FACE_DETECTION (0x4010), or COMM_ALARM_SUBSCRIBE_EVENT (0x6012).
func ParsePort8000AlarmPacket(cmd uint32, payload []byte) ([]Port8000AlarmEvent, error) {
	if len(payload) == 0 {
		return nil, fmt.Errorf("hik port8000: empty alarm payload for cmd 0x%x", cmd)
	}
	now := time.Now()
	rawCopy := append([]byte(nil), payload...)

	switch cmd {
	case CommAlarm:
		return parseCommAlarm(payload, rawCopy, now)
	case CommAlarmV30:
		return parseCommAlarmV30(payload, rawCopy, now)
	case CommAlarmV40:
		return parseCommAlarmV40(payload, rawCopy, now)
	case CommAlarmRule:
		return parseCommAlarmRule(payload, rawCopy, now)
	case CommAlarmFace, CommAlarmFaceDetection:
		ch := 1
		if len(payload) >= 16 {
			// Best-effort channel extract from NET_VCA_DEV_INFO when present.
			if c := int(payload[12]); c > 0 && c <= 64 {
				ch = c
			}
		}
		return []Port8000AlarmEvent{{
			Command:    cmd,
			EventType:  "facedetection",
			ChannelID:  ch,
			Time:       now,
			RawPayload: rawCopy,
		}}, nil
	case CommAlarmSubscribeEvent:
		return []Port8000AlarmEvent{{
			Command:    cmd,
			EventType:  "subscribe_event",
			Time:       now,
			RawPayload: rawCopy,
		}}, nil
	default:
		return nil, fmt.Errorf("hik port8000: unsupported alarm command 0x%x", cmd)
	}
}

func readU32Auto(b []byte) uint32 {
	be := binary.BigEndian.Uint32(b)
	le := binary.LittleEndian.Uint32(b)
	if be <= 0xFFFF {
		return be
	}
	if le <= 0xFFFF {
		return le
	}
	return be
}

func mapHikAlarmType(alarmType uint32) string {
	switch alarmType {
	case 0:
		return "IO"
	case 1:
		return "diskfull"
	case 2:
		return "videoloss"
	case 3:
		return "VMD"
	case 4:
		return "diskunformatted"
	case 5:
		return "diskerror"
	case 6:
		return "tamperdetection"
	case 7:
		return "videomismatch"
	case 8:
		return "illaccess"
	case 9:
		return "badvideo"
	case 10:
		return "recordexception"
	case 11:
		return "scenechangedetection"
	case 12:
		return "raidexception"
	case 15:
		return "vca"
	case 19:
		return "audioexception"
	case 23:
		return "pulse"
	default:
		return fmt.Sprintf("alarm_%d", alarmType)
	}
}

func parseCommAlarm(payload, rawCopy []byte, now time.Time) ([]Port8000AlarmEvent, error) {
	// NET_DVR_ALARMINFO: 4(type) + 4(input) + 4*4(alarmOut) + 16*4(relateCh) + 16*4(ch) + 16*4(disk) = 216B.
	const minLen = 4 + 4 + 16 + 64 + 64 + 64
	if len(payload) < minLen {
		return nil, fmt.Errorf("hik port8000: COMM_ALARM payload too short (%dB < %dB)", len(payload), minLen)
	}
	alarmType := readU32Auto(payload[0:4])
	alarmInput := int(readU32Auto(payload[4:8]))
	evType := mapHikAlarmType(alarmType)

	const chOff = 4 + 4 + 16 + 64 // 88
	const diskOff = chOff + 64    // 152

	var out []Port8000AlarmEvent
	switch alarmType {
	case 0:
		out = append(out, Port8000AlarmEvent{
			Command:     CommAlarm,
			AlarmType:   alarmType,
			EventType:   evType,
			InputNumber: alarmInput + 1,
			Time:        now,
			RawPayload:  rawCopy,
		})
	case 1, 4, 5:
		for i := 0; i < 16; i++ {
			if readU32Auto(payload[diskOff+i*4:diskOff+(i+1)*4]) != 0 {
				out = append(out, Port8000AlarmEvent{
					Command:    CommAlarm,
					AlarmType:  alarmType,
					EventType:  evType,
					DiskNumber: i + 1,
					Time:       now,
					RawPayload: rawCopy,
				})
			}
		}
	default:
		for i := 0; i < 16; i++ {
			if readU32Auto(payload[chOff+i*4:chOff+(i+1)*4]) != 0 {
				out = append(out, Port8000AlarmEvent{
					Command:    CommAlarm,
					AlarmType:  alarmType,
					EventType:  evType,
					ChannelID:  i + 1,
					Time:       now,
					RawPayload: rawCopy,
				})
			}
		}
	}
	if len(out) == 0 {
		out = append(out, Port8000AlarmEvent{
			Command:    CommAlarm,
			AlarmType:  alarmType,
			EventType:  evType,
			Time:       now,
			RawPayload: rawCopy,
		})
	}
	return out, nil
}

func parseCommAlarmV30(payload, rawCopy []byte, now time.Time) ([]Port8000AlarmEvent, error) {
	// NET_DVR_ALARMINFO_V30: 4(type) + 4(input) + 96(alarmOut) + 64(relateCh) + 64(ch) + 33(disk) = 265B.
	const minLen = 4 + 4 + 96 + 64 + 64 + 33
	if len(payload) < minLen {
		return nil, fmt.Errorf("hik port8000: COMM_ALARM_V30 payload too short (%dB < %dB)", len(payload), minLen)
	}
	alarmType := readU32Auto(payload[0:4])
	alarmInput := int(readU32Auto(payload[4:8]))
	evType := mapHikAlarmType(alarmType)

	const chOff = 4 + 4 + 96 + 64 // 168
	const diskOff = chOff + 64    // 232

	var out []Port8000AlarmEvent
	switch alarmType {
	case 0:
		out = append(out, Port8000AlarmEvent{
			Command:     CommAlarmV30,
			AlarmType:   alarmType,
			EventType:   evType,
			InputNumber: alarmInput + 1,
			Time:        now,
			RawPayload:  rawCopy,
		})
	case 1, 4, 5:
		for i := 0; i < 33; i++ {
			if payload[diskOff+i] != 0 {
				out = append(out, Port8000AlarmEvent{
					Command:    CommAlarmV30,
					AlarmType:  alarmType,
					EventType:  evType,
					DiskNumber: i + 1,
					Time:       now,
					RawPayload: rawCopy,
				})
			}
		}
	default:
		for i := 0; i < 64; i++ {
			if payload[chOff+i] != 0 {
				out = append(out, Port8000AlarmEvent{
					Command:    CommAlarmV30,
					AlarmType:  alarmType,
					EventType:  evType,
					ChannelID:  i + 1,
					Time:       now,
					RawPayload: rawCopy,
				})
			}
		}
	}
	if len(out) == 0 {
		out = append(out, Port8000AlarmEvent{
			Command:    CommAlarmV30,
			AlarmType:  alarmType,
			EventType:  evType,
			Time:       now,
			RawPayload: rawCopy,
		})
	}
	return out, nil
}

func parseCommAlarmV40(payload, rawCopy []byte, now time.Time) ([]Port8000AlarmEvent, error) {
	// Wire NET_DVR_ALARMINFO_FIXED_HEADER:
	//   [0:4]   dwAlarmType
	//   [4:12]  NET_DVR_TIME_EX (wYear u16, byMonth, byDay, byHour, byMinute, bySecond, byRes)
	//   [12:128] uStruAlarm (116B union; first DWORD is dwAlarmChanNum / dwAlarmInputNo / dwAlarmHardDiskNum)
	//   [128:132] pRes/reserved (4B on wire)
	//   [132:140] byTimeDiffFlag, cTimeDiffH, cTimeDiffM, byRes2[5]
	//   [140..] trailing DWORD array of channel IDs or disk IDs
	const fixedWireLen = 140
	if len(payload) < 20 {
		return nil, fmt.Errorf("hik port8000: COMM_ALARM_V40 payload too short (%dB)", len(payload))
	}
	alarmType := readU32Auto(payload[0:4])
	evType := mapHikAlarmType(alarmType)

	evTime := parseNetDVRTimeEx(payload[4:12], now)
	unionFirst := int(readU32Auto(payload[12:16]))

	var out []Port8000AlarmEvent
	switch alarmType {
	case 0:
		out = append(out, Port8000AlarmEvent{
			Command:     CommAlarmV40,
			AlarmType:   alarmType,
			EventType:   evType,
			InputNumber: unionFirst + 1,
			Time:        evTime,
			RawPayload:  rawCopy,
		})
	case 1, 4, 5:
		if unionFirst > 0 && len(payload) >= fixedWireLen+4 {
			count := unionFirst
			if avail := (len(payload) - fixedWireLen) / 4; count > avail {
				count = avail
			}
			for i := 0; i < count; i++ {
				disk := int(readU32Auto(payload[fixedWireLen+i*4 : fixedWireLen+(i+1)*4]))
				if disk > 0 {
					out = append(out, Port8000AlarmEvent{
						Command:    CommAlarmV40,
						AlarmType:  alarmType,
						EventType:  evType,
						DiskNumber: disk,
						Time:       evTime,
						RawPayload: rawCopy,
					})
				}
			}
		}
	default:
		if unionFirst > 0 && len(payload) >= fixedWireLen+4 {
			count := unionFirst
			if avail := (len(payload) - fixedWireLen) / 4; count > avail {
				count = avail
			}
			for i := 0; i < count; i++ {
				ch := int(readU32Auto(payload[fixedWireLen+i*4 : fixedWireLen+(i+1)*4]))
				if ch > 0 {
					out = append(out, Port8000AlarmEvent{
						Command:    CommAlarmV40,
						AlarmType:  alarmType,
						EventType:  evType,
						ChannelID:  ch,
						Time:       evTime,
						RawPayload: rawCopy,
					})
				}
			}
		}
	}
	if len(out) == 0 {
		out = append(out, Port8000AlarmEvent{
			Command:    CommAlarmV40,
			AlarmType:  alarmType,
			EventType:  evType,
			Time:       evTime,
			RawPayload: rawCopy,
		})
	}
	return out, nil
}

func parseNetDVRTimeEx(b []byte, fallback time.Time) time.Time {
	if len(b) < 7 {
		return fallback
	}
	yr := int(binary.BigEndian.Uint16(b[0:2]))
	if yr < 2000 || yr > 2100 {
		yr = int(binary.LittleEndian.Uint16(b[0:2]))
	}
	mo, day, hr, mn, sec := int(b[2]), int(b[3]), int(b[4]), int(b[5]), int(b[6])
	if yr < 2000 || yr > 2100 || mo < 1 || mo > 12 || day < 1 || day > 31 || hr > 23 || mn > 59 || sec > 60 {
		return fallback
	}
	return time.Date(yr, time.Month(mo), day, hr, mn, sec, 0, time.Local)
}

func parseCommAlarmRule(payload, rawCopy []byte, now time.Time) ([]Port8000AlarmEvent, error) {
	// NET_VCA_RULE_ALARM wire offsets:
	//   [0:4]   dwSize
	//   [4:8]   dwRelativeTime
	//   [8:12]  dwAbsTime
	//   [12]    byRuleID
	//   [13]    bySceneID
	//   [14:16] wEventTypeEx (VCA_RULE_EVENT_TYPE_EX)
	//   [16:48] byRuleName[32]
	//   [48:52] dwEventType (VCA_EVENT_TYPE bitmask)
	//   [52:144] uEventParam (92B)
	//   [144:168] struTargetInfo (24B)
	//   [168..] struDevInfo (NET_DVR_IPADDR + wPort + byChannel + byIvmsChannel)
	if len(payload) < 52 {
		return nil, fmt.Errorf("hik port8000: COMM_ALARM_RULE payload too short (%dB < 52B)", len(payload))
	}
	evEx := binary.BigEndian.Uint16(payload[14:16])
	if evEx > 100 {
		evExLE := binary.LittleEndian.Uint16(payload[14:16])
		if evExLE <= 100 {
			evEx = evExLE
		}
	}
	ruleName := strings.TrimSpace(string(p8kTrimNUL(payload[16:48])))
	evMask := readU32Auto(payload[48:52])

	evType, code := mapVCAEventType(evEx, evMask)

	// Extract channel from NET_VCA_DEV_INFO if full struct is present:
	// NET_DVR_IPADDR is 144B (16B IPv4 + 128B IPv6) -> byChannel at 168+144+2 = 314;
	// compact 4B wire IPv4 -> byChannel at 168+4+2 = 174.
	ch := 1
	if len(payload) > 314 && payload[314] > 0 {
		ch = int(payload[314])
	} else if len(payload) > 174 && payload[174] > 0 && payload[174] <= 64 {
		ch = int(payload[174])
	}

	return []Port8000AlarmEvent{{
		Command:    CommAlarmRule,
		AlarmType:  code,
		EventType:  evType,
		ChannelID:  ch,
		RuleName:   ruleName,
		Time:       now,
		RawPayload: rawCopy,
	}}, nil
}

func mapVCAEventType(evEx uint16, evMask uint32) (string, uint32) {
	switch evEx {
	case 1, 25:
		return "linedetection", uint32(evEx)
	case 2:
		return "regionEntrance", uint32(evEx)
	case 3:
		return "regionExiting", uint32(evEx)
	case 4:
		return "fielddetection", uint32(evEx)
	case 5:
		return "loitering", uint32(evEx)
	case 6, 13:
		return "unattendedBaggage", uint32(evEx)
	case 7:
		return "parking", uint32(evEx)
	case 14:
		return "attendedBaggage", uint32(evEx)
	case 21:
		return "audioexception", uint32(evEx)
	}
	switch {
	case evMask&0x01 != 0, evMask&0x01000000 != 0:
		return "linedetection", evMask
	case evMask&0x02 != 0:
		return "regionEntrance", evMask
	case evMask&0x04 != 0:
		return "regionExiting", evMask
	case evMask&0x08 != 0:
		return "fielddetection", evMask
	case evMask&0x10 != 0:
		return "loitering", evMask
	case evMask&0x100000 != 0:
		return "audioexception", evMask
	default:
		return "vca", evMask
	}
}

// ============================================================================
// Pure-Go Port 8000 / TLS 8443 Binary Session & Framing Helpers
// ============================================================================

type p8kSession struct {
	host          string
	port          int
	useTLS        bool
	timeout       time.Duration
	dialFn        hik8000.DialFunc
	userID        uint32
	userIndexSeed uint32
	devVer        uint32
	step1Tick     uint32
	loginTime     time.Time
	msTick        bool
	msgEncrypt    bool
	mac           [6]byte
	sessionKey    [16]byte
}

type p8kRespFrame struct {
	Length    uint32
	CheckSum  uint32
	RawStatus uint32
	Status    uint32
	Flags     uint32
	Payload   []byte
}

func p8kLogin(
	ctx context.Context,
	host string,
	plainPort, tlsPort int,
	useTLS, autoTLS bool,
	user, pass string,
	timeout time.Duration,
	macOverride *[6]byte,
	dialFn hik8000.DialFunc,
) (*p8kSession, error) {
	if useTLS {
		return p8kDialAndLogin(ctx, host, tlsPort, true, user, pass, timeout, macOverride, dialFn)
	}
	if !autoTLS {
		return p8kDialAndLogin(ctx, host, plainPort, false, user, pass, timeout, macOverride, dialFn)
	}
	s, err := p8kDialAndLogin(ctx, host, plainPort, false, user, pass, timeout, macOverride, dialFn)
	if err == nil {
		return s, nil
	}
	if ctx.Err() != nil || errors.Is(err, hik8000.ErrAuthFailed) || errors.Is(err, hik8000.ErrUserLocked) {
		return nil, err
	}
	return p8kDialAndLogin(ctx, host, tlsPort, true, user, pass, timeout, macOverride, dialFn)
}

func p8kDialAndLogin(
	ctx context.Context,
	host string,
	port int,
	useTLS bool,
	user, pass string,
	timeout time.Duration,
	macOverride *[6]byte,
	dialFn hik8000.DialFunc,
) (*p8kSession, error) {
	mac := p8kSelectMAC(macOverride)
	dl := p8kDeadline(ctx, timeout)
	dialCtx, cancel := context.WithDeadline(ctx, dl)
	conn, err := dialFn(dialCtx, net.JoinHostPort(host, strconv.Itoa(port)), useTLS)
	cancel()
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	clientIP := p8kLocalIP(conn)
	privKey, err := rsa.GenerateKey(rand.Reader, 1024)
	if err != nil {
		return nil, fmt.Errorf("hik port8000 rsa keygen: %w", err)
	}
	pubDER := x509.MarshalPKCS1PublicKey(&privKey.PublicKey)

	devVer := p8kDevVerStep1
	flags := p8kLoginFlags1K
	step1Payload := p8kBuildLoginStep1(user, pubDER, false)
	step1Frame := append(p8kPackLoginHeader(p8kCmdLogin, devVer, len(step1Payload), clientIP, mac, flags), step1Payload...)

	if err := p8kWriteAll(ctx, conn, step1Frame, dl); err != nil {
		return nil, fmt.Errorf("hik port8000 login step1 write: %w", err)
	}
	step1Resp, err := p8kReadFrame(ctx, conn, dl, 64<<10)
	if err != nil {
		return nil, fmt.Errorf("hik port8000 login step1 read: %w", err)
	}

	if step1Resp.Status == 0x514 && len(step1Resp.Payload) > 0 && (step1Resp.Payload[0]&0x02) != 0 {
		privKey, err = rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, fmt.Errorf("hik port8000 rsa-2048 keygen: %w", err)
		}
		pubDER2048 := x509.MarshalPKCS1PublicKey(&privKey.PublicKey)
		flags = p8kLoginFlags2K
		retryPayload := p8kBuildLoginStep1(user, pubDER2048, true)
		retryFrame := append(p8kPackLoginHeader(p8kCmdLogin, devVer, len(retryPayload), clientIP, mac, flags), retryPayload...)
		if err := p8kWriteAll(ctx, conn, retryFrame, dl); err != nil {
			return nil, fmt.Errorf("hik port8000 login step1 retry write: %w", err)
		}
		step1Resp, err = p8kReadFrame(ctx, conn, dl, 64<<10)
		if err != nil {
			return nil, fmt.Errorf("hik port8000 login step1 retry read: %w", err)
		}
	}

	topByte := uint8(step1Resp.Status >> 24)
	salted := (topByte & 0x01) != 0
	sha256Mode := ((topByte & 0x02) != 0) && (topByte != 0x63)

	effectiveStatus := step1Resp.Status
	challengeBlob := step1Resp.Payload
	var salt64 []byte
	if salted {
		effectiveStatus = step1Resp.Status & 0x00FFFFFF
		if len(step1Resp.Payload) < 64 {
			return nil, fmt.Errorf("hik port8000 login salted reply too short (%dB)", len(step1Resp.Payload))
		}
		salt64 = step1Resp.Payload[len(step1Resp.Payload)-64:]
		challengeBlob = step1Resp.Payload[:len(step1Resp.Payload)-64]
	}

	var challenge []byte
	switch effectiveStatus {
	case 99:
		challenge, err = rsa.DecryptPKCS1v15(rand.Reader, privKey, challengeBlob)
		if err != nil {
			return nil, fmt.Errorf("hik port8000 decrypt challenge: %w", err)
		}
	case 100:
		clean := strings.TrimRight(string(challengeBlob), "\x00")
		challenge, err = base64.StdEncoding.DecodeString(clean)
		if err != nil {
			return nil, fmt.Errorf("hik port8000 base64 challenge: %w", err)
		}
		devVer = p8kDevVerV30
	default:
		return nil, p8kStatusErr(p8kCmdLogin, effectiveStatus)
	}

	step1Tick := step1Resp.CheckSum
	loginTime := time.Now()
	challengeKey := p8kTrimNUL(challenge)
	if len(challengeKey) == 0 {
		return nil, errors.New("hik port8000: empty login challenge")
	}

	step2Payload := p8kBuildLoginStep2(user, pass, challengeKey, salt64, salted, sha256Mode)
	step2Frame := append(p8kPackLoginHeader(p8kCmdLogin, devVer, len(step2Payload), clientIP, mac, flags), step2Payload...)
	if err := p8kWriteAll(ctx, conn, step2Frame, dl); err != nil {
		return nil, fmt.Errorf("hik port8000 login step2 write: %w", err)
	}
	step2Resp, err := p8kReadFrame(ctx, conn, dl, 64<<10)
	if err != nil {
		return nil, fmt.Errorf("hik port8000 login step2 read: %w", err)
	}
	if step2Resp.Status != 1 {
		return nil, p8kStatusErr(p8kCmdLogin, step2Resp.Status)
	}
	if len(step2Resp.Payload) < 4 {
		return nil, errors.New("hik port8000: login reply payload too short")
	}

	userID := binary.BigEndian.Uint32(step2Resp.Payload[0:4])
	sessionKey := p8kDefaultCheckSumKey
	if len(challengeKey) > 0 {
		sessionKey = [16]byte{}
		copy(sessionKey[:], challengeKey)
	}

	var userIndexSeed uint32
	if len(step2Resp.Payload) > 0x49 && (step2Resp.Payload[0x49]&0x40) != 0 {
		expected := p8kExpectedUserIndex(step1Tick, mac)
		if userID == expected {
			userIndexSeed = step2Resp.CheckSum
		}
	}
	postDevVer := devVer
	if step2Resp.Flags != 0 {
		postDevVer = step2Resp.Flags
	}
	msTick := len(step2Resp.Payload) > 0x5C && (step2Resp.Payload[0x5C]&0x01) != 0
	msgEncrypt := len(step2Resp.Payload) > 0x50 && (step2Resp.Payload[0x50]&0x80) != 0

	return &p8kSession{
		host:          host,
		port:          port,
		useTLS:        useTLS,
		timeout:       timeout,
		dialFn:        dialFn,
		userID:        userID,
		userIndexSeed: userIndexSeed,
		devVer:        postDevVer,
		step1Tick:     step1Tick,
		loginTime:     loginTime,
		msTick:        msTick,
		msgEncrypt:    msgEncrypt,
		mac:           mac,
		sessionKey:    sessionKey,
	}, nil
}

func (s *p8kSession) openAlarmChannel(ctx context.Context) (net.Conn, error) {
	// NET_DVR_SETUPALARM_PARAM (20 bytes): dwSize=20, byLevel=0, byAlarmInfoType=1, byRetAlarmTypeV40=1.
	v41Param := make([]byte, 20)
	binary.BigEndian.PutUint32(v41Param[0:4], 20)
	v41Param[4] = 0 // byLevel = high priority
	v41Param[5] = 1 // byAlarmInfoType = 1 (new alarm info)
	v41Param[6] = 1 // byRetAlarmTypeV40 = 1 (prefer V40 when supported)

	conn, err := s.trySetupAlarm(ctx, CmdSetupAlarmChanV41, v41Param)
	if err == nil {
		return conn, nil
	}
	if ctx.Err() != nil || errors.Is(err, hik8000.ErrAuthFailed) || errors.Is(err, hik8000.ErrNoPermission) {
		return nil, err
	}
	// Fallback to legacy NET_DVR_SetupAlarmChan (0x111000) when V41 is unsupported.
	return s.trySetupAlarm(ctx, CmdSetupAlarmChan, nil)
}

func (s *p8kSession) trySetupAlarm(ctx context.Context, cmd uint32, payload []byte) (net.Conn, error) {
	dl := p8kDeadline(ctx, s.timeout)
	dialCtx, cancel := context.WithDeadline(ctx, dl)
	conn, err := s.dialFn(dialCtx, net.JoinHostPort(s.host, strconv.Itoa(s.port)), s.useTLS)
	cancel()
	if err != nil {
		return nil, err
	}

	frame := s.buildStdFrame(cmd, payload, p8kLocalIP(conn))
	if err := p8kWriteAll(ctx, conn, frame, dl); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("hik port8000 write setupAlarm 0x%x: %w", cmd, err)
	}
	rf, err := p8kReadFrame(ctx, conn, dl, 64<<10)
	if err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("hik port8000 read setupAlarm 0x%x: %w", cmd, err)
	}
	if rf.Status != 1 {
		_ = conn.Close()
		return nil, p8kStatusErr(cmd, rf.Status)
	}
	return conn, nil
}

func (s *p8kSession) doShortCommand(ctx context.Context, cmd uint32, payload []byte) error {
	dl := p8kDeadline(ctx, s.timeout)
	dialCtx, cancel := context.WithDeadline(ctx, dl)
	conn, err := s.dialFn(dialCtx, net.JoinHostPort(s.host, strconv.Itoa(s.port)), s.useTLS)
	cancel()
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	frame := s.buildStdFrame(cmd, payload, p8kLocalIP(conn))
	if err := p8kWriteAll(ctx, conn, frame, dl); err != nil {
		return err
	}
	rf, err := p8kReadFrame(ctx, conn, dl, 64<<10)
	if err != nil {
		return err
	}
	if rf.Status != 1 {
		return p8kStatusErr(cmd, rf.Status)
	}
	return nil
}

func (s *p8kSession) buildStdFrame(cmd uint32, payload []byte, clientIP net.IP) []byte {
	elapsed := time.Since(s.loginTime)
	var tick uint32
	if s.msTick {
		tick = s.step1Tick + uint32(elapsed.Milliseconds())
	} else {
		tick = s.step1Tick + uint32(elapsed/time.Second)
	}
	cs := p8kComputeCheckSum(s.userID, s.userIndexSeed, cmd, tick, s.mac, s.sessionKey)
	hdr := p8kPackStdHeader(cmd, s.devVer, len(payload), s.userID, cs, clientIP, s.mac)
	out := make([]byte, len(hdr)+len(payload))
	copy(out, hdr)
	copy(out[len(hdr):], payload)
	return out
}

func p8kComputeCheckSum(userID, userIndexSeed, cmd, devTimeTick uint32, mac [6]byte, key16 [16]byte) uint32 {
	seed := (uint32(mac[0]) & userID) +
		(uint32(mac[1]) & (userID >> 5)) +
		(uint32(mac[2]) & (userID >> 10)) +
		(uint32(mac[3]) & (userID >> 15)) +
		(uint32(mac[4]) & (userID >> 20)) +
		(uint32(mac[5]) & (userID >> 25)) +
		cmd*2 + userIndexSeed

	var block [16]byte
	binary.LittleEndian.PutUint64(block[0:8], uint64(seed))
	ct := hik8000.AES128EncryptRounds(block, key16, 4)

	w0 := binary.LittleEndian.Uint32(ct[0:4])
	w1 := binary.LittleEndian.Uint32(ct[4:8])
	w2 := binary.LittleEndian.Uint32(ct[8:12])
	w3 := binary.LittleEndian.Uint32(ct[12:16])
	return (w0 ^ w1 ^ w2 ^ w3) + devTimeTick
}

func p8kDecryptECBInPlace(buf []byte, key16 [16]byte) {
	blk, err := aes.NewCipher(key16[:])
	if err != nil {
		return
	}
	for off := 0; off+aes.BlockSize <= len(buf); off += aes.BlockSize {
		blk.Decrypt(buf[off:off+aes.BlockSize], buf[off:off+aes.BlockSize])
	}
}

func p8kIfVer(devVer uint32) byte {
	if devVer < p8kDevVerV30 {
		return p8kIfVerLegacy
	}
	return p8kIfVerModern
}

func p8kPackLoginHeader(cmd, devVer uint32, payloadLen int, clientIP net.IP, mac [6]byte, loginFlags byte) []byte {
	v4 := clientIP.To4()
	if v4 == nil {
		v4 = net.IPv4(127, 0, 0, 1).To4()
	}
	hdr := make([]byte, 36)
	binary.BigEndian.PutUint32(hdr[0x00:0x04], uint32(36+payloadLen))
	hdr[0x04] = p8kIfVer(devVer)
	hdr[0x05] = 0
	binary.BigEndian.PutUint32(hdr[0x0C:0x10], cmd)
	binary.BigEndian.PutUint32(hdr[0x10:0x14], p8kSDKVersion)
	hdr[0x17] = 0x01
	copy(hdr[0x18:0x1C], v4)
	copy(hdr[0x1C:0x22], mac[:])
	hdr[0x22] = loginFlags
	return hdr
}

func p8kPackStdHeader(cmd, devVer uint32, payloadLen int, userID, checkSum uint32, clientIP net.IP, mac [6]byte) []byte {
	v4 := clientIP.To4()
	if v4 == nil {
		v4 = net.IPv4(127, 0, 0, 1).To4()
	}
	hdr := make([]byte, 32)
	binary.BigEndian.PutUint32(hdr[0x00:0x04], uint32(32+payloadLen))
	hdr[0x04] = p8kIfVer(devVer)
	hdr[0x05] = 0
	binary.BigEndian.PutUint32(hdr[0x08:0x0C], checkSum)
	binary.BigEndian.PutUint32(hdr[0x0C:0x10], cmd)
	copy(hdr[0x10:0x14], v4)
	binary.BigEndian.PutUint32(hdr[0x14:0x18], userID)
	copy(hdr[0x18:0x1E], mac[:])
	return hdr
}

func p8kBuildLoginStep1(username string, pubDER []byte, rsa2048 bool) []byte {
	var payload []byte
	if rsa2048 {
		payload = make([]byte, 0x34+len(pubDER))
		binary.BigEndian.PutUint32(payload[0x30:0x34], 2)
		copy(payload[0x34:], pubDER)
	} else {
		payload = make([]byte, 0x30+len(pubDER))
		copy(payload[0x30:], pubDER)
	}
	u := []byte(username)
	if len(u) > 32 {
		u = u[:32]
	}
	copy(payload[0x00:0x20], u)
	return payload
}

func p8kBuildLoginStep2(username, password string, challengeKey, salt64 []byte, salted, sha256Mode bool) []byte {
	userBytes := []byte(username)
	if len(userBytes) > 32 {
		userBytes = userBytes[:32]
	}
	var pwInput []byte
	if salted {
		h := sha256.New()
		h.Write([]byte(username))
		h.Write(salt64)
		h.Write([]byte(password))
		pwInput = []byte(hex.EncodeToString(h.Sum(nil)))
	} else {
		pwInput = []byte(password)
		if len(pwInput) > 32 {
			pwInput = pwInput[:32]
		}
	}
	if sha256Mode {
		out := make([]byte, 64)
		hu := hmac.New(sha256.New, challengeKey)
		hu.Write(userBytes)
		copy(out[0:32], hu.Sum(nil))
		hp := hmac.New(sha256.New, challengeKey)
		hp.Write(pwInput)
		copy(out[32:64], hp.Sum(nil))
		return out
	}
	out := make([]byte, 48)
	hu := hmac.New(md5.New, challengeKey)
	hu.Write(userBytes)
	copy(out[0:16], hu.Sum(nil))
	hp := hmac.New(md5.New, challengeKey)
	hp.Write(pwInput)
	copy(out[32:48], hp.Sum(nil))
	return out
}

func p8kReadFrame(ctx context.Context, conn net.Conn, deadline time.Time, maxPayload int) (p8kRespFrame, error) {
	if !deadline.IsZero() {
		_ = conn.SetReadDeadline(deadline)
	}
	stop := p8kBindCancel(ctx, func() {
		_ = conn.SetReadDeadline(time.Now())
	})
	defer func() {
		stop()
		if !deadline.IsZero() {
			_ = conn.SetReadDeadline(time.Time{})
		}
	}()

	var base [16]byte
	if _, err := io.ReadFull(conn, base[:]); err != nil {
		if ctx != nil && ctx.Err() != nil {
			return p8kRespFrame{}, ctx.Err()
		}
		return p8kRespFrame{}, err
	}
	rf := p8kRespFrame{
		Length:    binary.BigEndian.Uint32(base[0:4]),
		CheckSum:  binary.BigEndian.Uint32(base[4:8]),
		RawStatus: binary.BigEndian.Uint32(base[8:12]),
		Flags:     binary.BigEndian.Uint32(base[12:16]),
	}
	if rf.RawStatus == 0xFFFFFFFF {
		rf.Status = 0xFFFFFFFF
	} else {
		rf.Status = rf.RawStatus & 0x7FFFFFFF
	}
	var extLen uint32
	if int32(rf.RawStatus) < 0 && rf.RawStatus != 0xFFFFFFFF {
		var el [1]byte
		if _, err := io.ReadFull(conn, el[:]); err != nil {
			return p8kRespFrame{}, err
		}
		extLen = uint32(el[0])
		if extLen > 1 {
			skip := make([]byte, extLen-1)
			if _, err := io.ReadFull(conn, skip); err != nil {
				return p8kRespFrame{}, err
			}
		}
	}
	hdrTotal := uint32(16) + extLen
	if rf.Length < hdrTotal {
		return p8kRespFrame{}, fmt.Errorf("invalid frame length %d < %d", rf.Length, hdrTotal)
	}
	plen := int(rf.Length - hdrTotal)
	if plen > maxPayload {
		return p8kRespFrame{}, fmt.Errorf("frame payload %d exceeds cap %d", plen, maxPayload)
	}
	if plen > 0 {
		rf.Payload = make([]byte, plen)
		if _, err := io.ReadFull(conn, rf.Payload); err != nil {
			return p8kRespFrame{}, err
		}
	}
	return rf, nil
}

func p8kWriteAll(ctx context.Context, conn net.Conn, data []byte, deadline time.Time) error {
	if !deadline.IsZero() {
		_ = conn.SetWriteDeadline(deadline)
	}
	stop := p8kBindCancel(ctx, func() {
		_ = conn.SetWriteDeadline(time.Now())
	})
	defer func() {
		stop()
		_ = conn.SetWriteDeadline(time.Time{})
	}()
	for len(data) > 0 {
		n, err := conn.Write(data)
		if err != nil {
			if ctx != nil && ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
		data = data[n:]
	}
	return nil
}

func p8kStatusErr(cmd, status uint32) error {
	switch status {
	case 3, 152:
		return fmt.Errorf("hik port8000 cmd 0x%x: %w (status=%d)", cmd, hik8000.ErrAuthFailed, status)
	case 153:
		return fmt.Errorf("hik port8000 cmd 0x%x: %w (status=%d)", cmd, hik8000.ErrUserLocked, status)
	case 4, 5:
		return fmt.Errorf("hik port8000 cmd 0x%x: %w (status=%d)", cmd, hik8000.ErrNoPermission, status)
	case 13:
		return fmt.Errorf("hik port8000 cmd 0x%x: %w (status=%d)", cmd, hik8000.ErrUnsupported, status)
	default:
		return fmt.Errorf("hik port8000 cmd 0x%x failed (status=%d)", cmd, status)
	}
}

func p8kExpectedUserIndex(step1Tick uint32, mac [6]byte) uint32 {
	sum := uint32(mac[0]&0xf0) +
		uint32(mac[1]&0x01) +
		uint32(mac[2]&0xf2) +
		uint32(mac[3]&0x03) +
		uint32(mac[4]&0xf4) +
		uint32(mac[5]&0x05)
	return step1Tick + 5*sum
}

func p8kSelectMAC(override *[6]byte) [6]byte {
	if override != nil {
		return *override
	}
	return [6]byte{0x02, 0x00, 0x48, 0x4b, 0x00, 0x01}
}

func p8kLocalIP(conn net.Conn) net.IP {
	if conn != nil {
		if ta, ok := conn.LocalAddr().(*net.TCPAddr); ok && ta.IP != nil {
			if v4 := ta.IP.To4(); v4 != nil {
				return v4
			}
		}
	}
	return net.IPv4(127, 0, 0, 1).To4()
}

func p8kDeadline(ctx context.Context, timeout time.Duration) time.Time {
	dl := time.Now().Add(timeout)
	if ctx != nil {
		if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
			dl = cdl
		}
	}
	return dl
}

func p8kTrimNUL(b []byte) []byte {
	if idx := bytes.IndexByte(b, 0); idx >= 0 {
		return b[:idx]
	}
	return b
}

func p8kBindCancel(ctx context.Context, fn func()) func() {
	if ctx == nil || ctx.Done() == nil {
		return func() {}
	}
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		defer close(done)
		fn()
	})
	return func() {
		if !stop() {
			<-done
		}
	}
}
