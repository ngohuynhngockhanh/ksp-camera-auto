package bidahub

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"strings"
)

func bareVIPHost(vip string) string {
	v := strings.TrimSpace(vip)
	if idx := strings.IndexByte(v, '/'); idx > 0 {
		v = v[:idx]
	}
	return strings.TrimSpace(v)
}

func firstValidIPv4(raw string, allowGatewayHost bool) string {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == ';' || r == ' ' || r == '\t'
	})
	for _, f := range fields {
		host := bareVIPHost(f)
		if host == "" {
			continue
		}
		ip := net.ParseIP(host)
		if ip == nil {
			continue
		}
		ip4 := ip.To4()
		if ip4 == nil || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsMulticast() || ip.IsUnspecified() {
			continue
		}
		if ip4[3] == 0 || ip4[3] == 255 {
			continue
		}
		if !allowGatewayHost && ip4[3] == 1 {
			continue
		}
		return ip4.String()
	}
	return ""
}

func defaultSchemeForHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if idx := strings.IndexByte(h, ':'); idx > 0 && !strings.HasPrefix(h, "[") {
		h = h[:idx]
	}
	h = strings.TrimSuffix(strings.Trim(h, "[]"), ".")
	if h == "video.io.vn" || strings.HasSuffix(h, ".video.io.vn") || net.ParseIP(h) != nil {
		return "http"
	}
	return "https"
}

func sanitizePublicOriginURL(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if !strings.Contains(s, "://") {
		trimmed := strings.TrimLeft(s, "/")
		hostPart := trimmed
		if idx := strings.IndexAny(hostPart, "/?#"); idx >= 0 {
			hostPart = hostPart[:idx]
		}
		if at := strings.LastIndexByte(hostPart, '@'); at >= 0 {
			hostPart = hostPart[at+1:]
		}
		s = defaultSchemeForHost(hostPart) + "://" + trimmed
	}
	u, err := url.Parse(s)
	if err != nil {
		return ""
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme != "http" && scheme != "https" {
		return ""
	}
	host := strings.TrimSpace(u.Host)
	if host == "" || strings.ContainsAny(host, " \t\r\n/@\\") {
		return ""
	}
	return scheme + "://" + host
}

func isPublicDomainHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "" || h == "localhost" {
		return false
	}
	if idx := strings.IndexByte(h, ':'); idx > 0 && !strings.HasPrefix(h, "[") {
		h = h[:idx]
	}
	h = strings.Trim(h, "[]")
	if h == "" || !strings.Contains(h, ".") {
		return false
	}
	return net.ParseIP(h) == nil
}

func extractMatchHostIPv4(hosts []string) string {
	for _, h := range hosts {
		if ip := firstValidIPv4(h, true); ip != "" {
			return ip
		}
	}
	return ""
}

func extractMatchHostDomain(hosts []string) string {
	for _, h := range hosts {
		clean := strings.TrimSpace(h)
		if isPublicDomainHost(clean) {
			return clean
		}
	}
	return ""
}

func formatCamID(num int) string {
	if num < 10 {
		return fmt.Sprintf("camera0%d", num)
	}
	return fmt.Sprintf("camera%d", num)
}

