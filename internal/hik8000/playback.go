package hik8000

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/dahua"
)

// Recording search & VOD playback/download wire opcodes (HCNetSDK v6.1.9.4,
// libHCPlayBack.so / libHCCoreDevCfg.so; see docs/PROTOCOL-HIKVISION.md).
const (
	CmdFindFileLegacy uint32 = 0x00030100 // FindFile (devVer < 0x0300209c)
	CmdFindFileV30    uint32 = 0x00111040 // FindFile_V30 / V40 (primary)
	CmdFindFileV50    uint32 = 0x00111042 // FindFile_V50 (bySupport7 & 0x08 only)

	CmdGetFileByName uint32 = 0x00030101 // GetFileByName / PlayBackByName v1
	CmdGetFileByTime uint32 = 0x00030102 // GetFileByTime (byDownload=1) / PlayBackByTime (byDownload=0)

	CmdPlayStart     uint32 = 0x00030103 // NET_DVR_PLAYSTART (mandatory after setup ACK)
	CmdPlayStop      uint32 = 0x00030104 // NET_DVR_PLAYSTOP
	CmdPlaySetPos    uint32 = 0x00030105 // NET_DVR_PLAYSETPOS
	CmdPlayPause     uint32 = 0x00030107 // NET_DVR_PLAYPAUSE
	CmdPlayRestart   uint32 = 0x00030108 // NET_DVR_PLAYRESTART
	CmdPlayHeartbeat uint32 = 0x00030109 // VOD heartbeat (every 5000 ms)
	CmdPlaySetTime   uint32 = 0x00030120 // NET_DVR_PLAYSETTIME
	CmdPlaySetSpeed  uint32 = 0x00030122 // NET_DVR_SETSPEED
	CmdPlayFast      uint32 = 0x00030130 // NET_DVR_PLAYFAST / PLAYNORMAL multiplier
)

// Long-link chunk dwStatus values (CSearchBaseSession::RecvDataCallBack and
// CVODStreamBase::RecvDataCallBack).
const (
	ChunkSearchError    uint32 = 0x0E // ERRORDATA (search exception)
	ChunkSysHeader      uint32 = 0x13 // 40-byte IMKH system header
	ChunkStreamData     uint32 = 0x14 // media bytes (MPEG-PS / Hik-RTP)
	ChunkAllFileEnd     uint32 = 0x15 // PLAYBACK_ALLFILEEND (clean EOF)
	ChunkSearching      uint32 = 0x19 // NET_DVR_ISFINDING
	ChunkSearchFinished uint32 = 0x1A // SEARCH_FINISHED (NOMOREFILE / NOFILE)
	ChunkFileData       uint32 = 0x1B // batch of file-info entries
	ChunkNoResource     uint32 = 0x20 // PLAYBACK_DVR_NO_RESOURCE
	ChunkStreamAltA     uint32 = 0x5A // alternate media data
	ChunkStreamAltB     uint32 = 0x5B // alternate media data
	ChunkProgress       uint32 = 0x5C // BE32(playedLow) + BE32(playedHigh)
	ChunkTotalSize      uint32 = 0x5D // BE32(totalLow) + BE32(totalHigh & 0x7FFFFFFF)
	ChunkStatusWord     uint32 = 0x5F // BE32(status)
	ChunkStreamDrawA    uint32 = 0x4B1
	ChunkStreamDrawB    uint32 = 0x4B2
)

const (
	// maxLongLinkChunk bounds one streamed chunk (header included). Clamped as
	// uint32 BEFORE any int conversion so a hostile 0xFFFFFFFF length can never
	// overflow int on 32-bit ARMv7 builds.
	maxLongLinkChunk uint32 = 4 << 20

	findFileV30ReqSize     = 0x94
	findFileLegacyReqSize  = 0x50
	fileInfoV30Size        = 0x50
	fileInfoLegacySize     = 0x2C
	getFileByTimeReqSize   = 0x40
	defaultFindMaxFiles    = 4096
	defaultFindIdleTimeout = 20 * time.Second
	defaultVODHeartbeat    = 5 * time.Second
	defaultVODReadIdle     = 20 * time.Second
	vodStopWriteTimeout    = time.Second
	vodWriteTimeout        = 3 * time.Second
	setupReplyMaxPayload   = 64 << 10
)

// Sentinel errors for recording search and VOD playback.
var (
	ErrSearchFailed      = errors.New("hik8000: device reported recording search exception (0x0E)")
	ErrPlaybackNoRes     = errors.New("hik8000: device has no playback resource (0x20 NET_DVR_DVRNORESOURCE)")
	ErrPlaybackTruncated = errors.New("hik8000: playback stream closed before end-of-file marker (0x15)")
	ErrChunkTooLarge     = errors.New("hik8000: long-link chunk length out of range")
)

// Record types decoded from the last two ASCII digits of sFileName
// (CSearchFileSession::AnalyticalRecordType).
const (
	RecordTypeScheduled = 0
	RecordTypeMotion    = 1
	RecordTypeAlarm     = 2
	RecordTypeCommand   = 5
	RecordTypeManual    = 6
	RecordTypeEvent     = 13 // EZVIZ all-day / event segment
)

// RecordTypeName returns a short English label for a parsed record type.
func RecordTypeName(t int) string {
	switch t {
	case RecordTypeScheduled:
		return "Scheduled"
	case RecordTypeMotion:
		return "Motion"
	case RecordTypeAlarm:
		return "Alarm"
	case RecordTypeCommand:
		return "Command"
	case RecordTypeManual:
		return "Manual"
	case RecordTypeEvent:
		return "Event"
	case -1:
		return "Unknown"
	default:
		return fmt.Sprintf("Type%02d", t)
	}
}

