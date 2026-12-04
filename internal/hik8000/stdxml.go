package hik8000

import (
	"context"
	"encoding/binary"
	"fmt"
	"strings"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/isapi"
)

// Compile-time check that *Client implements isapi.Transport directly.
var _ isapi.Transport = (*Client)(nil)

// Do implements isapi.Transport by tunneling an ISAPI HTTP-style request
// (method + "/ISAPI/..." path + optional XML/JSON body) over Port 8000/8443
// via NET_DVR_STDXMLConfig (0x117000..0x117003).
func (c *Client) Do(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	return c.STDXMLConfig(ctx, method, path, body)
}

// STDXMLConfig sends one ISAPI-over-8000 request using NET_DVR_STDXMLConfig.
// Even when the device returns a non-OK wire status, any returned
// <ResponseStatus> XML payload is decrypted, stripped of its 12-byte TLV
// prefix, and returned alongside the error so callers can inspect statusCode.
func (c *Client) STDXMLConfig(ctx context.Context, method, path string, body []byte) ([]byte, error) {
	return c.STDXMLConfigEx(ctx, method, path, body, false)
}

// STDXMLConfigEx is like STDXMLConfig with an explicit forceEncrypt flag
// (applied when the device advertised bySupport7 & 0x80 message encryption).
func (c *Client) STDXMLConfigEx(ctx context.Context, method, path string, body []byte, forceEncrypt bool) ([]byte, error) {
	m := strings.ToUpper(strings.TrimSpace(method))
	var cmd uint32
	switch m {
	case "GET":
		cmd = CmdSTDXMLGet
	case "PUT":
		cmd = CmdSTDXMLPut
	case "POST":
		cmd = CmdSTDXMLPost
	case "DELETE":
		cmd = CmdSTDXMLDelete
	default:
		return nil, fmt.Errorf("hik8000: STDXMLConfig unsupported method %q", method)
	}

	p := strings.TrimSpace(path)
	if p == "" {
		return nil, fmt.Errorf("hik8000: STDXMLConfig empty path")
	}
	reqLine := fmt.Sprintf("%s %s\r\n", m, p)
	payload := packSTDXMLPayload([]byte(reqLine), body)

	encrypt := forceEncrypt || strings.Contains(reqLine, "identityKey=")
	rf, err := c.doCommand(ctx, cmd, payload, cmdOptions{
		forceEncrypt: encrypt,
		maxPayload:   4 << 20,
	})
	respBody := unpackSTDXMLResponse(rf.Payload)
	if err != nil {
		return respBody, err
	}
	return respBody, nil
}

// packSTDXMLPayload builds the exact TLV wire payload per libHCCore.so FUN_001569bc:
//
//	0x00 (8B): zero prefix [0x00, byNumOfMultiPart=0x00, 0x00*6]
//	Segment 1 (URL):  BE32(len(url)+12) || BE32(len(url)) || [0x01,0,0,0] || url
//	Segment 2 (Body): BE32(len(body)+12) || BE32(len(body)) || [0x01,0,0,0] || body (only if len(body)>0)
func packSTDXMLPayload(urlBytes, body []byte) []byte {
	total := 8 + 12 + len(urlBytes)
	if len(body) > 0 {
		total += 12 + len(body)
	}
	buf := make([]byte, total)

	off := 8
	binary.BigEndian.PutUint32(buf[off:off+4], uint32(len(urlBytes)+12))
	binary.BigEndian.PutUint32(buf[off+4:off+8], uint32(len(urlBytes)))
	buf[off+8] = 0x01
	off += 12
	copy(buf[off:], urlBytes)
	off += len(urlBytes)

	if len(body) > 0 {
		binary.BigEndian.PutUint32(buf[off:off+4], uint32(len(body)+12))
		binary.BigEndian.PutUint32(buf[off+4:off+8], uint32(len(body)))
		buf[off+8] = 0x01
		off += 12
		copy(buf[off:], body)
	}
	return buf
}

// unpackSTDXMLResponse strips the 12-byte TLV response header per COM_STDXMLConfig
// lines 470-474 and trims any AES-ECB 16-byte zero padding beyond bodyLen.
func unpackSTDXMLResponse(raw []byte) []byte {
	if len(raw) < 12 {
		return nil
	}
	segTotal := binary.BigEndian.Uint32(raw[0:4])
	bodyLen := binary.BigEndian.Uint32(raw[4:8])
	body := raw[12:]
	if bodyLen > 0 && uint64(bodyLen) <= uint64(len(body)) {
		return body[:bodyLen]
	}
	if bodyLen == 0 && segTotal == 12 {
		return nil
	}
	if segTotal > 12 && uint64(segTotal-12) <= uint64(len(body)) {
		return body[:segTotal-12]
	}
	return body
}