// ParseRescuePeersJSON parses redbida-go's rescue_box_json value (either an array or single object),
// returning enabled peers with CameraOffset > 0 and sanitized public URLs (zero secrets).
func ParseRescuePeersJSON(raw string) []RescuePeer {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var parsed []RescuePeer
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		var single RescuePeer
		if err2 := json.Unmarshal([]byte(raw), &single); err2 != nil {
			return nil
		}
		if single.Name != "" || single.VIP != "" {
			parsed = []RescuePeer{single}
		}
	}
	if len(parsed) == 0 {
		return nil
	}
	byKey := make(map[string]RescuePeer, len(parsed))
	order := make([]string, 0, len(parsed))
	for _, p := range parsed {
		p.Name = strings.TrimSpace(p.Name)
		p.Iface = strings.TrimSpace(p.Iface)
		p.VIP = strings.TrimSpace(p.VIP)
		p.FRPCSubdomain = strings.TrimSpace(p.FRPCSubdomain)
		p.UITitle = strings.TrimSpace(p.UITitle)
		if p.PublicSiteURL != "" {
			p.PublicSiteURL = sanitizePublicOriginURL(p.PublicSiteURL)
		}
		key := strings.ToLower(p.Name)
		if key == "" {
			key = strings.ToLower(bareVIPHost(p.VIP))
		}
		if key == "" {
			continue
		}
		if _, ok := byKey[key]; !ok {
			order = append(order, key)
		}
		byKey[key] = p
	}
	out := make([]RescuePeer, 0, len(order))
	for _, k := range order {
		p := byKey[k]
		if p.Enabled && p.CameraOffset > 0 {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// SanitizeRescuePeers returns a deep copy of peers with PublicSiteURL stripped of
// any userinfo, path, query string, or fragment (zero-secret guarantee).
func SanitizeRescuePeers(peers []RescuePeer) []RescuePeer {
	if len(peers) == 0 {
		return nil
	}
	out := make([]RescuePeer, len(peers))
	for i, p := range peers {
		cp := p
		if len(p.MatchHosts) > 0 {
			cp.MatchHosts = append([]string(nil), p.MatchHosts...)
		}
		if cp.PublicSiteURL != "" {
			cp.PublicSiteURL = sanitizePublicOriginURL(cp.PublicSiteURL)
		}
		out[i] = cp
	}
	return out
}

// SanitizeRescueBoxJSON parses raw rescue_box_json and re-serializes it with
// all public_site_url values stripped of credentials, paths, query strings, and fragments.
func SanitizeRescueBoxJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	peers := ParseRescuePeersJSON(trimmed)
	if len(peers) == 0 {
		return "[]"
	}
	b, err := json.Marshal(peers)
	if err != nil {
		return "[]"
	}
	return string(b)
}

// EffectiveBoxRescuePeers returns active rescue peers for a Box, reading Box.RescuePeers
// or falling back to parsing Box.RedBidaKeys["rescue_box_json"].
func EffectiveBoxRescuePeers(b *Box) []RescuePeer {
	if b == nil {
		return nil
	}
	if len(b.RescuePeers) > 0 {
		out := make([]RescuePeer, 0, len(b.RescuePeers))
		for _, p := range b.RescuePeers {
			if p.Enabled && p.CameraOffset > 0 {
				out = append(out, p)
			}
		}
		if len(out) > 0 {
			return SanitizeRescuePeers(out)
		}
	}
	if b.RedBidaKeys != nil {
		if raw := strings.TrimSpace(b.RedBidaKeys["rescue_box_json"]); raw != "" {
			return ParseRescuePeersJSON(raw)
		}
	}
	return nil
}

// ResolveBoxVirtualIP resolves the primary LAN Virtual IP for a Box, prioritizing
// RedBida *_virtual_ip / qr_ip keys, then Box.VirtualIP, then falling back to Box.LANIP.
func ResolveBoxVirtualIP(b *Box) (string, string) {
	if b == nil {
		return "", ""
	}
	if b.RedBidaKeys != nil {
		for _, k := range []string{"eth0_virtual_ip", "end0_virtual_ip", "lan0_virtual_ip", "wlan0_virtual_ip", "qr_ip"} {
			if ip := firstValidIPv4(b.RedBidaKeys[k], false); ip != "" {
				return ip, "virtual_ip"
			}
		}
	}
	if ip := firstValidIPv4(b.VirtualIP, false); ip != "" {
		return ip, "virtual_ip"
	}
	if ip := firstValidIPv4(b.LANIP, true); ip != "" {
		return ip, "lan_ip"
	}
	return "", ""
}

func rescuePeerPublicOrigin(p RescuePeer) string {
	if origin := sanitizePublicOriginURL(p.PublicSiteURL); origin != "" {
		return origin
	}
	if sub := strings.TrimSpace(p.FRPCSubdomain); sub != "" {
		if strings.Contains(sub, ".") {
			return sanitizePublicOriginURL(sub)
		}
		return sanitizePublicOriginURL(sub + ".video.io.vn")
	}
	if dom := extractMatchHostDomain(p.MatchHosts); dom != "" {
		return sanitizePublicOriginURL(dom)
	}
	return ""
}

// BuildBoxNVRLinks builds secret-free ?nvr links for a Box and all of its active rescue peers.
func BuildBoxNVRLinks(b *Box) (NVRLinkInfo, []NVRLinkInfo) {
	if b == nil {
		return NVRLinkInfo{}, nil
	}
	vip, ipSource := ResolveBoxVirtualIP(b)
	label := strings.TrimSpace(b.Name)
	if label == "" {
		label = strings.TrimSpace(b.ClubName)
	}
	if label == "" {
		label = b.ID
	}

	camCount := b.CamerasCount
	if camCount <= 0 {
		camCount = len(b.Cameras)
	}
	camRange := ""
	if camCount > 0 {
		camRange = fmt.Sprintf("%s..%s", formatCamID(1), formatCamID(camCount))
	}

	lanURL := ""
	note := "Chưa cấu hình IP ảo LAN"
	if vip != "" {
		lanURL = "http://" + vip + "/?nvr"
		if ipSource == "virtual_ip" {
			note = "IP ảo LAN cố định của Box"
		} else {
			note = "IP LAN của Box (chưa cấu hình IP ảo riêng)"
		}
	}

	pubURL := ""
	if dom := strings.TrimSpace(b.StoreDomain); dom != "" {
		if origin := sanitizePublicOriginURL(dom); origin != "" {
			pubURL = origin + "/?nvr"
		}
	}

	primary := NVRLinkInfo{
		ID:          b.ID,
		Label:       label,
		Kind:        "box",
		VirtualIP:   vip,
		IPSource:    ipSource,
		LANURL:      lanURL,
		PublicURL:   pubURL,
		CameraCount: camCount,
		CameraRange: camRange,
		Note:        note,
	}

	peers := EffectiveBoxRescuePeers(b)
	if len(peers) == 0 {
		return primary, nil
	}

	rescues := make([]NVRLinkInfo, 0, len(peers))
	for _, p := range peers {
		peerName := strings.TrimSpace(p.Name)
		peerLabel := strings.TrimSpace(p.UITitle)
		if peerLabel == "" {
			peerLabel = peerName
		}
		if peerLabel == "" {
			peerLabel = "Box Rescue"
		}
		cnt := p.CameraCount
		if cnt <= 0 {
			cnt = 16
		}
		firstCam := p.CameraOffset + 1
		lastCam := firstCam + cnt - 1
		rRange := fmt.Sprintf("%s..%s", formatCamID(firstCam), formatCamID(lastCam))

		peerVIP := firstValidIPv4(p.VIP, false)
		if peerVIP == "" {
			peerVIP = firstValidIPv4(bareVIPHost(p.VIP), true)
		}
		origVIP := extractMatchHostIPv4(p.MatchHosts)
		rPubURL := ""
		if origin := rescuePeerPublicOrigin(p); origin != "" {
			rPubURL = origin + "/?nvr"
		}

		info := NVRLinkInfo{
			ID:           peerName,
			Label:        peerLabel,
			Kind:         "rescue",
			HostedBy:     b.ID,
			OriginalVIP:  origVIP,
			PublicURL:    rPubURL,
			CameraOffset: p.CameraOffset,
			CameraCount:  cnt,
			CameraRange:  rRange,
		}

		if peerVIP != "" {
			info.VirtualIP = peerVIP
			info.IPSource = "direct_vip"
			info.LANURL = "http://" + peerVIP + "/?nvr"
			info.Note = fmt.Sprintf("IP ảo riêng đại diện Rescue trên LAN (qua %s)", b.ID)
		} else if vip != "" {
			info.VirtualIP = vip
			info.IPSource = "host_vip_proxy"
			if peerName != "" {
				info.LANURL = "http://" + vip + "/?nvr&rescue_peer=" + url.QueryEscape(peerName)
			}
			if origVIP != "" {
				info.Note = fmt.Sprintf("Giữ ARP LAN %s (vip trống) — mở LAN qua IP ảo máy đại diện %s (%s)", origVIP, vip, b.ID)
			} else {
				info.Note = fmt.Sprintf("Chưa gán VIP riêng — mở LAN qua IP ảo máy đại diện %s (%s)", vip, b.ID)
			}
		} else {
			info.IPSource = "public_only"
			if origVIP != "" {
				info.Note = fmt.Sprintf("Giữ ARP LAN %s, chưa có IP ảo máy đại diện — dùng tên miền công khai", origVIP)
			} else {
				info.Note = "Chưa có IP ảo LAN — sử dụng tên miền công khai"
			}
		}
		rescues = append(rescues, info)
	}

	return primary, rescues
}

// BuildClubNVRLinks collects all primary box and rescue peer ?nvr links for a club.
func BuildClubNVRLinks(boxes []*Box) []NVRLinkInfo {
	if len(boxes) == 0 {
		return nil
	}
	out := make([]NVRLinkInfo, 0, len(boxes))
	for _, b := range boxes {
		primary, rescues := BuildBoxNVRLinks(b)
		if primary.LANURL != "" || primary.PublicURL != "" {
			out = append(out, primary)
		}
		out = append(out, rescues...)
	}
	return out
}
