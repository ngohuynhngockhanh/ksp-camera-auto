package discovery

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/xml"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode"
)

const onvifMulticastAddr = "239.255.255.250:3702"

// onvifProbeTemplate is the WS-Discovery SOAP Probe envelope, scoped to
// NetworkVideoTransmitter devices per the ONVIF WS-Discovery profile. %s is
// replaced with a fresh "urn:uuid:..." MessageID on every call.
const onvifProbeTemplate = `<?xml version="1.0" encoding="UTF-8"?>
<e:Envelope xmlns:e="http://www.w3.org/2003/05/soap-envelope"
            xmlns:w="http://schemas.xmlsoap.org/ws/2004/08/addressing"
            xmlns:d="http://schemas.xmlsoap.org/ws/2005/04/discovery"
            xmlns:dn="http://www.onvif.org/ver10/network/wsdl">
  <e:Header>
    <w:MessageID>%s</w:MessageID>
    <w:To e:mustUnderstand="1">urn:schemas-xmlsoap-org:ws:2005:04:discovery</w:To>
    <w:Action>http://schemas.xmlsoap.org/ws/2005/04/discovery/Probe</w:Action>
  </e:Header>
  <e:Body>
    <d:Probe>
      <d:Types>dn:NetworkVideoTransmitter</d:Types>
    </d:Probe>
  </e:Body>
</e:Envelope>`

// newUUID returns a random RFC 4122 version-4 UUID string.
func newUUID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40 // version 4
	b[8] = (b[8] & 0x3f) | 0x80 // variant 10
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// buildONVIFProbe renders the SOAP Probe with a freshly generated MessageID.
func buildONVIFProbe() string {
	return fmt.Sprintf(onvifProbeTemplate, "urn:uuid:"+newUUID())
}

