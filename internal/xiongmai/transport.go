package xiongmai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Sentinel errors for clean error classification across bulk orchestrator,
// credential tester, discovery, and HTTP handlers.
var (
	ErrDialUnreachable      = errors.New("xiongmai: dial unreachable")
	ErrAuthFailed           = errors.New("xiongmai: authentication failed")
	ErrAccountLocked        = errors.New("xiongmai: account or IP temporarily locked")
	ErrSessionExpired       = errors.New("xiongmai: session expired")
	ErrRSAHandshakeRequired = errors.New("xiongmai: device requires RSA/CGI login (Ret 205)")
	ErrUnsupported          = errors.New("xiongmai: feature or config unsupported by firmware")
	ErrAuthorityDenied      = errors.New("xiongmai: insufficient account authority (Ret 107)")
	ErrNoRecordings         = errors.New("xiongmai: no recordings found")
)

// Xiongmai Ret status codes (from Web/plugin/language.js:1632 and live 4.2 audit).
const (
	RetOK              = 100
	RetUnknownErr      = 101
	RetNoSupport       = 102
	RetInvalidReq      = 103
	RetAlreadyLoggedIn = 104
	RetNoLogin         = 105
	RetBadPassword     = 106
	RetNoPower         = 107
	RetTimeout         = 108
	RetNotFoundFile    = 109
	RetFindAll         = 110
	RetNoFindFile2     = 119
	RetJSONError       = 117
	RetEncryptError    = 124
	RetCGIFormatError  = 136
	RetBadPassword2    = 203
	RetRSARequired     = 205
	RetAccountLocked   = 206
	RetIPBanned        = 207
	RetNeedReboot      = 603
	RetConfigNotFound  = 607
	RetConfigNotExist  = 609
)

// RetError wraps a non-100 Xiongmai Ret status code with human context and
// sentinel classification via errors.Is.
type RetError struct {
	Op     string
	Ret    int
	Detail string
}

func (e *RetError) Error() string {
	msg := retCodeDescription(e.Ret)
	if e.Detail != "" {
		msg = e.Detail
	}
	if e.Op != "" {
		return fmt.Sprintf("xiongmai %s: Ret=%d (%s)", e.Op, e.Ret, msg)
	}
	return fmt.Sprintf("xiongmai: Ret=%d (%s)", e.Ret, msg)
}

func (e *RetError) isLoginOp() bool {
	op := strings.ToLower(strings.TrimSpace(e.Op))
	return op == "login" || op == "cgilogin" || op == "getsalt"
}

func (e *RetError) Is(target error) bool {
	switch target {
	case ErrAuthFailed:
		if e.Ret == RetBadPassword || e.Ret == RetBadPassword2 {
			return true
		}
		return e.Ret == RetNoPower && e.isLoginOp()
	case ErrAuthorityDenied:
		return e.Ret == RetNoPower && !e.isLoginOp()
	case ErrAccountLocked:
		return e.Ret == RetAccountLocked || e.Ret == RetIPBanned
	case ErrSessionExpired:
		return e.Ret == RetNoLogin || e.Ret == RetCGIFormatError || e.Ret == RetEncryptError
	case ErrRSAHandshakeRequired:
		return e.Ret == RetRSARequired
	case ErrUnsupported:
		return e.Ret == RetNoSupport || e.Ret == RetConfigNotFound || e.Ret == RetConfigNotExist || e.Ret == RetInvalidReq
	case ErrNoRecordings:
		return e.Ret == RetNotFoundFile || e.Ret == RetNoFindFile2
	default:
		return false
	}
}

func retCodeDescription(ret int) string {
	switch ret {
	case RetOK:
		return "OK"
	case RetNeedReboot:
		return "saved (reboot required)"
	case RetNoSupport:
		return "not supported by firmware"
	case RetInvalidReq:
		return "invalid request"
	case RetNoLogin:
		return "not logged in / session expired"
	case RetBadPassword, RetBadPassword2:
		return "invalid username or password"
	case RetNoPower:
		return "insufficient account permission"
	case RetNotFoundFile, RetNoFindFile2:
		return "no recording files in range"
	case RetEncryptError:
		return "RSA/AES encryption mismatch"
	case RetCGIFormatError:
		return "CGI format / expired salt"
	case RetRSARequired:
		return "RSA handshake required"
	case RetAccountLocked:
		return "account temporarily locked"
	case RetIPBanned:
		return "IP blocked by device filter"
	case RetConfigNotFound, RetConfigNotExist:
		return "configuration table does not exist"
	default:
		return "device error"
	}
}

// IsRetSuccess reports whether ret indicates a successful read/write.
func IsRetSuccess(ret int) bool {
	return ret == RetOK || ret == RetNeedReboot || ret == RetFindAll
}

