// Package hik8000test provides test-only helpers for the pure-Go Hikvision /
// EZVIZ Port 8000 protocol: a loopback fake EZVIZ CS-H6c device (login,
// STDXMLConfig NOSUPPORT, FindFile_V30 long-link search, GetFileByTime /
// GetFileByName VOD long-link streaming) and a deterministic MPEG-PS fixture
// builder. It intentionally does not import internal/hik8000 so that package's
// own internal tests can use it without an import cycle. Never import it from
// production code.
package hik8000test

import (
	"bytes"
	"crypto/hmac"
	"crypto/md5"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// Wire opcodes / chunk statuses mirrored from internal/hik8000 (by value).
const (
	cmdLogin         uint32 = 0x00010000
	cmdLogout        uint32 = 0x00010100
	cmdSTDXMLGet     uint32 = 0x00117000
	cmdSTDXMLPut     uint32 = 0x00117001
	cmdSTDXMLPost    uint32 = 0x00117002
	cmdSTDXMLDelete  uint32 = 0x00117003
	cmdGetDevCfgV40  uint32 = 0x001110c2
	cmdFindFileV30   uint32 = 0x00111040
	cmdFindLegacy    uint32 = 0x00030100
	cmdGetFileByName uint32 = 0x00030101
	cmdGetFileByTime uint32 = 0x00030102
	CmdPlayStart     uint32 = 0x00030103
	CmdPlayStop      uint32 = 0x00030104
	CmdPlayHeartbeat uint32 = 0x00030109

	ChunkSearchError    uint32 = 0x0E
	ChunkSysHeader      uint32 = 0x13
	ChunkStreamData     uint32 = 0x14
	ChunkAllFileEnd     uint32 = 0x15
	ChunkSearching      uint32 = 0x19
	ChunkSearchFinished uint32 = 0x1A
	ChunkFileData       uint32 = 0x1B
	ChunkStreamAltA     uint32 = 0x5A
)

// Chunk is one scripted long-link chunk. When RawLen is non-nil it overrides
// the BE32 chunk length on the wire (to inject malformed lengths).
type Chunk struct {
	Status uint32
	Body   []byte
	RawLen *uint32
}

// FileEntry is one recording served by the fake FindFile handler.
type FileEntry struct {
	Name       string
	Start      time.Time // device wall clock
	End        time.Time
	Size       uint32
	Locked     bool
	StreamType uint8
}

// TimeRequest captures a decoded 0x30102 / 0x111040 request.
type TimeRequest struct {
	Cmd      uint32
	Channel  uint32
	Start    [6]uint32 // Y M D h m s (wall clock as sent)
	End      [6]uint32
	Download uint8
	Stream   uint8
	FileType uint32
}

// Server is a loopback fake EZVIZ CS-H6c Port 8000 device.
type Server struct {
	Username string
	Password string
	Serial   string
	Model    string
	DevName  string

	// Files served by FindFile_V30 (filtered by overlap with the request).
	Files []FileEntry
	// FindBatch is the number of entries per 0x1B chunk (default 10).
	FindBatch int
	// FindScript, when set, replaces the generated FindFile chunk sequence.
	FindScript []Chunk
	// FindV30Status overrides the 0x111040 setup status (e.g. 13).
	FindV30Status uint32

	// IMKH header (40B) sent in chunk 0x13 for GetFileByTime.
	IMKH []byte
	// Clip is the raw MPEG-PS (or Hik-RTP) payload streamed after PLAYSTART.
	Clip []byte
	// ChunkSize splits Clip into media chunks (default 18 KiB).
	ChunkSize int
	// AltMediaStatus alternates media chunks between 0x14 and 0x5A.
	AltMediaStatus bool
	// ChunkDelay sleeps between media chunks.
	ChunkDelay time.Duration
	// HoldAfterMedia keeps the socket open (no 0x15) until the client closes.
	HoldAfterMedia bool
	// PlaybackStatus overrides the 0x30102/0x30101 setup status (e.g. 13).
	PlaybackStatus uint32
	// PlaybackScript, when set, replaces generated VOD chunks after PLAYSTART.
	PlaybackScript []Chunk

	ln   net.Listener
	port int
	wg   sync.WaitGroup

	mu           sync.Mutex
	timeRequests []TimeRequest
	nameRequests []string
	controlLog   []uint32

	Conns         atomic.Int32
	PlayStarts    atomic.Int32
	PlayStops     atomic.Int32
	Heartbeats    atomic.Int32
	FindRequests  atomic.Int32
	VODRequests   atomic.Int32
	STDXMLProbes  atomic.Int32
	OpenLongLinks atomic.Int32
}

// NewServer starts a fake device on 127.0.0.1:<random>. Call Close when done.
func NewServer() (*Server, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	_, portStr, _ := net.SplitHostPort(ln.Addr().String())
	port, _ := strconv.Atoi(portStr)
	s := &Server{
		Username:  "admin",
		Password:  "Fixture123",
		Serial:    "CS-H6c-R105-1J5WF0120240424CCWR000000000",
		Model:     "CS-H6c-R105-1J5WF",
		DevName:   "EZVIZ H6c",
		FindBatch: 10,
		ChunkSize: 18 << 10,
		ln:        ln,
		port:      port,
	}
	s.wg.Add(1)
	go s.serve()
	return s, nil
}

// Port returns the listening TCP port.
func (s *Server) Port() int { return s.port }

// Addr returns "127.0.0.1:<port>".
func (s *Server) Addr() string { return s.ln.Addr().String() }

// Close stops accepting connections and waits for the accept loop.
func (s *Server) Close() error {
	err := s.ln.Close()
	s.wg.Wait()
	return err
}

// TimeRequests returns a copy of decoded time-range requests.
func (s *Server) TimeRequests() []TimeRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]TimeRequest(nil), s.timeRequests...)
}