// ---------------------------------------------------------------------------
// Device-local wall-clock pseudo-Unix timestamps (HPR_ExpTimeFromTimeGMT).
// ---------------------------------------------------------------------------

// PseudoUnixFromWallClock encodes t's wall-clock calendar fields (whatever its
// Location) as the device's pseudo-Unix seconds: the fields are reinterpreted
// as if they were UTC. Never apply a timezone offset here.
func PseudoUnixFromWallClock(t time.Time) uint32 {
	u := time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC).Unix()
	if u < 0 {
		return 0
	}
	if u > int64(^uint32(0)) {
		return ^uint32(0)
	}
	return uint32(u)
}

// WallClockFromPseudoUnix decodes a device pseudo-Unix timestamp back into the
// same wall-clock calendar fields placed in loc (time.Local when nil). It
// deliberately does NOT call .In(loc), which would shift by loc's UTC offset.
func WallClockFromPseudoUnix(raw uint32, loc *time.Location) time.Time {
	if loc == nil {
		loc = time.Local
	}
	u := time.Unix(int64(raw), 0).UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), u.Hour(), u.Minute(), u.Second(), 0, loc)
}

// putNetTime writes NET_DVR_TIME (6 × BE32: Y, M, D, h, m, s) using t's
// wall-clock fields verbatim (device-local time, no conversion).
func putNetTime(dst []byte, t time.Time) {
	binary.BigEndian.PutUint32(dst[0:4], uint32(t.Year()))
	binary.BigEndian.PutUint32(dst[4:8], uint32(t.Month()))
	binary.BigEndian.PutUint32(dst[8:12], uint32(t.Day()))
	binary.BigEndian.PutUint32(dst[12:16], uint32(t.Hour()))
	binary.BigEndian.PutUint32(dst[16:20], uint32(t.Minute()))
	binary.BigEndian.PutUint32(dst[20:24], uint32(t.Second()))
}

// ---------------------------------------------------------------------------
// Long-link chunk framing.
// ---------------------------------------------------------------------------

// readLongLinkChunk reads one BE32(chunkLen inclusive) + BE32(status) + body
// chunk from r, reusing buf when large enough. The returned body aliases the
// returned buffer and is only valid until the next call.
func readLongLinkChunk(r io.Reader, buf []byte) (status uint32, body []byte, newBuf []byte, err error) {
	var hdr [8]byte
	if _, err = io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, buf, err
	}
	chunkLen := binary.BigEndian.Uint32(hdr[0:4])
	status = binary.BigEndian.Uint32(hdr[4:8])
	if chunkLen < 8 || chunkLen > maxLongLinkChunk {
		return status, nil, buf, fmt.Errorf("%w: len=0x%08x status=0x%x", ErrChunkTooLarge, chunkLen, status)
	}
	n := int(chunkLen - 8) // safe: chunkLen <= 4 MiB
	if cap(buf) < n {
		buf = make([]byte, n)
	}
	body = buf[:n]
	if n > 0 {
		if _, err = io.ReadFull(r, body); err != nil {
			if errors.Is(err, io.EOF) {
				err = io.ErrUnexpectedEOF
			}
			return status, nil, buf, err
		}
	}
	return status, body, buf, nil
}

// readChunkWithDeadline reads one chunk using an idle deadline and ctx cancel.
// Used by single-goroutine long-link sessions (FindFiles).
func readChunkWithDeadline(ctx context.Context, conn net.Conn, buf []byte, idle time.Duration) (uint32, []byte, []byte, error) {
	dl := time.Now().Add(idle)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
		dl = cdl
	}
	_ = conn.SetReadDeadline(dl)
	stop := bindContextCancel(ctx, func() { _ = conn.SetReadDeadline(time.Now()) })
	st, body, nb, err := readLongLinkChunk(conn, buf)
	stop()
	if err != nil {
		if cerr := ctxErrForTimeout(ctx, err); cerr != nil {
			return st, nil, nb, cerr
		}
	}
	return st, body, nb, err
}

// ctxErrForTimeout maps a read error to the context error when the context is
// done or its deadline (which was used as the socket deadline) has passed.
func ctxErrForTimeout(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		if cdl, ok := ctx.Deadline(); ok && !time.Now().Before(cdl) {
			return context.DeadlineExceeded
		}
	}
	return nil
}

// openLongLink dials a dedicated socket, sends one post-login setup command
// with forceEncrypt=false (FindFile / VOD setup are exempt from msgEncrypt),
// reads the standard 16-byte setup respFrame, decrypts it when dwFlags bit 24
// is set, and returns the still-open connection on dwStatus == 1.
func (c *Client) openLongLink(ctx context.Context, cmd uint32, payload []byte) (net.Conn, respFrame, sessionSnapshot, error) {
	snap, err := c.snapshotSession()
	if err != nil {
		return nil, respFrame{}, snap, err
	}
	dl := c.effectiveDeadline(ctx)
	dialCtx, dialCancel := context.WithDeadline(ctx, dl)
	conn, err := c.dialAddr(dialCtx, snap.port, snap.useTLS)
	dialCancel()
	if err != nil {
		return nil, respFrame{}, snap, err
	}
	frame := buildStdFrame(snap, cmd, payload, localIPFromConn(conn), false)
	if err := writeAllContext(ctx, conn, frame, dl); err != nil {
		_ = conn.Close()
		return nil, respFrame{}, snap, fmt.Errorf("hik8000: write cmd 0x%x: %w", cmd, err)
	}
	rf, err := readRespFrame(ctx, conn, dl, setupReplyMaxPayload)
	if err != nil {
		_ = conn.Close()
		if ctx.Err() != nil {
			return nil, respFrame{}, snap, ctx.Err()
		}
		return nil, respFrame{}, snap, fmt.Errorf("hik8000: read cmd 0x%x setup: %w", cmd, err)
	}
	if (rf.Flags&0x01000000) != 0 && len(rf.Payload) > 0 {
		decryptMessageECBInPlace(rf.Payload, snap.sessionKey)
	}
	if rf.Status != 1 {
		_ = conn.Close()
		return nil, rf, snap, newStatusError(cmd, rf)
	}
	return conn, rf, snap, nil
}