// LoginInfo captures metadata returned during Sofia TCP or HTTP CGI login.
type LoginInfo struct {
	SessionIDHex  string
	SessionIDNum  uint32
	ChannelNum    int
	ExtraChannel  int
	DeviceType    string
	AliveInterval int
	DataUseAES    bool
	TransportName string
}

// RecordFile represents one segment returned by OPFileQuery.
type RecordFile struct {
	Channel    int
	FileName   string
	BeginTime  time.Time
	EndTime    time.Time
	SizeBytes  int64
	DiskNo     int
	SerialNo   int
	RawBegin   string
	RawEnd     string
	StreamType string
}

// LogEntry represents one device audit/system log entry returned by OPLogQuery
// (Sofia MsgID 1442 or HTTP CGI /cgi-bin/getlog.cgi).
type LogEntry struct {
	Position int    `json:"position"`
	Time     string `json:"time"`
	Type     string `json:"type"`
	User     string `json:"user,omitempty"`
	Data     string `json:"data,omitempty"`
}

// DeviceUser represents a sanitized Xiongmai user account.
// Password hashes are intentionally omitted and never populated or serialized.
type DeviceUser struct {
	Name          string   `json:"name"`
	Group         string   `json:"group"`
	Memo          string   `json:"memo,omitempty"`
	AuthorityList []string `json:"authorityList,omitempty"`
	Reserved      bool     `json:"reserved,omitempty"`
	Sharable      bool     `json:"sharable,omitempty"`
	NoMD5         bool     `json:"noMD5,omitempty"`
}

// DeviceUserGroup represents a Xiongmai permission group.
type DeviceUserGroup struct {
	Name          string   `json:"name"`
	Memo          string   `json:"memo,omitempty"`
	AuthorityList []string `json:"authorityList,omitempty"`
}

// AddUserRequest carries parameters for creating a device user account.
// Password is write-only and intentionally excluded from JSON serialization.
type AddUserRequest struct {
	Name          string   `json:"name"`
	Password      string   `json:"-"` // write-only secret; never serialized
	Group         string   `json:"group,omitempty"`
	Memo          string   `json:"memo,omitempty"`
	AuthorityList []string `json:"authorityList,omitempty"`
	Sharable      bool     `json:"sharable,omitempty"`
}

// Transport abstracts the underlying wire protocol for Xiongmai devices so
// domain operations (System, Encode, OSD, Storage, Network, Playback) work
// identically over Sofia TCP (:34567) and HTTP CGI + WebSocket (:80).
type Transport interface {
	Name() string
	Login(ctx context.Context) (*LoginInfo, error)
	EffectiveUsername() string
	LoginInfo() *LoginInfo
	GetInfo(ctx context.Context, name string) (map[string]any, error)
	GetAbility(ctx context.Context, name string) (map[string]any, error)
	GetChannelAbility(ctx context.Context, name string) (map[string]any, error)
	GetConfig(ctx context.Context, name string) (map[string]any, error)
	SetConfig(ctx context.Context, name string, payload any) (map[string]any, error)
	OpDev(ctx context.Context, name string, param any) (map[string]any, error)
	PTZ(ctx context.Context, param any) (map[string]any, error)
	ModifyPassword(ctx context.Context, user, oldPass, newPass string) error
	Snapshot(ctx context.Context, channel int) ([]byte, error)
	DownloadRecordFile(ctx context.Context, w io.Writer, channel int, file RecordFile, start, end time.Time) error
	QueryLogs(ctx context.Context, beginTime, endTime string, logPos int, logType string) ([]LogEntry, error)
	GetUsers(ctx context.Context) ([]DeviceUser, error)
	GetGroups(ctx context.Context) ([]DeviceUserGroup, error)
	GetAuthorityList(ctx context.Context) ([]string, error)
	AddUser(ctx context.Context, req AddUserRequest) error
	DeleteUser(ctx context.Context, name string) error
	ExportConfigRaw(ctx context.Context) ([]byte, error)
	DefaultConfig(ctx context.Context, opts map[string]bool) error
	Close() error
}

func extractRet(m map[string]any) int {
	if m == nil {
		return 0
	}
	switch v := m["Ret"].(type) {
	case float64:
		return int(v)
	case int:
		return v
	case string:
		var n int
		_, _ = fmt.Sscanf(strings.TrimSpace(v), "%d", &n)
		return n
	default:
		return 0
	}
}

func parseSessionHex(s string) uint32 {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(strings.TrimPrefix(s, "0x"), "0X")
	if s == "" {
		return 0
	}
	var v uint32
	_, _ = fmt.Sscanf(s, "%x", &v)
	return v
}