// NameRequests returns a copy of GetFileByName file names.
func (s *Server) NameRequests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.nameRequests...)
}

// ControlLog returns the ordered list of PlayBackControl opcodes received.
func (s *Server) ControlLog() []uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]uint32(nil), s.controlLog...)
}

func (s *Server) serve() {
	defer s.wg.Done()
	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}
		s.Conns.Add(1)
		go s.handleConn(conn)
	}
}

// WriteResp writes a standard 16-byte response header + payload.
func WriteResp(w io.Writer, checkSum, rawStatus, flags uint32, payload []byte) error {
	buf := make([]byte, 16+len(payload))
	binary.BigEndian.PutUint32(buf[0:4], uint32(16+len(payload)))
	binary.BigEndian.PutUint32(buf[4:8], checkSum)
	binary.BigEndian.PutUint32(buf[8:12], rawStatus)
	binary.BigEndian.PutUint32(buf[12:16], flags)
	copy(buf[16:], payload)
	_, err := w.Write(buf)
	return err
}

// WriteChunk writes one long-link chunk: BE32(len incl. 8B header) + BE32(status) + body.
func WriteChunk(w io.Writer, c Chunk) error {
	buf := make([]byte, 8+len(c.Body))
	l := uint32(8 + len(c.Body))
	if c.RawLen != nil {
		l = *c.RawLen
	}
	binary.BigEndian.PutUint32(buf[0:4], l)
	binary.BigEndian.PutUint32(buf[4:8], c.Status)
	copy(buf[8:], c.Body)
	_, err := w.Write(buf)
	return err
}

func readFrame(conn net.Conn) (cmd uint32, frame []byte, err error) {
	var peek [16]byte
	if _, err = io.ReadFull(conn, peek[:]); err != nil {
		return 0, nil, err
	}
	total := binary.BigEndian.Uint32(peek[0:4])
	if total < 16 || total > 1<<20 {
		return 0, nil, io.ErrUnexpectedEOF
	}
	rest := make([]byte, int(total)-16)
	if _, err = io.ReadFull(conn, rest); err != nil {
		return 0, nil, err
	}
	return binary.BigEndian.Uint32(peek[0x0C:0x10]), append(peek[:], rest...), nil
}

