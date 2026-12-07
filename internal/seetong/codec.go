// Package seetong implements a pure-Go (CGO_ENABLED=0) client for Seetong /
// Topsee (TpseeCAM) IP cameras over their native binary-framed XML control
// protocol on TCP 8091, UDP 3001 discovery, and RTSP live/snapshot streams.
//
// Live-verified against both Novatek NT9856x (TR38Y22) and HiSilicon
// Hi3516CV610 (TR38Y51) hardware generations.
package seetong

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// FrameHeaderSize is the 8-byte binary header: 4B magic + 4B uint32-LE length.
	FrameHeaderSize = 8
	// MaxFrameSize caps inbound and outbound TCP 8091 frames at 4 MiB.
	MaxFrameSize = 4 << 20
	// TimeZoneEpochOffset is Seetong's zero-UTC timezone base (UTC+0 = 720).
	TimeZoneEpochOffset = 720
)

var (
	// FrameMagic is the standard plain-XML Topsee/Seetong TCP 8091 wire magic.
	FrameMagic = [4]byte{0x58, 0x91, 0x58, 0x51}
	// EncryptedFrameMagic is the TPE encrypted/compressed response magic
	// (observed on file-download CTRL 1023 responses).
	EncryptedFrameMagic = [4]byte{0x57, 0x81, 0x59, 0x52}
)

// Typed sentinel errors returned by seetong wire, auth, and RPC operations.
var (
	ErrEncryptedFrame = errors.New("seetong: encrypted/compressed TPE frame (57 81 59 52)")
	ErrInvalidMagic   = errors.New("seetong: invalid frame magic")
	ErrFrameTooLarge  = errors.New("seetong: frame payload exceeds 4 MiB limit")
	ErrAuthFailed     = errors.New("seetong: authentication failed")
	ErrDeviceRejected = errors.New("seetong: device rejected request")
	ErrInvalidParam   = errors.New("seetong: invalid parameter")
	ErrUnsupported    = errors.New("seetong: operation unsupported by device")
)

// ProtocolError records a device-level rejection (Msg_flag < 0) returned inside
// a valid Topsee XML envelope.
type ProtocolError struct {
	MsgType string
	MsgCode string
	MsgFlag int
	Detail  string
}

func (e *ProtocolError) Error() string {
	if e.Detail != "" {
		return fmt.Sprintf("seetong: %s/%s rejected (flag=%d): %s", e.MsgType, e.MsgCode, e.MsgFlag, e.Detail)
	}
	return fmt.Sprintf("seetong: %s/%s rejected (flag=%d)", e.MsgType, e.MsgCode, e.MsgFlag)
}

func (e *ProtocolError) Unwrap() error {
	return ErrDeviceRejected
}

// MessageHeader represents <MESSAGE_HEADER .../> inside <XML_TOPSEE>.
type MessageHeader struct {
	MsgType    string `xml:"Msg_type,attr"`
	MsgCode    string `xml:"Msg_code,attr"`
	MsgChannel string `xml:"Msg_channel,attr"`
	MsgFlag    string `xml:"Msg_flag,attr"`
	SessionID  string `xml:"Sessionid,attr"`
}

// RawBody captures the raw inner XML of <MESSAGE_BODY> for lossless parsing.
type RawBody struct {
	InnerXML []byte `xml:",innerxml"`
}

// Envelope represents one decoded <XML_TOPSEE> protocol frame.
type Envelope struct {
	XMLName xml.Name      `xml:"XML_TOPSEE"`
	Header  MessageHeader `xml:"MESSAGE_HEADER"`
	Body    RawBody       `xml:"MESSAGE_BODY"`
}

// FlagInt parses Header.MsgFlag as an integer (returns 0 if empty/non-numeric).
func (e *Envelope) FlagInt() int {
	if e == nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(e.Header.MsgFlag))
	if err != nil {
		return 0
	}
	return n
}