// ---------------------------------------------------------------------------
// Recording search (FindFile_V30 0x111040, legacy 0x30100 fallback).
// ---------------------------------------------------------------------------

// FindFilesOptions tunes a recording search. The zero value searches all
// record types, locked and unlocked, on the main stream, in time.Local.
type FindFilesOptions struct {
	// FileType filters by record type when FilterFileType is true
	// (0=scheduled, 1=motion, 2=alarm, 6=manual); otherwise 0xFF = all.
	FileType       uint8
	FilterFileType bool
	// LockedOnly / UnlockedOnly filter dwIsLocked (default 0xFF = all).
	LockedOnly   bool
	UnlockedOnly bool
	// StreamType: 0=main (default), 1=sub, 2=third, 0xFF=all.
	StreamType uint8
	// Location interprets device wall-clock timestamps (default time.Local).
	Location *time.Location
	// MaxFiles caps the number of collected entries (default 4096).
	MaxFiles int
	// IdleTimeout bounds the wait for each streamed chunk (default 20s).
	IdleTimeout time.Duration
}

// RecordFile is one recorded segment returned by FindFiles.
type RecordFile struct {
	FileName     string
	Start        time.Time // device-local wall clock (in FindFilesOptions.Location)
	End          time.Time
	StartRaw     uint32 // raw pseudo-Unix wire value
	StopRaw      uint32
	Size         int64
	FileType     int // parsed from sFileName (-1 when unknown)
	Locked       bool
	StreamType   uint8
	HasFileIndex bool
	FileIndex    uint32
}

// Duration returns End - Start (never negative).
func (r RecordFile) Duration() time.Duration {
	if d := r.End.Sub(r.Start); d > 0 {
		return d
	}
	return 0
}

// recordTypeFromFileName mirrors AnalyticalRecordType: last two ASCII digits
// at offset 17 (len 19), offset 20 (len 22), else len-2.
func recordTypeFromFileName(name string) int {
	n := len(name)
	if n < 2 {
		return -1
	}
	off := n - 2
	switch n {
	case 19:
		off = 17
	case 22:
		off = 20
	}
	a, b := name[off], name[off+1]
	if a < '0' || a > '9' || b < '0' || b > '9' {
		return -1
	}
	return int(a-'0')*10 + int(b-'0')
}

func buildFindFileV30Req(channel1 int, start, end time.Time, o FindFilesOptions) []byte {
	req := make([]byte, findFileV30ReqSize)
	binary.BigEndian.PutUint32(req[0x00:0x04], uint32(channel1))
	fileType := uint32(0xFF)
	if o.FilterFileType {
		fileType = uint32(o.FileType)
	}
	binary.BigEndian.PutUint32(req[0x04:0x08], fileType)
	locked := uint32(0xFF)
	switch {
	case o.LockedOnly:
		locked = 1
	case o.UnlockedOnly:
		locked = 0
	}
	binary.BigEndian.PutUint32(req[0x08:0x0C], locked)
	// 0x0C dwUseCardNo = 0, 0x10..0x23 sCardNumber zero-filled.
	putNetTime(req[0x24:0x3C], start)
	putNetTime(req[0x3C:0x54], end)
	// 0x54 byDrawFrame=0, 0x55 byFindType=0, 0x56 byQuickSearch=0, 0x57=0,
	// 0x58 dwVolumeNum=0, 0x5C GUID, 0x6C special info: all zero.
	st := o.StreamType
	if st == 0xFE {
		st = 0
	}
	req[0x74] = st
	// 0x75 byAudioFile=0 (video), 0x76..0x93 reserved.
	return req
}

func buildFindFileLegacyReq(channel1 int, start, end time.Time, o FindFilesOptions) []byte {
	req := make([]byte, findFileLegacyReqSize)
	binary.BigEndian.PutUint32(req[0x00:0x04], uint32(channel1))
	fileType := uint32(0xFF)
	if o.FilterFileType {
		fileType = uint32(o.FileType)
	}
	binary.BigEndian.PutUint32(req[0x04:0x08], fileType)
	putNetTime(req[0x20:0x38], start)
	putNetTime(req[0x38:0x50], end)
	return req
}

// parseFileInfo decodes one INTER_FILEINFO_V30 (80B) or INTER_FILEINFO (44B,
// exact prefix) entry; e must be at least stride bytes (zero padded).
func parseFileInfo(e []byte, stride int, loc *time.Location) RecordFile {
	name := strings.TrimSpace(string(trimAtNUL(e[0x00:0x20])))
	startRaw := binary.BigEndian.Uint32(e[0x20:0x24])
	stopRaw := binary.BigEndian.Uint32(e[0x24:0x28])
	rf := RecordFile{
		FileName: name,
		StartRaw: startRaw,
		StopRaw:  stopRaw,
		Start:    WallClockFromPseudoUnix(startRaw, loc),
		End:      WallClockFromPseudoUnix(stopRaw, loc),
		Size:     int64(binary.BigEndian.Uint32(e[0x28:0x2C])),
		FileType: recordTypeFromFileName(name),
	}
	if stride >= fileInfoV30Size {
		rf.Locked = e[0x4C] == 1
		rf.HasFileIndex = e[0x4D] == 1
		if rf.HasFileIndex {
			rf.FileIndex = binary.BigEndian.Uint32(e[0x2C:0x30])
		}
		rf.StreamType = e[0x4F]
	}
	return rf
}