func stdPayload(frame []byte) []byte {
	hdrLen := 32
	if len(frame) > 5 && frame[5] == 1 {
		hdrLen = 48
	}
	if len(frame) < hdrLen {
		return nil
	}
	return frame[hdrLen:]
}

func (s *Server) handleConn(conn net.Conn) {
	defer func() { _ = conn.Close() }()
	cmd, frame, err := readFrame(conn)
	if err != nil {
		return
	}
	if cmd == cmdLogin {
		s.handleLogin(conn, frame)
		return
	}
	payload := stdPayload(frame)
	switch cmd {
	case cmdLogout:
		_ = WriteResp(conn, 0, 1, 0, nil)
	case cmdSTDXMLGet, cmdSTDXMLPut, cmdSTDXMLPost, cmdSTDXMLDelete:
		s.STDXMLProbes.Add(1)
		_ = WriteResp(conn, 0, 13, 0, nil) // NET_DVR_NOSUPPORT (EZVIZ CS-H6c)
	case cmdGetDevCfgV40:
		buf := make([]byte, 0xB4)
		binary.BigEndian.PutUint32(buf[0x00:0x04], 0xB4)
		copy(buf[0x04:0x24], s.DevName)
		copy(buf[0x2C:0x5C], s.Serial)
		buf[0x7A] = 1
		buf[0x7C] = 1
		buf[0x7D] = 1
		buf[0x82] = 1
		copy(buf[0x8C:0xA4], s.Model)
		_ = WriteResp(conn, 0, 1, 0, buf)
	case cmdFindFileV30:
		s.handleFind(conn, cmd, payload)
	case cmdFindLegacy:
		_ = WriteResp(conn, 0, 13, 0, nil)
	case cmdGetFileByTime:
		s.handleGetFileByTime(conn, payload)
	case cmdGetFileByName:
		s.handleGetFileByName(conn, payload)
	default:
		_ = WriteResp(conn, 0, 13, 0, nil)
	}
}

func (s *Server) handleLogin(conn net.Conn, _ []byte) {
	const chal = "EzvizFixtureChallengeKey12345678"
	const salt = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	blob := append([]byte(base64.StdEncoding.EncodeToString([]byte(chal))), []byte(salt)...)
	// Status 100 (Base64 challenge) + bit 24 salted SHA-256, HMAC-MD5 tokens.
	if err := WriteResp(conn, 0x1000, 0x01000064, 0, blob); err != nil {
		return
	}
	_, f2, err := readFrame(conn)
	if err != nil {
		return
	}
	hdrLen := 36
	if f2[5] == 1 {
		hdrLen = 52
	}
	if len(f2) < hdrLen {
		return
	}
	auth := f2[hdrLen:]
	h := sha256.Sum256([]byte(s.Username + salt + s.Password))
	pwHex := hex.EncodeToString(h[:])
	want := make([]byte, 48)
	hu := hmac.New(md5.New, []byte(chal))
	hu.Write([]byte(s.Username))
	copy(want[0:16], hu.Sum(nil))
	hp := hmac.New(md5.New, []byte(chal))
	hp.Write([]byte(pwHex))
	copy(want[32:48], hp.Sum(nil))
	if !bytes.Equal(auth, want) {
		_ = WriteResp(conn, 0, 3, 0, nil)
		return
	}
	dev := make([]byte, 0x64)
	binary.BigEndian.PutUint32(dev[0x00:0x04], 0x2001)
	copy(dev[0x04:0x34], s.Serial)
	dev[0x34] = 0x1f
	dev[0x35] = 1 // 1 analog channel
	dev[0x36] = 1 // startChan = 1
	dev[0x39] = 1 // 1 disk
	dev[0x3B] = 1 // 1 audio channel
	dev[0x3F] = 0x80
	dev[0x40] = 0x61
	dev[0x4A] = 0x04
	dev[0x50] = 0x02 // bySupport7: no msgEncrypt
	_ = WriteResp(conn, 0, 1, 0x05003d16, dev)
}

func readNetTime(b []byte) [6]uint32 {
	var t [6]uint32
	for i := 0; i < 6; i++ {
		t[i] = binary.BigEndian.Uint32(b[i*4 : i*4+4])
	}
	return t
}

