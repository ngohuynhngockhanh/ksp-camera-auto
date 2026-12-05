package dahua

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"syscall"
	"time"
)

// StreamDav downloads a channel's [start,end] recording as the camera's native
// .dav (DHAV container) and writes it to w — the byte-exact stored file, no
// ffmpeg/remux. It speaks the Dahua "param protocol" (\xf4 frames) over DVRIP,
// reverse-engineered from a NetSDK CLIENT_DownloadByTimeEx capture:
//
//  1. Dial + DVRIP login, mediaFileFind enumerates the .dav segments in the range.
//  2. Split the range into byte-bounded CHUNKS and download each on its OWN login +
//     passive sub-channel (see davChunk), concatenating the DHAV bytes to w.
//
// Why chunk: a single whole-range PlayBack.download is capped by the device at
// ~350 MB / ~26 min — it streams that much then RESETS the sub-channel, so a long
// range comes back ~87% short. A whole-range request DOES span multiple segments
// (a request scoped to one segment's times yields only that segment), so we split
// the range into chunks that each finish under the cap and stitch them. Chunk cuts
// fall on segment boundaries — each .dav segment starts on an I-frame — so the
// seams are clean. Each chunk gets a fresh login because the device drops the whole
// control session (not just the sub-channel) when a download finishes.
//
// Nothing is written to the box's disk. Unlike StreamPlayback (RTSP, no DVRIP),
// this REQUIRES the DVRIP config port, so it can fail on a camera whose config
// port is saturated by another recorder — callers keep MP4 as the default.
func StreamDav(ctx context.Context, w io.Writer, host string, port int, user, pass string, channel int, start, end time.Time) error {
	return StreamDavWithOptions(ctx, w, host, port, user, pass, channel, start, end, DialOptions{Timeout: 15 * time.Second})
}

// StreamDavWithOptions is like StreamDav but allows custom DialOptions (e.g.
// outbound proxy dialer and Proxied private-IP fallback).
func StreamDavWithOptions(ctx context.Context, w io.Writer, host string, port int, user, pass string, channel int, start, end time.Time, opts DialOptions) error {
	select {
	case playbackSem <- struct{}{}:
		defer func() { <-playbackSem }()
	case <-ctx.Done():
		return fmt.Errorf("dahua: dav %s: %w (waiting for a slot)", host, ctx.Err())
	}

	if opts.Timeout <= 0 {
		opts.Timeout = 15 * time.Second
	}

	// Enumerate the .dav segments in the range on a short-lived login.
	c0, err := DialWithOptions(ctx, host, port, user, pass, opts)
	if err != nil {
		return fmt.Errorf("dahua: dav %s: login: %w", host, err)
	}
	stopC0 := context.AfterFunc(ctx, func() { c0.Close() })
	recs, err := c0.FindRecordings(channel, start, end)
	stopC0()
	c0.Close()
	if err != nil {
		return fmt.Errorf("dahua: dav %s: find: %w", host, err)
	}
	if len(recs) == 0 {
		return fmt.Errorf("dahua: dav %s: no recording in range", host)
	}

	ch := channel + 1 // this protocol is 1-based

	// Walk the segments, downloading each segment on its own DVRIP session.
	// Dahua's PlayBack.download with FileDir only streams that specific file;
	// grouping multiple files into one chunk causes Dahua to stop after the first file.
	for i := range recs {
		startStr := davTimeStr(recs[i].StartTime)
		if i == 0 || startStr == "" {
			startStr = davTime(start)
		}
		endStr := davTimeStr(recs[i].EndTime)
		if i == len(recs)-1 || endStr == "" {
			endStr = davTime(end)
		}

		if err := davChunk(ctx, w, host, port, user, pass, ch, startStr, endStr, recs[i].FilePath, opts); err != nil {
			return fmt.Errorf("dahua: dav %s: seg %d: %w", host, i, err)
		}
	}
	return nil
}

// davChunkBytes caps how many bytes (by mediaFileFind's reported segment Length)
// one PlayBack.download chunk may cover. The device resets a single download after
// ~350 MB, so this stays well under that with margin for Length underreporting the
// on-wire DHAV size.
const davChunkBytes = 180 << 20