// parseFileBatch decodes a 0x1B chunk body: BE32(entryCount) + entries.
func parseFileBatch(body []byte, stride int, loc *time.Location, limit int, out []RecordFile) []RecordFile {
	if len(body) < 4 {
		return out
	}
	count := binary.BigEndian.Uint32(body[0:4])
	data := body[4:]
	avail := uint32((len(data) + stride - 1) / stride)
	if count > avail {
		count = avail
	}
	entry := make([]byte, stride)
	for i := 0; i < int(count); i++ {
		if limit > 0 && len(out) >= limit {
			break
		}
		off := i * stride
		end := off + stride
		for j := range entry {
			entry[j] = 0
		}
		if end > len(data) {
			end = len(data)
		}
		copy(entry, data[off:end])
		rf := parseFileInfo(entry, stride, loc)
		// Drop corrupt pre-2000 SD-card recording stubs (e.g. 1970-01-01 00:00:26
		// with bogus 57-year duration observed on EZVIZ cameras).
		if rf.Start.Year() < 2000 || rf.End.Year() < 2000 {
			continue
		}
		out = append(out, rf)
	}
	return out
}

// FindFiles lists recorded segments on a 1-based channel overlapping
// [start, end] (device-local wall-clock times) using FindFile_V30 (0x111040)
// over a persistent long-link socket, falling back to legacy FindFile
// (0x30100) on pre-V30 firmware or NET_DVR_NOSUPPORT. The socket is simply
// closed when done (COM_FindClose sends no wire packet).
func (c *Client) FindFiles(ctx context.Context, channel1 int, start, end time.Time, opts FindFilesOptions) ([]RecordFile, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if channel1 <= 0 {
		return nil, fmt.Errorf("hik8000: FindFiles invalid channel %d (must be >= 1)", channel1)
	}
	if !end.After(start) {
		return nil, fmt.Errorf("hik8000: FindFiles end %s must be after start %s", end.Format(time.DateTime), start.Format(time.DateTime))
	}
	if opts.MaxFiles <= 0 {
		opts.MaxFiles = defaultFindMaxFiles
	}
	if opts.IdleTimeout <= 0 {
		opts.IdleTimeout = defaultFindIdleTimeout
	}
	if opts.Location == nil {
		opts.Location = time.Local
	}

	c.mu.Lock()
	devVer := c.devVer
	c.mu.Unlock()

	if devVer != 0 && devVer < devVerV30 {
		return c.findFilesWith(ctx, CmdFindFileLegacy, buildFindFileLegacyReq(channel1, start, end, opts), fileInfoLegacySize, opts)
	}
	files, err := c.findFilesWith(ctx, CmdFindFileV30, buildFindFileV30Req(channel1, start, end, opts), fileInfoV30Size, opts)
	if err != nil && errors.Is(err, ErrUnsupported) && ctx.Err() == nil {
		legacy, lerr := c.findFilesWith(ctx, CmdFindFileLegacy, buildFindFileLegacyReq(channel1, start, end, opts), fileInfoLegacySize, opts)
		if lerr == nil {
			return legacy, nil
		}
		return nil, err
	}
	return files, err
}