func netTimeToPseudo(t [6]uint32) uint32 {
	return uint32(time.Date(int(t[0]), time.Month(t[1]), int(t[2]), int(t[3]), int(t[4]), int(t[5]), 0, time.UTC).Unix())
}

// PseudoUnix encodes t's wall-clock fields as device pseudo-Unix seconds.
func PseudoUnix(t time.Time) uint32 {
	return uint32(time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), 0, time.UTC).Unix())
}

// EncodeFileInfoV30 builds one 80-byte INTER_FILEINFO_V30 entry.
func EncodeFileInfoV30(e FileEntry) []byte {
	b := make([]byte, 0x50)
	copy(b[0x00:0x20], e.Name)
	binary.BigEndian.PutUint32(b[0x20:0x24], PseudoUnix(e.Start))
	binary.BigEndian.PutUint32(b[0x24:0x28], PseudoUnix(e.End))
	binary.BigEndian.PutUint32(b[0x28:0x2C], e.Size)
	if e.Locked {
		b[0x4C] = 1
	}
	b[0x4F] = e.StreamType
	return b
}

// FileBatchBody builds a 0x1B chunk body: BE32(count) + entries.
func FileBatchBody(entries ...[]byte) []byte {
	out := make([]byte, 4)
	binary.BigEndian.PutUint32(out, uint32(len(entries)))
	for _, e := range entries {
		out = append(out, e...)
	}
	return out
}

func (s *Server) handleFind(conn net.Conn, cmd uint32, payload []byte) {
	s.FindRequests.Add(1)
	if len(payload) < 0x94 {
		_ = WriteResp(conn, 0, 14, 0, nil)
		return
	}
	req := TimeRequest{
		Cmd:      cmd,
		Channel:  binary.BigEndian.Uint32(payload[0:4]),
		FileType: binary.BigEndian.Uint32(payload[4:8]),
		Start:    readNetTime(payload[0x24:0x3C]),
		End:      readNetTime(payload[0x3C:0x54]),
		Stream:   payload[0x74],
	}
	s.mu.Lock()
	s.timeRequests = append(s.timeRequests, req)
	s.mu.Unlock()

	if s.FindV30Status != 0 && s.FindV30Status != 1 {
		_ = WriteResp(conn, 0, s.FindV30Status, 0, nil)
		return
	}
	if err := WriteResp(conn, 0, 1, 0, nil); err != nil {
		return
	}
	s.OpenLongLinks.Add(1)
	if s.FindScript != nil {
		for _, c := range s.FindScript {
			if err := WriteChunk(conn, c); err != nil {
				return
			}
		}
		drainUntilClose(conn)
		return
	}
	reqStart, reqEnd := netTimeToPseudo(req.Start), netTimeToPseudo(req.End)
	var matched [][]byte
	for _, f := range s.Files {
		fs, fe := PseudoUnix(f.Start), PseudoUnix(f.End)
		if fe > reqStart && fs < reqEnd {
			matched = append(matched, EncodeFileInfoV30(f))
		}
	}
	_ = WriteChunk(conn, Chunk{Status: ChunkSearching})
	batch := s.FindBatch
	if batch <= 0 {
		batch = 10
	}
	for i := 0; i < len(matched); i += batch {
		j := i + batch
		if j > len(matched) {
			j = len(matched)
		}
		if err := WriteChunk(conn, Chunk{Status: ChunkFileData, Body: FileBatchBody(matched[i:j]...)}); err != nil {
			return
		}
	}
	_ = WriteChunk(conn, Chunk{Status: ChunkSearchFinished})
	drainUntilClose(conn)
}

func drainUntilClose(conn net.Conn) {
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	_, _ = io.Copy(io.Discard, conn)
}

