package hik8000

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"
)

// Long-link format progress chunk dwStatus values verified from HCNetSDK v6.1.9.4
// libHCPlayBack.so (NetSDK::CFormatSession::ProcessRecvData).
const (
	ChunkFormatNoDisk     uint32 = 0x0C // 12: NET_DVR_NODISK (format failed)
	ChunkFormatDiskError  uint32 = 0x10 // 16: NET_DVR_DISK_ERROR (format failed / write-protect)
	ChunkFormatInProgress uint32 = 0x1C // 28: BE32(currentDisk) + BE32(percent 0..100)
	ChunkFormatSuccess    uint32 = 0x1D // 29: format completed successfully

	// FormatAllDisks (0xFF) instructs the device to format all installed disks.
	FormatAllDisks uint32 = 0xFF

	formatDiskV50ReqSize        = 0x30 // 48 bytes (ConvertFormatHddCond)
	defaultFormatReadTimeout    = 30 * time.Second
	defaultFormatOverallTimeout = 3 * time.Minute
)

// formatReadTimeout bounds each streamed progress chunk read (overrideable in tests).
var formatReadTimeout = defaultFormatReadTimeout

// ErrFormatFailed indicates that the device reported a storage formatting error.
var ErrFormatFailed = errors.New("hik8000: disk format failed")

// buildFormatDiskReq encodes the 4-byte legacy CmdFormatDisk (0x00030C00) payload:
// BE32(diskNo), where diskNo is the exact HDInfo.HDNo from CmdGetHDCfg (0x00111050).
func buildFormatDiskReq(diskNo uint32) []byte {
	var req [4]byte
	binary.BigEndian.PutUint32(req[0:4], diskNo)
	return req[:]
}

// buildFormatDiskV50Req encodes the 48-byte (0x30) INTER_FORMAT_HDD payload for
// CmdFormatDiskV50 (0x00030C01), verified against libHCPlayBack.so ConvertFormatHddCond
// and libHCCoreDevCfg.so Core_Ipv4_6Convert(dir=0, bHostOrder=0):
//
//	0x00..0x01: BE16(0x0030) struct size (48)
//	0x02..0x03: 0x00, 0x00
//	0x04..0x07: BE32(diskNo)
//	0x08..0x0B: IPv4 address [A, B, C, D] (network byte order, or 0 if none/IPv6)
//	0x0C..0x1B: IPv6 address (16 bytes, or 0 if IPv4/none)
//	0x1C..0x2F: 20 bytes reserved (zero)
func buildFormatDiskV50Req(diskNo uint32, locateIP net.IP) []byte {
	req := make([]byte, formatDiskV50ReqSize)
	binary.BigEndian.PutUint16(req[0x00:0x02], formatDiskV50ReqSize)
	binary.BigEndian.PutUint32(req[0x04:0x08], diskNo)
	if locateIP != nil {
		if v4 := locateIP.To4(); v4 != nil {
			copy(req[0x08:0x0C], v4)
		} else if v6 := locateIP.To16(); v6 != nil {
			copy(req[0x0C:0x1C], v6)
		}
	}
	return req
}

// FormatDisk formats a storage disk / SD card over a dedicated Port 8000 / TLS 8443
// long-link socket (NET_DVR_FormatDisk 0x00030C00 or NET_DVR_FormatDisk_V50 0x00030C01).
//
// Selection matches libHCPlayBack.so CFormatSession::Start: uses V50 (0x00030C01)
// when devSupport[8] & 0x80 (login wire offset 0x64 bit 7) is set, automatically
// falling back to legacy 0x00030C00 if the device rejects V50 as unsupported.
//
// diskNo must match the exact HDInfo.HDNo returned by GetHDCfg (e.g. 0 for SD-0,
// or FormatAllDisks = 0xFF). onProgress, if non-nil, is called on each 0x1C
// progress chunk with (currentDisk, percent).
func (c *Client) FormatDisk(ctx context.Context, diskNo uint32, onProgress func(disk, pct uint32)) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultFormatOverallTimeout)
		defer cancel()
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	c.mu.Lock()
	useV50 := (c.devInfo.SupportExt[8] & 0x80) != 0
	host := c.host
	c.mu.Unlock()

	var (
		conn net.Conn
		cmd  uint32
		err  error
	)
	if useV50 {
		cmd = CmdFormatDiskV50
		locateIP := net.ParseIP(strings.TrimSpace(host))
		conn, _, _, err = c.openLongLink(ctx, CmdFormatDiskV50, buildFormatDiskV50Req(diskNo, locateIP))
		if err != nil && ctx.Err() == nil && shouldFallbackFormatLegacy(err) {
			cmd = CmdFormatDisk
			conn, _, _, err = c.openLongLink(ctx, CmdFormatDisk, buildFormatDiskReq(diskNo))
		}
	} else {
		cmd = CmdFormatDisk
		conn, _, _, err = c.openLongLink(ctx, CmdFormatDisk, buildFormatDiskReq(diskNo))
	}
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()

	readIdle := formatReadTimeout
	if readIdle <= 0 {
		readIdle = defaultFormatReadTimeout
	}

	var buf []byte
	for {
		st, body, nb, rerr := readChunkWithDeadline(ctx, conn, buf, readIdle)
		buf = nb
		if rerr != nil {
			if errors.Is(rerr, context.Canceled) || errors.Is(rerr, context.DeadlineExceeded) {
				return rerr
			}
			return fmt.Errorf("hik8000: FormatDisk 0x%x read progress (disk %d): %w", cmd, diskNo, rerr)
		}

		switch st {
		case ChunkFormatInProgress:
			if len(body) >= 8 && onProgress != nil {
				curDisk := binary.BigEndian.Uint32(body[0:4])
				pct := binary.BigEndian.Uint32(body[4:8])
				onProgress(curDisk, pct)
			}
		case ChunkFormatSuccess:
			return nil
		case ChunkFormatNoDisk:
			return fmt.Errorf("%w: disk %d: %w (status 0x%02x)", ErrFormatFailed, diskNo, ErrNoDisk, st)
		case ChunkFormatDiskError:
			return fmt.Errorf("%w: disk %d: disk error or write-protected (NET_DVR_DISK_ERROR, status 0x%02x)", ErrFormatFailed, diskNo, st)
		default:
			sdkCode, msg := wireStatusInfo(st)
			return fmt.Errorf("%w: disk %d: device reported status=0x%x (sdk=%d: %s)", ErrFormatFailed, diskNo, st, sdkCode, msg)
		}
	}
}

func shouldFallbackFormatLegacy(err error) bool {
	if errors.Is(err, ErrUnsupported) {
		return true
	}
	var se *StatusError
	if errors.As(err, &se) {
		switch se.Status {
		case 6, 13, 14: // VERSIONNOMATCH, NOSUPPORT, NETWORK_ERRORDATA
			return true
		}
	}
	return false
}