func (c *Client) findFilesWith(ctx context.Context, cmd uint32, req []byte, stride int, opts FindFilesOptions) ([]RecordFile, error) {
	conn, _, _, err := c.openLongLink(ctx, cmd, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()

	out := make([]RecordFile, 0, 64)
	var buf []byte
	for {
		st, body, nb, rerr := readChunkWithDeadline(ctx, conn, buf, opts.IdleTimeout)
		buf = nb
		if rerr != nil {
			if errors.Is(rerr, context.Canceled) || errors.Is(rerr, context.DeadlineExceeded) {
				return nil, rerr
			}
			return nil, fmt.Errorf("hik8000: FindFile 0x%x read chunk: %w", cmd, rerr)
		}
		switch st {
		case ChunkSearching:
			continue
		case ChunkFileData:
			out = parseFileBatch(body, stride, opts.Location, opts.MaxFiles, out)
			if len(out) >= opts.MaxFiles {
				return out, nil
			}
		case ChunkSearchFinished:
			return out, nil
		case ChunkSearchError:
			return nil, ErrSearchFailed
		default:
			// Unknown/idle status: keep reading (bounded by idle timeout + ctx).
		}
	}
}

// ---------------------------------------------------------------------------
// VOD playback / download (GetFileByTime / PlayBackByTime 0x30102,
// GetFileByName 0x30101).
// ---------------------------------------------------------------------------

// PlaybackOptions configures a VOD playback/download session.
type PlaybackOptions struct {
	// Download selects GetFileByTime (byDownload=1, full-speed export) instead
	// of PlayBackByTime (byDownload=0). DownloadByTime always forces true.
	Download bool
	// StreamType: 0=main (default), 1=sub, 2=third.
	StreamType uint8
	// DrawFrame requests I-frames only (byDrawFrame=1).
	DrawFrame bool
	// FileIndex from a V40 FindFile entry (default 0).
	FileIndex uint32
	// StreamKey / StreamSecret / KeyDerivation optionally decrypt AES 3R/10R
	// encrypted PES/RTP frames (SD playback on EZVIZ CS-H6c is clear).
	StreamKey     *[16]byte
	StreamSecret  string
	KeyDerivation StreamKeyDerivation
	// AllowEncryptedRaw emits encrypted frames raw when no key is configured.
	AllowEncryptedRaw bool
	// HeartbeatInterval for 0x30109 keepalives (default 5s).
	HeartbeatInterval time.Duration
	// ReadIdleTimeout bounds the wait for each streamed chunk (default 20s).
	ReadIdleTimeout time.Duration
	// MaxBytes (DownloadByName only) stops after this many media bytes; 0 = unlimited.
	MaxBytes int64
}

// PlaybackSetupInfo holds non-secret fields parsed from the setup reply.
type PlaybackSetupInfo struct {
	TotalBytes  uint64 // may be 0 until 0x13/0x5D arrives
	HeadLen     uint32
	TotalFrames uint32 // GetFileByName only
	TotalTime   uint32 // GetFileByName only (seconds)
}

// PlaybackSysInfo holds the metadata carried in front of IMKH in chunk 0x13.
type PlaybackSysInfo struct {
	TotalBytes uint32 // exact clip byte size (live-verified on EZVIZ CS-H6c)
	Seconds    uint32
	Frames     uint32
}

type vodEvent int

const (
	vodEventHeader vodEvent = iota + 1
	vodEventMedia
	vodEventEnd
)

// PlaybackSession is an active Port 8000 / TLS 8443 VOD long-link session.
// ReadFrame demuxes MPEG-PS (IMKH SysFormat 2) or Hik-RTP (SysFormat 4) into
// dahua.MediaFrame units. ReadFrame is not safe for concurrent use; Close may
// be called from any goroutine and is idempotent.
type PlaybackSession struct {
	client     *Client
	ownsClient bool
	conn       net.Conn
	cmd        uint32
	channel    int

	setup     PlaybackSetupInfo
	header    IMKHHeader
	hasHeader bool
	sysInfo   PlaybackSysInfo

	ro        PlaybackOptions
	readIdle  time.Duration
	chunkBuf  []byte
	demux     streamDemuxer
	pending   []dahua.MediaFrame
	stickyErr error
	ended     bool

	played    atomic.Uint64
	total     atomic.Uint64
	mediaRecv atomic.Uint64

	writeMu    sync.Mutex
	deadlineMu sync.Mutex // guards closed + conn deadline updates (never held across I/O)
	closed     atomic.Bool
	closeOnce  sync.Once
	hbStop     chan struct{}
	hbDone     chan struct{}
	hbRunning  bool
}

func buildGetFileByTimeReq(channel1 int, start, end time.Time, o PlaybackOptions) []byte {
	req := make([]byte, getFileByTimeReqSize)
	binary.BigEndian.PutUint32(req[0x00:0x04], uint32(channel1))
	putNetTime(req[0x04:0x1C], start)
	putNetTime(req[0x1C:0x34], end)
	if o.DrawFrame {
		req[0x34] = 1
	}
	if o.Download {
		req[0x35] = 1
	}
	// 0x36 byVolumeType=0, 0x37 byVolumeNum=0.
	binary.BigEndian.PutUint32(req[0x38:0x3C], o.FileIndex)
	req[0x3C] = o.StreamType
	// 0x3D byAudioFile=0, 0x3E byCourseFile=0, 0x3F byOptimalStreamType=0.
	return req
}

func parseTimeSetupReply(p []byte) PlaybackSetupInfo {
	var info PlaybackSetupInfo
	if len(p) >= 8 {
		lo := uint64(binary.BigEndian.Uint32(p[0:4]))
		hi := uint64(binary.BigEndian.Uint32(p[4:8]) & 0x7FFFFFFF)
		info.TotalBytes = hi<<32 | lo
	}
	if len(p) >= 0x1C {
		info.HeadLen = binary.BigEndian.Uint32(p[0x18:0x1C])
	}
	return info
}

func parseNameSetupReply(p []byte) (PlaybackSetupInfo, *IMKHHeader) {
	var info PlaybackSetupInfo
	if len(p) >= 0x10 {
		info.TotalBytes = uint64(binary.BigEndian.Uint32(p[0x00:0x04]))
		info.TotalFrames = binary.BigEndian.Uint32(p[0x04:0x08])
		info.TotalTime = binary.BigEndian.Uint32(p[0x08:0x0C])
		info.HeadLen = binary.BigEndian.Uint32(p[0x0C:0x10])
	}
	if info.HeadLen == imkhHeaderSize && len(p) >= 0x10+imkhHeaderSize {
		if h, err := ParseIMKHHeader(p[0x10 : 0x10+imkhHeaderSize]); err == nil {
			return info, &h
		}
	}
	return info, nil
}

// OpenPlaybackByTime starts a VOD session for [start, end] (device-local wall
// clock) on a 1-based channel: 0x30102 setup (msgEncrypt-exempt), mandatory
// 0x30103 PLAYSTART, and a 0x30109 heartbeat every 5 s. Close sends 0x30104.
func (c *Client) OpenPlaybackByTime(ctx context.Context, channel1 int, start, end time.Time, opts PlaybackOptions) (*PlaybackSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if channel1 <= 0 {
		return nil, fmt.Errorf("hik8000: OpenPlaybackByTime invalid channel %d (must be >= 1)", channel1)
	}
	if !end.After(start) {
		return nil, fmt.Errorf("hik8000: OpenPlaybackByTime end %s must be after start %s", end.Format(time.DateTime), start.Format(time.DateTime))
	}
	conn, rf, _, err := c.openLongLink(ctx, CmdGetFileByTime, buildGetFileByTimeReq(channel1, start, end, opts))
	if err != nil {
		return nil, fmt.Errorf("hik8000: playback ch=%d: %w", channel1, err)
	}
	s := c.newPlaybackSession(conn, CmdGetFileByTime, channel1, opts)
	s.setup = parseTimeSetupReply(rf.Payload)
	if s.setup.TotalBytes > 0 {
		s.total.Store(s.setup.TotalBytes)
	}
	if err := s.start(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

// OpenPlaybackByName starts a VOD session for one recorded file by name
// (0x30101, raw ASCII sFileName without NUL).
func (c *Client) OpenPlaybackByName(ctx context.Context, fileName string, opts PlaybackOptions) (*PlaybackSession, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	name := strings.TrimSpace(fileName)
	if name == "" || len(name) > 96 || strings.ContainsRune(name, 0) {
		return nil, fmt.Errorf("hik8000: OpenPlaybackByName invalid file name")
	}
	conn, rf, _, err := c.openLongLink(ctx, CmdGetFileByName, []byte(name))
	if err != nil {
		return nil, fmt.Errorf("hik8000: playback by name: %w", err)
	}
	s := c.newPlaybackSession(conn, CmdGetFileByName, 0, opts)
	info, hdr := parseNameSetupReply(rf.Payload)
	s.setup = info
	if info.TotalBytes > 0 {
		s.total.Store(info.TotalBytes)
	}
	if hdr != nil {
		s.header = *hdr
		s.hasHeader = true
	}
	if err := s.start(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (c *Client) newPlaybackSession(conn net.Conn, cmd uint32, channel1 int, opts PlaybackOptions) *PlaybackSession {
	if opts.HeartbeatInterval <= 0 {
		opts.HeartbeatInterval = defaultVODHeartbeat
	}
	if opts.ReadIdleTimeout <= 0 {
		opts.ReadIdleTimeout = defaultVODReadIdle
	}
	return &PlaybackSession{
		client:   c,
		conn:     conn,
		cmd:      cmd,
		channel:  channel1,
		ro:       opts,
		readIdle: opts.ReadIdleTimeout,
	}
}

func (s *PlaybackSession) start(ctx context.Context) error {
	var off [4]byte // BE32(offset = 0)
	if err := s.sendControl(ctx, CmdPlayStart, off[:], vodWriteTimeout, false); err != nil {
		return fmt.Errorf("hik8000: send PLAYSTART: %w", err)
	}
	s.startHeartbeat(s.ro.HeartbeatInterval)
	return nil
}

// sendControl writes one PlayBackControl frame on the VOD socket (no reply is
// expected). force=true bypasses the closed check (used for the final PLAYSTOP).
func (s *PlaybackSession) sendControl(ctx context.Context, cmd uint32, payload []byte, timeout time.Duration, force bool) error {
	if s.client == nil {
		return ErrClientClosed
	}
	snap, err := s.client.snapshotSession()
	if err != nil {
		return err
	}
	frame := buildStdFrame(snap, cmd, payload, localIPFromConn(s.conn), false)

	s.writeMu.Lock()
	defer s.writeMu.Unlock()

	dl := time.Now().Add(timeout)
	if ctx != nil {
		if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
			dl = cdl
		}
	}
	s.deadlineMu.Lock()
	if !force && s.closed.Load() {
		s.deadlineMu.Unlock()
		return ErrClientClosed
	}
	_ = s.conn.SetWriteDeadline(dl)
	s.deadlineMu.Unlock()

	_, err = s.conn.Write(frame)

	s.deadlineMu.Lock()
	if !s.closed.Load() {
		_ = s.conn.SetWriteDeadline(time.Time{})
	}
	s.deadlineMu.Unlock()
	return err
}

func (s *PlaybackSession) startHeartbeat(interval time.Duration) {
	if interval <= 0 {
		return
	}
	s.hbStop = make(chan struct{})
	s.hbDone = make(chan struct{})
	s.hbRunning = true
	stopCh, doneCh := s.hbStop, s.hbDone
	go func() {
		defer close(doneCh)
		t := time.NewTicker(interval)
		defer t.Stop()
		var zero [4]byte
		for {
			select {
			case <-stopCh:
				return
			case <-t.C:
				if err := s.sendControl(context.Background(), CmdPlayHeartbeat, zero[:], vodWriteTimeout, false); err != nil {
					return
				}
			}
		}
	}()
}

// SetSpeed sends NET_DVR_PLAYFAST/PLAYNORMAL (0x30130) with a multiplier
// (1 = normal, 2, 4, 8, 16). Only meaningful in PlayBackByTime mode.
func (s *PlaybackSession) SetSpeed(ctx context.Context, multiplier uint32) error {
	var p [4]byte
	binary.BigEndian.PutUint32(p[:], multiplier)
	return s.sendControl(ctx, CmdPlayFast, p[:], vodWriteTimeout, false)
}

// Header returns the IMKH system header (valid once HasHeader reports true).
func (s *PlaybackSession) Header() IMKHHeader { return s.header }

// HasHeader reports whether an IMKH header has been received.
func (s *PlaybackSession) HasHeader() bool { return s.hasHeader }

// Setup returns non-secret fields from the setup reply.
func (s *PlaybackSession) Setup() PlaybackSetupInfo { return s.setup }

// SysInfo returns the clip metadata carried in the 0x13 chunk (if any).
func (s *PlaybackSession) SysInfo() PlaybackSysInfo { return s.sysInfo }

// MediaBytes returns the number of media payload bytes received so far.
func (s *PlaybackSession) MediaBytes() uint64 { return s.mediaRecv.Load() }

// Progress returns (played, total) bytes as last reported by the device.
func (s *PlaybackSession) Progress() (played, total uint64) {
	return s.played.Load(), s.total.Load()
}

// EncryptMode returns the last non-zero stream encryption mode (0 = clear).
func (s *PlaybackSession) EncryptMode() uint8 {
	if s.demux == nil {
		return 0
	}
	return s.demux.LastEncryptMode()
}

// readChunk reads one long-link chunk honoring the idle timeout, ctx
// cancellation, and concurrent Close.
func (s *PlaybackSession) readChunk(ctx context.Context) (uint32, []byte, error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	dl := time.Now().Add(s.readIdle)
	if cdl, ok := ctx.Deadline(); ok && cdl.Before(dl) {
		dl = cdl
	}
	s.deadlineMu.Lock()
	if s.closed.Load() {
		s.deadlineMu.Unlock()
		return 0, nil, ErrClientClosed
	}
	_ = s.conn.SetReadDeadline(dl)
	s.deadlineMu.Unlock()

	stop := bindContextCancel(ctx, func() {
		s.deadlineMu.Lock()
		_ = s.conn.SetReadDeadline(time.Now())
		s.deadlineMu.Unlock()
	})
	st, body, nb, err := readLongLinkChunk(s.conn, s.chunkBuf)
	stop()
	s.chunkBuf = nb

	s.deadlineMu.Lock()
	if !s.closed.Load() {
		_ = s.conn.SetReadDeadline(time.Time{})
	}
	s.deadlineMu.Unlock()

	if err != nil {
		if s.closed.Load() {
			return 0, nil, ErrClientClosed
		}
		if cerr := ctxErrForTimeout(ctx, err); cerr != nil {
			return 0, nil, cerr
		}
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return 0, nil, fmt.Errorf("%w: %w", ErrPlaybackTruncated, err)
		}
		return 0, nil, fmt.Errorf("hik8000: playback read chunk: %w", err)
	}
	return st, body, nil
}

// next returns the next meaningful VOD event: header, media bytes, or end.
func (s *PlaybackSession) next(ctx context.Context) (vodEvent, []byte, error) {
	if s.ended {
		return vodEventEnd, nil, nil
	}
	for {
		st, body, err := s.readChunk(ctx)
		if err != nil {
			return 0, nil, err
		}
		switch st {
		case ChunkSysHeader:
			if s.parseSysHeader(body) {
				return vodEventHeader, nil, nil
			}
		case ChunkStreamData, ChunkStreamAltA, ChunkStreamAltB, ChunkStreamDrawA, ChunkStreamDrawB:
			if len(body) == 0 {
				continue
			}
			s.mediaRecv.Add(uint64(len(body)))
			return vodEventMedia, body, nil
		case ChunkAllFileEnd:
			s.ended = true
			return vodEventEnd, nil, nil
		case ChunkNoResource:
			return 0, nil, ErrPlaybackNoRes
		case ChunkProgress:
			if len(body) >= 8 {
				lo := uint64(binary.BigEndian.Uint32(body[0:4]))
				hi := uint64(binary.BigEndian.Uint32(body[4:8]))
				s.played.Store(hi<<32 | lo)
			}
		case ChunkTotalSize:
			if len(body) >= 8 {
				lo := uint64(binary.BigEndian.Uint32(body[0:4]))
				hi := uint64(binary.BigEndian.Uint32(body[4:8]) & 0x7FFFFFFF)
				s.total.Store(hi<<32 | lo)
			}
		default:
			// 0x5F status word and unknown statuses are informational.
		}
	}
}

// parseSysHeader parses a 0x13 chunk: BE32 totalBytes, BE32 seconds,
// BE32 frames, BE32 headLen, then the 40-byte IMKH header.
func (s *PlaybackSession) parseSysHeader(body []byte) bool {
	if len(body) >= 16 {
		s.sysInfo = PlaybackSysInfo{
			TotalBytes: binary.BigEndian.Uint32(body[0:4]),
			Seconds:    binary.BigEndian.Uint32(body[4:8]),
			Frames:     binary.BigEndian.Uint32(body[8:12]),
		}
		if s.sysInfo.TotalBytes > 0 && s.total.Load() == 0 {
			s.total.Store(uint64(s.sysInfo.TotalBytes))
		}
	}
	var raw []byte
	if len(body) >= 16+imkhHeaderSize && bytes.Equal(body[16:20], []byte("IMKH")) {
		raw = body[16 : 16+imkhHeaderSize]
	} else if idx := bytes.Index(body, []byte("IMKH")); idx >= 0 && idx+imkhHeaderSize <= len(body) {
		raw = body[idx : idx+imkhHeaderSize]
	}
	if raw == nil {
		return false
	}
	h, err := ParseIMKHHeader(raw)
	if err != nil {
		return false
	}
	s.header = h
	s.hasHeader = true
	return true
}

func (s *PlaybackSession) ensureDemux() {
	if s.demux != nil {
		return
	}
	var hdr *IMKHHeader
	if s.hasHeader {
		h := s.header
		hdr = &h
	}
	ch := s.channel
	if ch <= 0 || ch > 255 {
		ch = 1
	}
	if hdr != nil && hdr.SysFormat == 4 {
		s.demux = NewHikRTPDemuxer(hdr, uint8(ch))
	} else {
		s.demux = NewMPEGPSDemuxer(hdr, uint8(ch))
	}
	s.demux.SetAllowEncryptedRaw(s.ro.AllowEncryptedRaw)
	if s.ro.StreamKey != nil {
		s.demux.SetStreamKey(*s.ro.StreamKey)
	} else if s.ro.StreamSecret != "" {
		s.demux.SetStreamKey(DeriveStreamKey(s.ro.StreamSecret, s.ro.KeyDerivation))
	}
}

// ReadFrame returns the next demuxed video/audio frame. It returns io.EOF
// after the device's 0x15 end-of-file marker once all buffered frames
// (including the final flushed video access unit) have been delivered.
func (s *PlaybackSession) ReadFrame(ctx context.Context) (dahua.MediaFrame, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	for {
		if len(s.pending) > 0 {
			f := s.pending[0]
			s.pending = s.pending[1:]
			return f, nil
		}
		if s.stickyErr != nil {
			return dahua.MediaFrame{}, s.stickyErr
		}
		ev, data, err := s.next(ctx)
		if err != nil {
			return dahua.MediaFrame{}, err
		}
		switch ev {
		case vodEventHeader:
			s.ensureDemux()
		case vodEventMedia:
			s.ensureDemux()
			frames, derr := s.demux.Feed(data)
			if derr != nil {
				s.stickyErr = derr
			}
			s.pending = append(s.pending, frames...)
		case vodEventEnd:
			if s.demux != nil {
				tail, ferr := s.demux.Flush()
				s.pending = append(s.pending, tail...)
				if ferr != nil {
					s.stickyErr = ferr
				}
			}
			if s.stickyErr == nil {
				s.stickyErr = io.EOF
			}
		}
	}
}

// Close sends PLAYSTOP (0x30104, bounded 1 s deadline), stops the heartbeat,
// and closes the VOD socket. Safe to call multiple times and concurrently
// with a blocked ReadFrame.
func (s *PlaybackSession) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		// Mark closed and unblock any pending reader under deadlineMu so no
		// reader/heartbeat can overwrite the expired deadline afterwards.
		s.deadlineMu.Lock()
		s.closed.Store(true)
		if s.conn != nil {
			_ = s.conn.SetReadDeadline(time.Now())
		}
		s.deadlineMu.Unlock()

		if s.hbRunning {
			close(s.hbStop)
			<-s.hbDone
			s.hbRunning = false
		}

		if s.conn != nil {
			var zero [4]byte
			_ = s.sendControl(context.Background(), CmdPlayStop, zero[:], vodStopWriteTimeout, true)
			s.deadlineMu.Lock()
			_ = s.conn.SetDeadline(time.Now())
			s.deadlineMu.Unlock()
			_ = s.conn.Close()
		}
		if s.ownsClient && s.client != nil {
			closeErr = s.client.Close()
		}
	})
	return closeErr
}

