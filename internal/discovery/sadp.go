package discovery

import (
	"context"
	"encoding/xml"
	"net"
	"strings"
	"time"
)

const sadpMulticastAddr = "239.255.255.250:37020"

// buildSADPProbe renders Hikvision's SADP inquiry probe with a freshly
// generated UUID. Split out from scanSADP so it's unit-testable without
// depending on network I/O.
func buildSADPProbe() string {
	return "<?xml version=\"1.0\" encoding=\"utf-8\"?><Probe><Uuid>" + newUUID() + "</Uuid><Types>inquiry</Types></Probe>"
}

// sadpProbeMatch is Hikvision/EZVIZ's SADP ProbeMatch reply. Only the fields we
// care about for onboarding (model, serial, MAC, IP, software version, and SDK
// Port 8000/8443 advertisement) are decoded.
type sadpProbeMatch struct {
	XMLName                xml.Name `xml:"ProbeMatch"`
	DeviceType             string   `xml:"DeviceType"`
	DeviceDescription      string   `xml:"DeviceDescription"`
	DeviceSN               string   `xml:"DeviceSN"`
	CommandPort            int      `xml:"CommandPort"`
	SDKServerStatus        string   `xml:"SDKServerStatus"`
	SDKOverTLSServerStatus string   `xml:"SDKOverTLSServerStatus"`
	SDKOverTLSPort         int      `xml:"SDKOverTLSPort"`
	MAC                    string   `xml:"MAC"`
	IPv4Address            string   `xml:"IPv4Address"`
	SoftwareVersion        string   `xml:"SoftwareVersion"`
}

func parseSADPProbeMatch(data []byte) (sadpProbeMatch, error) {
	var m sadpProbeMatch
	if err := xml.Unmarshal(data, &m); err != nil {
		return sadpProbeMatch{}, err
	}
	return m, nil
}

func isEZVIZSADP(m sadpProbeMatch) bool {
	for _, s := range []string{m.DeviceDescription, m.DeviceSN, m.DeviceType} {
		up := strings.ToUpper(strings.TrimSpace(s))
		if up == "" {
			continue
		}
		if strings.HasPrefix(up, "CS-") || strings.Contains(up, "EZVIZ") {
			return true
		}
	}
	return false
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func sadpMatchToResult(m sadpProbeMatch, fallbackIP string) Result {
	ip := strings.TrimSpace(m.IPv4Address)
	if ip == "" {
		ip = fallbackIP
	}
	devType := strings.TrimSpace(m.DeviceType)
	devDesc := strings.TrimSpace(m.DeviceDescription)
	model := devType
	if model == "" || (isAllDigits(model) && devDesc != "") {
		model = devDesc
	}

	var port int
	if isEZVIZSADP(m) {
		sdkOn := strings.EqualFold(strings.TrimSpace(m.SDKServerStatus), "true")
		tlsOn := strings.EqualFold(strings.TrimSpace(m.SDKOverTLSServerStatus), "true")
		if sdkOn && m.CommandPort > 0 {
			port = m.CommandPort
		} else if tlsOn && m.SDKOverTLSPort > 0 {
			port = m.SDKOverTLSPort
		}
	}

	return Result{
		IP:     ip,
		Port:   port,
		Vendor: "hikvision",
		Model:  model,
		MAC:    strings.TrimSpace(m.MAC),
		Name:   strings.TrimSpace(m.SoftwareVersion),
		Via:    "hikvision-sadp",
	}
}

// scanSADP multicasts a SADP inquiry probe and collects ProbeMatch replies
// for the given timeout.
func scanSADP(ctx context.Context, timeout time.Duration) ([]Result, error) {
	dst, err := net.ResolveUDPAddr("udp4", sadpMulticastAddr)
	if err != nil {
		return nil, err
	}
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	probe := buildSADPProbe()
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
			break
		}
		m, err := parseSADPProbeMatch(buf[:n])
		if err != nil {
			continue
		}
		results = append(results, sadpMatchToResult(m, addr.IP.String()))
	}
	return results, nil
}