func (s *Server) handleGetFileByTime(conn net.Conn, payload []byte) {
	s.VODRequests.Add(1)
	if len(payload) < 0x40 {
		_ = WriteResp(conn, 0, 14, 0, nil)
		return
	}
	req := TimeRequest{
		Cmd:      cmdGetFileByTime,
		Channel:  binary.BigEndian.Uint32(payload[0:4]),
		Start:    readNetTime(payload[0x04:0x1C]),
		End:      readNetTime(payload[0x1C:0x34]),
		Download: payload[0x35],
		Stream:   payload[0x3C],
	}
	s.mu.Lock()
	s.timeRequests = append(s.timeRequests, req)
	s.mu.Unlock()
	if s.PlaybackStatus != 0 && s.PlaybackStatus != 1 {
		_ = WriteResp(conn, 0, s.PlaybackStatus, 0, nil)
		return
	}
	setup := make([]byte, 28)
	binary.BigEndian.PutUint32(setup[0x18:0x1C], 40) // dwHeadLen
	if err := WriteResp(conn, 0, 1, 0, setup); err != nil {
		return
	}
	s.serveVOD(conn, true)
}

func (s *Server) handleGetFileByName(conn net.Conn, payload []byte) {
	s.VODRequests.Add(1)
	s.mu.Lock()
	s.nameRequests = append(s.nameRequests, string(payload))
	s.mu.Unlock()
	if s.PlaybackStatus != 0 && s.PlaybackStatus != 1 {
		_ = WriteResp(conn, 0, s.PlaybackStatus, 0, nil)
		return
	}
	setup := make([]byte, 56)
	binary.BigEndian.PutUint32(setup[0x00:0x04], uint32(len(s.Clip)))
	if err := WriteResp(conn, 0, 1, 0, setup); err != nil {
		return
	}
	s.serveVOD(conn, false)
}

// serveVOD waits for PLAYSTART, then streams 0x13 (optional) + media + 0x15
// while a reader goroutine logs heartbeats / PLAYSTOP.
func (s *Server) serveVOD(conn net.Conn, withHeader bool) {
	cmd, _, err := readFrame(conn)
	if err != nil {
		return
	}
	s.logControl(cmd)
	if cmd != CmdPlayStart {
		return
	}
	s.OpenLongLinks.Add(1)

	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		for {
			c, _, err := readFrame(conn)
			if err != nil {
				return
			}
			s.logControl(c)
			if c == CmdPlayStop {
				return
			}
		}
	}()

	write := func(c Chunk) bool { return WriteChunk(conn, c) == nil }

	if s.PlaybackScript != nil {
		for _, c := range s.PlaybackScript {
			if !write(c) {
				break
			}
			if s.ChunkDelay > 0 {
				time.Sleep(s.ChunkDelay)
			}
		}
	} else {
		if withHeader && len(s.IMKH) == 40 {
			body := make([]byte, 16+40)
			binary.BigEndian.PutUint32(body[0:4], uint32(len(s.Clip)))
			binary.BigEndian.PutUint32(body[12:16], 40)
			copy(body[16:], s.IMKH)
			if !write(Chunk{Status: ChunkSysHeader, Body: body}) {
				<-readerDone
				return
			}
		}
		size := s.ChunkSize
		if size <= 0 {
			size = 18 << 10
		}
		ok := true
		for i, n := 0, 0; i < len(s.Clip) && ok; i, n = i+size, n+1 {
			j := i + size
			if j > len(s.Clip) {
				j = len(s.Clip)
			}
			st := ChunkStreamData
			if s.AltMediaStatus && n%2 == 1 {
				st = ChunkStreamAltA
			}
			ok = write(Chunk{Status: st, Body: s.Clip[i:j]})
			if s.ChunkDelay > 0 {
				time.Sleep(s.ChunkDelay)
			}
		}
		if ok && !s.HoldAfterMedia {
			write(Chunk{Status: ChunkAllFileEnd})
		}
	}
	select {
	case <-readerDone:
	case <-time.After(10 * time.Second):
	}
}

func (s *Server) logControl(cmd uint32) {
	switch cmd {
	case CmdPlayStart:
		s.PlayStarts.Add(1)
	case CmdPlayStop:
		s.PlayStops.Add(1)
	case CmdPlayHeartbeat:
		s.Heartbeats.Add(1)
	}
	s.mu.Lock()
	s.controlLog = append(s.controlLog, cmd)
	s.mu.Unlock()
}