// DownloadByTime exports [start, end] (device-local wall clock) from a
// 1-based channel at full device speed (GetFileByTime, byDownload=1) and
// writes the native stream to w: the 40-byte IMKH header (from chunk 0x13)
// followed by the raw MPEG-PS / Hik-RTP media bytes. It returns the parsed
// IMKH header (nil if the device sent none) and nil on the clean 0x15 EOF.
func (c *Client) DownloadByTime(ctx context.Context, w io.Writer, channel1 int, start, end time.Time, opts PlaybackOptions) (*IMKHHeader, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	opts.Download = true
	s, err := c.OpenPlaybackByTime(ctx, channel1, start, end, opts)
	if err != nil {
		return nil, err
	}
	defer func() { _ = s.Close() }()
	return s.copyNative(ctx, w, 0)
}

// DownloadByName exports one recorded file by name (0x30101) and writes the
// native stream to w (IMKH header if the device provides one, then media
// bytes). Ends on 0x15 or when opts.MaxBytes media bytes have been written.
func (c *Client) DownloadByName(ctx context.Context, w io.Writer, fileName string, opts PlaybackOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	opts.Download = true
	s, err := c.OpenPlaybackByName(ctx, fileName, opts)
	if err != nil {
		return err
	}
	defer func() { _ = s.Close() }()
	_, err = s.copyNative(ctx, w, opts.MaxBytes)
	return err
}

func (s *PlaybackSession) copyNative(ctx context.Context, w io.Writer, maxBytes int64) (*IMKHHeader, error) {
	var hdr *IMKHHeader
	headerWritten := false
	writeHeader := func() error {
		if headerWritten || !s.hasHeader {
			return nil
		}
		headerWritten = true
		h := s.header
		hdr = &h
		_, err := w.Write(h.Raw[:])
		return err
	}
	var written int64
	for {
		ev, data, err := s.next(ctx)
		if err != nil {
			return hdr, err
		}
		switch ev {
		case vodEventHeader:
			if err := writeHeader(); err != nil {
				return hdr, err
			}
		case vodEventMedia:
			if err := writeHeader(); err != nil {
				return hdr, err
			}
			if maxBytes > 0 && written+int64(len(data)) > maxBytes {
				data = data[:maxBytes-written]
			}
			if _, err := w.Write(data); err != nil {
				return hdr, err
			}
			written += int64(len(data))
			if maxBytes > 0 && written >= maxBytes {
				return hdr, nil
			}
		case vodEventEnd:
			if err := writeHeader(); err != nil {
				return hdr, err
			}
			return hdr, nil
		}
	}
}