// parseIntOrHex parses JSON numbers or decimal/0x-hex strings (e.g. "0x00000004" -> 4).
func parseIntOrHex(v any) (int, bool) {
	switch val := v.(type) {
	case float64:
		return int(val), true
	case int:
		return val, true
	case int64:
		return int(val), true
	case string:
		s := strings.TrimSpace(val)
		if s == "" {
			return 0, false
		}
		if strings.HasPrefix(s, "0x") || strings.HasPrefix(s, "0X") {
			if n, err := strconv.ParseUint(s[2:], 16, 64); err == nil {
				return int(n), true
			}
			return 0, false
		}
		if n, err := strconv.Atoi(s); err == nil {
			return n, true
		}
	}
	return 0, false
}

func stringSliceFromAny(v any) []string {
	arr, ok := v.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			s = strings.TrimSpace(s)
			if s != "" {
				out = append(out, s)
			}
		}
	}
	return out
}

func parseLogEntries(resp map[string]any) []LogEntry {
	if resp == nil {
		return []LogEntry{}
	}
	var rawArr []any
	for _, k := range []string{"OPLogQuery", "Log", "Logs"} {
		if arr, ok := resp[k].([]any); ok {
			rawArr = arr
			break
		}
	}
	if len(rawArr) == 0 {
		return []LogEntry{}
	}
	out := make([]LogEntry, 0, len(rawArr))
	for _, item := range rawArr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, LogEntry{
			Position: intFieldAny(m, "Position", "LogPosition"),
			Time:     strings.TrimSpace(stringFieldAny(m, "Time")),
			Type:     strings.TrimSpace(stringFieldAny(m, "Type")),
			User:     strings.TrimSpace(stringFieldAny(m, "User", "UserName")),
			Data:     strings.TrimSpace(stringFieldAny(m, "Data", "Detail")),
		})
	}
	return out
}

// parseDeviceUsers decodes Users/GetAllUser payloads without ever reading or
// exposing password hashes.
func parseDeviceUsers(resp map[string]any) []DeviceUser {
	if resp == nil {
		return []DeviceUser{}
	}
	var rawArr []any
	for _, k := range []string{"Users", "GetAllUser", "User"} {
		if arr, ok := resp[k].([]any); ok {
			rawArr = arr
			break
		}
	}
	if len(rawArr) == 0 {
		return []DeviceUser{}
	}
	out := make([]DeviceUser, 0, len(rawArr))
	for _, item := range rawArr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := strings.TrimSpace(stringFieldAny(m, "Name", "UserName"))
		if name == "" {
			continue
		}
		out = append(out, DeviceUser{
			Name:          name,
			Group:         strings.TrimSpace(stringFieldAny(m, "Group")),
			Memo:          strings.TrimSpace(stringFieldAny(m, "Memo")),
			AuthorityList: stringSliceFromAny(m["AuthorityList"]),
			Reserved:      boolFieldAny(m, "Reserved"),
			Sharable:      boolFieldAny(m, "Sharable"),
			NoMD5:         boolFieldAny(m, "NoMD5"),
		})
	}
	return out
}

func parseDeviceUserGroups(resp map[string]any) []DeviceUserGroup {
	if resp == nil {
		return []DeviceUserGroup{}
	}
	var rawArr []any
	for _, k := range []string{"Groups", "GetAllGroup", "Group"} {
		if arr, ok := resp[k].([]any); ok {
			rawArr = arr
			break
		}
	}
	if len(rawArr) == 0 {
		return []DeviceUserGroup{}
	}
	out := make([]DeviceUserGroup, 0, len(rawArr))
	for _, item := range rawArr {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name := strings.TrimSpace(stringFieldAny(m, "Name", "GroupName"))
		if name == "" {
			continue
		}
		out = append(out, DeviceUserGroup{
			Name:          name,
			Memo:          strings.TrimSpace(stringFieldAny(m, "Memo")),
			AuthorityList: stringSliceFromAny(m["AuthorityList"]),
		})
	}
	return out
}

func parseAuthorityList(resp map[string]any) []string {
	if resp == nil {
		return []string{}
	}
	for _, k := range []string{"AuthorityList", "FullAuthorityList", "GetAllAuthority"} {
		if list := stringSliceFromAny(resp[k]); len(list) > 0 {
			return list
		}
	}
	return []string{}
}

func buildAddUserPayload(req AddUserRequest) (map[string]any, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errors.New("xiongmai: AddUser requires a non-empty username")
	}
	group := strings.TrimSpace(req.Group)
	if group == "" {
		group = "user"
	}
	authList := req.AuthorityList
	if authList == nil {
		authList = []string{}
	}
	return map[string]any{
		"Name":          name,
		"Password":      MD5_8(req.Password),
		"Group":         group,
		"Memo":          req.Memo,
		"AuthorityList": authList,
		"Reserved":      false,
		"Sharable":      req.Sharable,
		"NoMD5":         false,
	}, nil
}