// scanONVIF broadcasts a WS-Discovery Probe to the ONVIF multicast group and
// collects ProbeMatch responses for the given timeout.
func scanONVIF(ctx context.Context, timeout time.Duration) ([]Result, error) {
	dst, err := net.ResolveUDPAddr("udp4", onvifMulticastAddr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	probe := buildONVIFProbe()
	if _, err := conn.WriteToUDP([]byte(probe), dst); err != nil {
		return nil, err
	}

	deadline := time.Now().Add(timeout)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = conn.SetReadDeadline(deadline)

	var results []Result
	buf := make([]byte, 65535)
	for {
		if ctx.Err() != nil {
			break
		}
		n, addr, err := conn.ReadFromUDP(buf)
		if err != nil {
			break // timeout or closed: stop collecting
		}
		xaddrs, scopes, err := parseONVIFProbeMatch(buf[:n])
		if err != nil || len(xaddrs) == 0 {
			continue
		}
		ip := hostFromXAddr(xaddrs[0])
		if ip == "" {
			ip = addr.IP.String()
		}
		name, model := scopeNameModel(scopes)
		vendor := vendorFromText(strings.Join(scopes, " "))
		results = append(results, Result{
			IP:     ip,
			Port:   onvifPortForVendor(vendor),
			Vendor: vendor,
			Model:  model,
			Name:   name,
			Via:    "onvif",
		})
	}
	return results, nil
}

// parseONVIFProbeMatch streams the SOAP response, extracting the text of any
// element whose local name is XAddrs or Scopes, regardless of the XML
// namespace prefix used by the responding vendor (these vary widely across
// ONVIF implementations).
func parseONVIFProbeMatch(data []byte) (xaddrs []string, scopes []string, err error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	var capture string
	for {
		tok, err := dec.Token()
		if err != nil {
			break
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch t.Name.Local {
			case "XAddrs", "Scopes":
				capture = t.Name.Local
			}
		case xml.CharData:
			if capture != "" {
				text := strings.TrimSpace(string(t))
				if text != "" {
					switch capture {
					case "XAddrs":
						xaddrs = append(xaddrs, strings.Fields(text)...)
					case "Scopes":
						scopes = append(scopes, strings.Fields(text)...)
					}
				}
			}
		case xml.EndElement:
			if t.Name.Local == capture {
				capture = ""
			}
		}
	}
	if len(xaddrs) == 0 && len(scopes) == 0 {
		return nil, nil, fmt.Errorf("no ProbeMatch data found")
	}
	return xaddrs, scopes, nil
}

// hostFromXAddr extracts the host (IP) portion of an XAddrs URL, e.g.
// "http://192.168.1.64/onvif/device_service" -> "192.168.1.64".
func hostFromXAddr(xaddr string) string {
	u, err := url.Parse(xaddr)
	if err != nil {
		return ""
	}
	host := u.Hostname()
	return host
}

// scopeNameModel pulls a human name and model/hardware id out of the ONVIF
// Scopes list, e.g. "onvif://www.onvif.org/name/HIKVISION%20DS-2CD2143G0-I"
// and "onvif://www.onvif.org/hardware/DS-2CD2143G0-I".
func scopeNameModel(scopes []string) (name, model string) {
	for _, s := range scopes {
		lower := strings.ToLower(s)
		switch {
		case strings.Contains(lower, "/name/"):
			if v := afterLastSegment(s, "/name/"); v != "" {
				name = v
			}
		case strings.Contains(lower, "/hardware/"):
			if v := afterLastSegment(s, "/hardware/"); v != "" {
				model = v
			}
		}
	}
	return name, model
}

// afterLastSegment returns the URL-decoded remainder of s after the given
// marker substring (case-insensitive search, original-case result).
func afterLastSegment(s, marker string) string {
	idx := strings.Index(strings.ToLower(s), marker)
	if idx < 0 {
		return ""
	}
	rest := s[idx+len(marker):]
	if decoded, err := url.QueryUnescape(rest); err == nil {
		return decoded
	}
	return rest
}

// vendorFromText does a cheap keyword match against common vendor names
// found in ONVIF Scopes text.
func vendorFromText(s string) string {
	lower := strings.ToLower(s)
	switch {
	case strings.Contains(lower, "hikvision") || strings.Contains(lower, "hik "):
		return "hikvision"
	case strings.Contains(lower, "dahua") ||
		strings.Contains(lower, "kbvision") ||
		strings.Contains(lower, "lechange"):
		return "dahua"
	case strings.Contains(lower, "tiandy"):
		return "tiandy"
	case strings.Contains(lower, "raysharp") ||
		strings.Contains(lower, "advantech") ||
		strings.Contains(lower, "n10256") ||
		strings.Contains(lower, "vc31"):
		return "raysharp"
	case strings.Contains(lower, "xiongmai") ||
		strings.Contains(lower, "xmeye") ||
		strings.Contains(lower, "icsee") ||
		strings.Contains(lower, "vitacam") ||
		strings.Contains(lower, "jftech") ||
		strings.Contains(lower, "h264dvr"):
		return "xiongmai"
	case strings.Contains(lower, "tvt") ||
		strings.Contains(lower, "nvms") ||
		strings.Contains(lower, "secuvision") ||
		strings.Contains(lower, "nvr-08") ||
		strings.Contains(lower, "td-33") ||
		strings.Contains(lower, "td-31"):
		return "tvt"
	case strings.Contains(lower, "tr38y") ||
		strings.Contains(lower, "seetong") ||
		strings.Contains(lower, "topsee") ||
		strings.Contains(lower, "tpsee") ||
		strings.Contains(lower, "dm36x_ipnc") ||
		strings.Contains(lower, "onvif_ipnc"):
		return "seetong"
	case hasTextToken(lower, "lc") || dahuaIPCModelHint(lower) || genericDahuaONVIFHint(lower):
		return "dahua"
	default:
		return ""
	}
}

// hasTextToken reports whether text contains a whole alphanumeric token. ONVIF
// model names commonly use separators (for example, "IPC-HFW..."), so token
// boundaries are any non-letter/non-digit rune rather than whitespace only.
func hasTextToken(text, want string) bool {
	for _, token := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if token == want {
			return true
		}
	}
	return false
}

// dahuaIPCModelHint recognizes Dahua's common IPC model families without
// classifying a generic ONVIF label such as "IPC" or "IP_Camera".
func dahuaIPCModelHint(text string) bool {
	for _, prefix := range []string{"ipc-h", "ipc-c", "ipc-f", "ipc-a", "ipc-b", "ipc-k", "ipc-p", "ipc-w"} {
		if strings.Contains(text, prefix) {
			return true
		}
	}
	return false
}

// genericDahuaONVIFHint covers the generic identity emitted by the Lechange
// firmware family used in our Dahua fleet (hardware=IP_Camera, name=General).
// It is intentionally narrow: a blank ONVIF identity alone is not enough to
// guess a private protocol, but this stable pair is how these units answer.
func genericDahuaONVIFHint(text string) bool {
	return strings.Contains(text, "ip_camera") && hasTextToken(text, "general")
}

// onvifPortForVendor returns the default control port to offer when ONVIF
// identifies a vendor but does not report a transport port. Dahua-compatible
// devices use DVRIP on 37777 by default; camera.Open handles the 8888 OEM
// fallback if that port is unreachable.
func onvifPortForVendor(vendor string) int {
	switch vendor {
	case "dahua":
		return 37777
	case "raysharp":
		return 80
	case "xiongmai":
		return 34567
	case "tvt":
		return 80
	case "seetong":
		return 8091
	default:
		return 0
	}
}