// davChunk downloads one [startStr,endStr] sub-range on its own DVRIP login +
// passive sub-channel and appends its DHAV bytes to w. fileDir is the on-device
// path of the chunk's first segment (the device wants it to locate the starting
// file). A fresh login per chunk is required — the device tears down the whole
// control session when a download finishes, so a prior chunk's session is unusable.
// It runs the full handshake: login -> AddObject Passive -> 2nd TCP + AckSubChannel
// -> PlayBack.download -> read 0xbb media frames (keepalive-poked) until the device
// finishes and closes, then PlayBack.Stop + DeleteObject to release it promptly.
func davChunk(ctx context.Context, w io.Writer, host string, port int, user, pass string, ch int, startStr, endStr, fileDir string, opts DialOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	c, err := DialWithOptions(ctx, host, port, user, pass, opts)
	if err != nil {
		return fmt.Errorf("login: %w", err)
	}
	stopC := context.AfterFunc(ctx, func() { c.Close() })
	defer func() {
		stopC()
		c.Close()
	}()

	// Allocate a passive control connection (data sub-channel) and send AckSubChannel.
	sub, err := openPassiveSubChannel(ctx, c, subChannelOptions{
		CtrlTimeout: c.timeout,
		DialTimeout: 10 * time.Second,
	})
	if err != nil {
		return err
	}
	defer sub.closeConn()

	closed := make(chan struct{})
	defer close(closed)
	go func() {
		select {
		case <-ctx.Done():
			sub.closeConn()
		case <-closed:
		}
	}()

	stop := func() {
		_, _ = c.callF4(fmt.Sprintf("TransactionID:%d\r\nMethod:GetParameterNames\r\n"+
			"ParameterName:Dahua.Device.Network.PlayBack.Stop\r\nchannel:%d\r\nConnectionID:%d\r\n\r\n",
			c.nextTxID(), ch, sub.connID))
	}
	// Always release the sub-channel so the camera frees the session promptly.
	// When ctx is already canceled/timed out, skip blocking control calls because
	// closing c & sub.conn already tears down the device-side session immediately.
	defer func() {
		if ctx.Err() == nil {
			stop()
			sub.deleteObject(2 * time.Second)
		}
	}()

	// Start this chunk's download (ch is 1-based for PlayBack.download).
	stop()
	dl := fmt.Sprintf("TransactionID:%d\r\nMethod:GetParameterNames\r\n"+
		"ParameterName:Dahua.Device.Network.PlayBack.download\r\n"+
		"channel:%d\r\nConnectionID:%d\r\n"+
		"StartTime:%s\r\nEndTime:%s\r\n"+
		"DriveNo:0\r\nClusterNo:0\r\nHint:0\r\nType:0\r\nIsTime:1\r\nOffLength:0\r\nUkey:\r\n"+
		"FileDir:%s\r\n\r\n", c.nextTxID(), ch, sub.connID, startStr, endStr, fileDir)
	if _, err := c.callF4(dl); err != nil {
		return fmt.Errorf("PlayBack.download: %w", err)
	}

	// Keep the sub-channel alive: the device buffers a chunk then PAUSES, waiting
	// for the client to poke it — the NetSDK sends periodic \xa1 keepalives, without
	// which the stream stalls mid-chunk.
	sub.startKeepalive(800 * time.Millisecond)
	defer sub.stopKeepalive()

	// Read the sub-channel until the chunk is delivered and the device closes/idles.
	return copyDavSegment(ctx, w, sub.conn, 0)
}

// davTime formats a time as Dahua's "Y&M&D&H&M&S" with no zero-padding.
func davTime(t time.Time) string {
	return fmt.Sprintf("%d&%d&%d&%d&%d&%d", t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute(), t.Second())
}

// davTimeStr reformats a device-local timestamp ("2006-01-02 15:04:05", as
// returned by mediaFileFind) into davTime's "Y&M&D&H&M&S". It parses in UTC so
// only the wall-clock fields carry over — no timezone shift — matching how the
// device names its own segment boundaries. Returns "" if the string is unparseable.
func davTimeStr(devTime string) string {
	t, err := time.Parse(deviceTimeLayout, devTime)
	if err != nil {
		return ""
	}
	return davTime(t)
}

// davStartIdle bounds how long copyDavSegment waits for the FIRST 0xbb media
// frame (covers cold NVR HDD spin-up). Once media bytes begin flowing over LAN,
// davStreamIdle bounds silence between 0xbb media frames — tracked separately
// from non-0xbb keepalive echoes (\xa1) so an active .dav file whose sub-range
// finishes without closing the TCP socket terminates promptly instead of
// resetting the read deadline on keepalives forever.
const (
	davStartIdle  = 15 * time.Second
	davStreamIdle = 2200 * time.Millisecond
)

func copyDavSegment(ctx context.Context, w io.Writer, conn net.Conn, expected int64) error {
	hdr := make([]byte, headerLen)
	var got int64
	lastMedia := time.Now()
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		deadline := time.Now().Add(davStartIdle)
		if got > 0 {
			if time.Since(lastMedia) >= davStreamIdle {
				return nil
			}
			deadline = lastMedia.Add(davStreamIdle)
		}
		_ = conn.SetReadDeadline(deadline)
		if _, err := io.ReadFull(conn, hdr); err != nil {
			if isIdleOrEOF(err) {
				if got == 0 {
					return fmt.Errorf("dahua: dav stream timed out with 0 media bytes")
				}
				return nil // chunk finished (device closed / reset / media idle)
			}
			return fmt.Errorf("dahua: dav read header: %w (after %d bytes)", err, got)
		}
		n := binary.LittleEndian.Uint32(hdr[4:8])
		if n == 0 {
			if hdr[0] == 0xbb && got > 0 {
				return nil // explicit end-of-media marker frame
			}
			continue
		}
		if n > maxFrame {
			return fmt.Errorf("dahua: dav frame too large: %d", n)
		}
		payload := make([]byte, n)
		if _, err := io.ReadFull(conn, payload); err != nil {
			if isIdleOrEOF(err) && got > 0 {
				return nil
			}
			return fmt.Errorf("dahua: dav read payload: %w", err)
		}
		if hdr[0] == 0xbb { // media frame -> DHAV bytes
			if _, err := w.Write(payload); err != nil {
				return err
			}
			got += int64(n)
			lastMedia = time.Now()
		}
	}
}

// isIdleOrEOF reports whether err is a normal end-of-download signal: EOF, a read
// timeout (the idle terminator), or the device resetting the connection (its usual
// way of closing a finished download).
func isIdleOrEOF(err error) bool {
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		return true
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, net.ErrClosed) {
		return true
	}
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}