// ChannelInt parses Header.MsgChannel as an integer (returns 0 if empty).
func (e *Envelope) ChannelInt() int {
	if e == nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(e.Header.MsgChannel))
	if err != nil {
		return 0
	}
	return n
}

// WriteFrame writes one Topsee/Seetong binary-framed XML packet:
//
//	[0:4] 0x58 0x91 0x58 0x51
//	[4:8] uint32-LE payload length
//	[8:]  payload bytes
func WriteFrame(w io.Writer, payload []byte) error {
	if len(payload) > MaxFrameSize {
		return fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, len(payload), MaxFrameSize)
	}
	buf := make([]byte, FrameHeaderSize+len(payload))
	copy(buf[0:4], FrameMagic[:])
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(payload)))
	copy(buf[FrameHeaderSize:], payload)

	for len(buf) > 0 {
		n, err := w.Write(buf)
		if err != nil {
			return err
		}
		if n <= 0 {
			return io.ErrShortWrite
		}
		buf = buf[n:]
	}
	return nil
}

// ReadFrame reads one Topsee/Seetong binary-framed XML packet from r.
// Encrypted TPE frames (magic 57 81 59 52) are classified with ErrEncryptedFrame;
// payloads above MaxFrameSize (4 MiB) are rejected with ErrFrameTooLarge.
func ReadFrame(r io.Reader) ([]byte, error) {
	var hdr [FrameHeaderSize]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return nil, err
	}
	length := binary.LittleEndian.Uint32(hdr[4:8])

	if bytes.Equal(hdr[0:4], EncryptedFrameMagic[:]) {
		return nil, fmt.Errorf("%w (payload=%d bytes)", ErrEncryptedFrame, length)
	}
	if !bytes.Equal(hdr[0:4], FrameMagic[:]) {
		return nil, fmt.Errorf("%w: got %02X %02X %02X %02X", ErrInvalidMagic, hdr[0], hdr[1], hdr[2], hdr[3])
	}
	if length > MaxFrameSize {
		return nil, fmt.Errorf("%w: %d > %d", ErrFrameTooLarge, length, MaxFrameSize)
	}
	if length == 0 {
		return []byte{}, nil
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(r, payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// EscapeXMLAttr escapes s for safe interpolation inside double-quoted XML
// attribute values, stripping illegal XML 1.0 control characters.
func EscapeXMLAttr(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 8)
	for _, r := range s {
		switch r {
		case '&':
			b.WriteString("&amp;")
		case '<':
			b.WriteString("&lt;")
		case '>':
			b.WriteString("&gt;")
		case '"':
			b.WriteString("&quot;")
		case '\'':
			b.WriteString("&apos;")
		default:
			if isValidXMLRune(r) {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

func isValidXMLRune(r rune) bool {
	return r == 0x09 || r == 0x0A || r == 0x0D ||
		(r >= 0x20 && r <= 0xD7FF) ||
		(r >= 0xE000 && r <= 0xFFFD) ||
		(r >= 0x10000 && r <= 0x10FFFF)
}

// BuildEnvelope serializes an <XML_TOPSEE> request packet.
func BuildEnvelope(msgType, msgCode string, channel, flag int, sessionID, bodyXML string) []byte {
	var b strings.Builder
	b.Grow(160 + len(bodyXML))
	b.WriteString(`<XML_TOPSEE><MESSAGE_HEADER Msg_type="`)
	b.WriteString(EscapeXMLAttr(msgType))
	b.WriteString(`" Msg_code="`)
	b.WriteString(EscapeXMLAttr(msgCode))
	b.WriteString(`" Msg_channel="`)
	b.WriteString(strconv.Itoa(channel))
	b.WriteString(`" Msg_flag="`)
	b.WriteString(strconv.Itoa(flag))
	b.WriteString(`" Sessionid="`)
	b.WriteString(EscapeXMLAttr(sessionID))
	b.WriteString(`"/><MESSAGE_BODY>`)
	b.WriteString(bodyXML)
	b.WriteString(`</MESSAGE_BODY></XML_TOPSEE>`)
	return []byte(b.String())
}

// sanitizeXMLBytes prepares raw camera XML bytes (which may declare GB2312,
// include trailing NULs, illegal XML control bytes, or raw non-UTF-8 high bytes)
// for pure-Go encoding/xml decoding without external charset libraries.
func sanitizeXMLBytes(raw []byte) []byte {
	raw = bytes.TrimRight(raw, "\x00")
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 {
		return nil
	}
	// Replace invalid UTF-8 sequences (e.g. raw GB2312/GBK Chinese bytes in
	// non-UTF-8 vendor strings) with U+FFFD so encoding/xml never aborts,
	// while preserving 100% of ASCII, valid UTF-8, and XML markup.
	valid := bytes.ToValidUTF8(raw, []byte("\uFFFD"))

	var out bytes.Buffer
	out.Grow(len(valid))
	for i := 0; i < len(valid); {
		r, size := utf8.DecodeRune(valid[i:])
		if isValidXMLRune(r) {
			out.Write(valid[i : i+size])
		}
		i += size
	}
	return out.Bytes()
}

// tolerantCharsetReader lets Go's encoding/xml accept GB2312 / GBK / GB18030 /
// ISO-8859-1 / ASCII declarations in pure Go after sanitizeXMLBytes has made
// the byte stream valid UTF-8.
func tolerantCharsetReader(charset string, input io.Reader) (io.Reader, error) {
	switch strings.ToLower(strings.TrimSpace(charset)) {
	case "", "utf-8", "utf8", "ascii", "us-ascii", "gb2312", "gbk", "gb18030", "iso-8859-1", "latin1", "latin-1":
		return input, nil
	default:
		return input, nil
	}
}

// NewXMLDecoder constructs a GB2312/UTF-8 tolerant pure-Go XML decoder.
func NewXMLDecoder(data []byte) *xml.Decoder {
	clean := sanitizeXMLBytes(data)
	dec := xml.NewDecoder(bytes.NewReader(clean))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = tolerantCharsetReader
	return dec
}

// DecodeEnvelope parses a raw XML payload into an Envelope.
func DecodeEnvelope(data []byte) (*Envelope, error) {
	clean := sanitizeXMLBytes(data)
	if len(clean) == 0 {
		return nil, errors.New("seetong: empty XML frame")
	}
	var env Envelope
	dec := xml.NewDecoder(bytes.NewReader(clean))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = tolerantCharsetReader
	if err := dec.Decode(&env); err != nil {
		return nil, fmt.Errorf("seetong: decode envelope: %w", err)
	}
	return &env, nil
}

// EncodeTitleHex encodes an OSD title string as lowercase hex bytes, matching
// Seetong's <TitleOverlay Title="<hex>"/> format.
func EncodeTitleHex(s string) string {
	if s == "" {
		return ""
	}
	return hex.EncodeToString([]byte(s))
}

// DecodeTitleHex decodes a Seetong hex-encoded OSD title (or UDP 3001 OsdStr).
// If hexStr is not valid even-length hex or does not decode to printable UTF-8
// text, it cleanly falls back to returning the trimmed plain string.
func DecodeTitleHex(hexStr string) string {
	trimmed := strings.TrimSpace(hexStr)
	if trimmed == "" {
		return ""
	}
	if len(trimmed)%2 != 0 || !isAllHex(trimmed) {
		return trimmed
	}
	decoded, err := hex.DecodeString(trimmed)
	if err != nil {
		return trimmed
	}
	decoded = bytes.TrimRight(decoded, "\x00")
	if len(decoded) == 0 {
		// All-zero hex padding (e.g. "0000") represents an empty title.
		return ""
	}
	if !utf8.Valid(decoded) {
		return trimmed
	}
	for _, r := range string(decoded) {
		if r == '\t' || r == '\n' || r == '\r' {
			continue
		}
		if r < 0x20 || r == 0x7F || !unicode.IsPrint(r) {
			return trimmed
		}
	}
	return string(decoded)
}

func isAllHex(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		isDigit := c >= '0' && c <= '9'
		isLower := c >= 'a' && c <= 'f'
		isUpper := c >= 'A' && c <= 'F'
		if !isDigit && !isLower && !isUpper {
			return false
		}
	}
	return true
}

// OffsetMinutesToSeetongTZ converts a UTC offset in minutes (e.g. +420 for
// UTC+7) into Seetong's TimeZone integer (720 + offsetMin, so UTC+7 = 1140).
func OffsetMinutesToSeetongTZ(offsetMin int) int {
	return TimeZoneEpochOffset + offsetMin
}

// SeetongTZToOffsetMinutes converts Seetong's TimeZone integer (e.g. 1140)
// back into signed UTC offset minutes (e.g. +420 for UTC+7).
func SeetongTZToOffsetMinutes(tz int) int {
	return tz - TimeZoneEpochOffset
}

// GOPFromInitquant converts Seetong's EncodeConfig Initquant attribute to GOP
// length in frames. On TR38Y22/TR38Y51 firmware, Initquant directly holds the
// I-frame interval in frames (e.g. 40 or 80).
func GOPFromInitquant(initquant int) int {
	if initquant < 0 {
		return 0
	}
	return initquant
}

// InitquantFromGOP maps a requested GOP (frames) to Seetong's Initquant value,
// clamping positive values into [1, 250].
func InitquantFromGOP(gop int) int {
	if gop <= 0 {
		return 0
	}
	if gop > 250 {
		return 250
	}
	return gop
}

// EncodeMotionBlockCount packs motion grid (cols, rows) into Seetong's
// BlockCount 32-bit integer: (cols << 16) | rows.
// Examples: 4x3 -> 262147 (0x00040003), 22x18 -> 1441810 (0x00160012).
func EncodeMotionBlockCount(cols, rows int) int {
	if cols < 0 {
		cols = 0
	}
	if rows < 0 {
		rows = 0
	}
	return ((cols & 0xFFFF) << 16) | (rows & 0xFFFF)
}

// DecodeMotionBlockCount unpacks Seetong's BlockCount integer into (cols, rows).
// Defaults to (4, 3) if blockCount is zero or malformed.
func DecodeMotionBlockCount(blockCount int) (cols, rows int) {
	if blockCount <= 0 {
		return 4, 3
	}
	cols = (blockCount >> 16) & 0xFFFF
	rows = blockCount & 0xFFFF
	if cols == 0 || rows == 0 {
		return 4, 3
	}
	return cols, rows
}

// EncodeMotionGrid serializes a row-major [rows][cols] boolean motion grid into
// Seetong's BlockConfig '0'/'1' string.
func EncodeMotionGrid(grid [][]bool) string {
	if len(grid) == 0 {
		return ""
	}
	var b strings.Builder
	for _, row := range grid {
		for _, cell := range row {
			if cell {
				b.WriteByte('1')
			} else {
				b.WriteByte('0')
			}
		}
	}
	return b.String()
}

// DecodeMotionGrid parses Seetong's BlockConfig into a [rows][cols] boolean
// grid. Supports both binary '0'/'1' strings (with optional separators) and
// hex-encoded bitmasks.
func DecodeMotionGrid(blockConfig string, cols, rows int) [][]bool {
	if cols <= 0 || rows <= 0 {
		cols, rows = 4, 3
	}
	grid := make([][]bool, rows)
	for r := 0; r < rows; r++ {
		grid[r] = make([]bool, cols)
	}
	cleaned := strings.Map(func(r rune) rune {
		if r == ' ' || r == ',' || r == ';' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, strings.TrimSpace(blockConfig))
	if cleaned == "" {
		return grid
	}

	total := rows * cols
	isBin := true
	for i := 0; i < len(cleaned); i++ {
		if cleaned[i] != '0' && cleaned[i] != '1' {
			isBin = false
			break
		}
	}
	if isBin {
		for idx := 0; idx < total && idx < len(cleaned); idx++ {
			grid[idx/cols][idx%cols] = cleaned[idx] == '1'
		}
		return grid
	}

	// Fallback: hex bitmask (strip optional 0x prefix).
	hexPart := strings.TrimPrefix(strings.TrimPrefix(cleaned, "0x"), "0X")
	if len(hexPart)%2 == 1 {
		hexPart = "0" + hexPart
	}
	raw, err := hex.DecodeString(hexPart)
	if err != nil {
		return grid
	}
	for idx := 0; idx < total; idx++ {
		byteIdx := idx / 8
		bitIdx := uint(idx % 8)
		if byteIdx < len(raw) {
			grid[idx/cols][idx%cols] = (raw[byteIdx] & (1 << bitIdx)) != 0
		}
	}
	return grid
}

// ScaleMotionGrid resamples a motion grid between dimensions (e.g. 4x3 <-> 22x18)
// using nearest-neighbor area projection so adapter layers stay lossless.
func ScaleMotionGrid(src [][]bool, dstCols, dstRows int) [][]bool {
	if dstCols <= 0 || dstRows <= 0 {
		return nil
	}
	dst := make([][]bool, dstRows)
	for r := 0; r < dstRows; r++ {
		dst[r] = make([]bool, dstCols)
	}
	srcRows := len(src)
	if srcRows == 0 || len(src[0]) == 0 {
		return dst
	}
	srcCols := len(src[0])
	for dr := 0; dr < dstRows; dr++ {
		sr := int(math.Floor(float64(dr) * float64(srcRows) / float64(dstRows)))
		if sr >= srcRows {
			sr = srcRows - 1
		}
		for dc := 0; dc < dstCols; dc++ {
			sc := int(math.Floor(float64(dc) * float64(srcCols) / float64(dstCols)))
			if sc >= srcCols {
				sc = srcCols - 1
			}
			if sc < len(src[sr]) {
				dst[dr][dc] = src[sr][sc]
			}
		}
	}
	return dst
}

// --- Attribute-Preserving XML Element Tree for Lossless Read-Modify-Write ---

// xmlElem represents an XML element while preserving attribute order, unknown
// vendor attributes, and unknown sibling child elements for lossless RMW.
type xmlElem struct {
	Name     string
	Attrs    []xml.Attr
	Children []*xmlElem
	Text     string
}

func parseXMLFragment(data []byte) ([]*xmlElem, error) {
	wrapped := make([]byte, 0, len(data)+16)
	wrapped = append(wrapped, "<_root>"...)
	wrapped = append(wrapped, sanitizeXMLBytes(data)...)
	wrapped = append(wrapped, "</_root>"...)

	dec := NewXMLDecoder(wrapped)
	var stack []*xmlElem
	var roots []*xmlElem

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("seetong: parse xml fragment: %w", err)
		}
		switch t := tok.(type) {
		case xml.StartElement:
			el := &xmlElem{
				Name:  t.Name.Local,
				Attrs: append([]xml.Attr(nil), t.Attr...),
			}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.Children = append(parent.Children, el)
			} else {
				roots = append(roots, el)
			}
			stack = append(stack, el)
		case xml.EndElement:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			if len(stack) > 0 {
				text := strings.TrimSpace(string(t))
				if text != "" {
					cur := stack[len(stack)-1]
					if cur.Text == "" {
						cur.Text = text
					} else {
						cur.Text += " " + text
					}
				}
			}
		}
	}
	if len(roots) == 1 && roots[0].Name == "_root" {
		return roots[0].Children, nil
	}
	return roots, nil
}

func findElem(nodes []*xmlElem, names ...string) *xmlElem {
	for _, n := range nodes {
		for _, want := range names {
			if strings.EqualFold(n.Name, want) {
				return n
			}
		}
		if found := findElem(n.Children, names...); found != nil {
			return found
		}
	}
	return nil
}

func findAllElems(nodes []*xmlElem, names ...string) []*xmlElem {
	var out []*xmlElem
	for _, n := range nodes {
		matched := false
		for _, want := range names {
			if strings.EqualFold(n.Name, want) {
				out = append(out, n)
				matched = true
				break
			}
		}
		if !matched {
			out = append(out, findAllElems(n.Children, names...)...)
		}
	}
	return out
}

func (e *xmlElem) Attr(name string) (string, bool) {
	if e == nil {
		return "", false
	}
	for _, a := range e.Attrs {
		if strings.EqualFold(a.Name.Local, name) {
			return a.Value, true
		}
	}
	return "", false
}

func (e *xmlElem) AttrOr(name, def string) string {
	if v, ok := e.Attr(name); ok {
		return v
	}
	return def
}

func (e *xmlElem) AttrInt(name string, def int) int {
	v, ok := e.Attr(name)
	if !ok {
		return def
	}
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return def
	}
	return n
}

func (e *xmlElem) AttrBool(name string) bool {
	v, ok := e.Attr(name)
	if !ok {
		return false
	}
	return parseSeetongBool(v)
}

func (e *xmlElem) SetAttr(name, val string) {
	if e == nil {
		return
	}
	for i := range e.Attrs {
		if strings.EqualFold(e.Attrs[i].Name.Local, name) {
			e.Attrs[i].Value = val
			return
		}
	}
	e.Attrs = append(e.Attrs, xml.Attr{Name: xml.Name{Local: name}, Value: val})
}

func (e *xmlElem) SetAttrInt(name string, val int) {
	e.SetAttr(name, strconv.Itoa(val))
}

func (e *xmlElem) SetAttrBool(name string, val bool) {
	if val {
		e.SetAttr(name, "1")
	} else {
		e.SetAttr(name, "0")
	}
}

func (e *xmlElem) Child(names ...string) *xmlElem {
	if e == nil {
		return nil
	}
	for _, ch := range e.Children {
		for _, want := range names {
			if strings.EqualFold(ch.Name, want) {
				return ch
			}
		}
	}
	return nil
}

func (e *xmlElem) ChildrenNamed(names ...string) []*xmlElem {
	if e == nil {
		return nil
	}
	var out []*xmlElem
	for _, ch := range e.Children {
		for _, want := range names {
			if strings.EqualFold(ch.Name, want) {
				out = append(out, ch)
				break
			}
		}
	}
	return out
}

func (e *xmlElem) EnsureChild(name string) *xmlElem {
	if ch := e.Child(name); ch != nil {
		return ch
	}
	ch := &xmlElem{Name: name}
	e.Children = append(e.Children, ch)
	return ch
}

func (e *xmlElem) AttrMap() map[string]string {
	if e == nil || len(e.Attrs) == 0 {
		return nil
	}
	m := make(map[string]string, len(e.Attrs))
	for _, a := range e.Attrs {
		m[a.Name.Local] = a.Value
	}
	return m
}

func (e *xmlElem) Serialize() string {
	if e == nil {
		return ""
	}
	var b strings.Builder
	e.writeTo(&b)
	return b.String()
}

func (e *xmlElem) writeTo(b *strings.Builder) {
	b.WriteByte('<')
	b.WriteString(e.Name)
	for _, a := range e.Attrs {
		b.WriteByte(' ')
		b.WriteString(a.Name.Local)
		b.WriteString(`="`)
		b.WriteString(EscapeXMLAttr(a.Value))
		b.WriteByte('"')
	}
	if len(e.Children) == 0 && e.Text == "" {
		b.WriteString("/>")
		return
	}
	b.WriteByte('>')
	if e.Text != "" {
		b.WriteString(EscapeXMLAttr(e.Text))
	}
	for _, ch := range e.Children {
		ch.writeTo(b)
	}
	b.WriteString("</")
	b.WriteString(e.Name)
	b.WriteByte('>')
}

func parseSeetongBool(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "1", "true", "yes", "on", "enable", "enabled":
		return true
	default:
		return false
	}
}
