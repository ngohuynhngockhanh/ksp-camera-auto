package bidahub

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBuildBoxNVRLinksPrimaryAndRescueModes(t *testing.T) {
	rescueJSON := `[
		{
			"name": "inut_204_83",
			"enabled": true,
			"iface": "eth0",
			"vip": "",
			"match_hosts": ["192.168.1.239", "store-toptn2.video.io.vn"],
			"camera_offset": 20,
			"camera_count": 13,
			"public_site_url": "http://admin:topsecret@store-toptn2.video.io.vn/bad?nvr=pass999&token=tok123&key=k1",
			"frpc_subdomain": "store-toptn2",
			"ui_title": "Top Billiards Thái Nguyên - CS2"
		},
		{
			"name": "inut_205_122",
			"enabled": true,
			"iface": "lan0",
			"vip": "192.168.5.122/24",
			"match_hosts": ["192.168.5.122", "store-magic-1.video.io.vn"],
			"camera_offset": 33,
			"camera_count": 16,
			"public_site_url": "http://store-magic-1.video.io.vn",
			"frpc_subdomain": "store-magic-1",
			"ui_title": "Magic Arena - 1"
		}
	]`

	box := &Box{
		ID:           "inut_204_38",
		Name:         "Top Billiards Thái Nguyên - Box 1",
		VirtualIP:    "192.168.1.133",
		LANIP:        "192.168.1.133",
		StoreDomain:  "store-toptn1.video.io.vn",
		CamerasCount: 20,
		RedBidaKeys: map[string]string{
			"eth0_virtual_ip": "192.168.1.133/24",
			"rescue_box_json": rescueJSON,
		},
	}

	primary, rescues := BuildBoxNVRLinks(box)
	if primary.VirtualIP != "192.168.1.133" || primary.IPSource != "virtual_ip" {
		t.Fatalf("unexpected primary VIP: %+v", primary)
	}
	if primary.LANURL != "http://192.168.1.133/?nvr" {
		t.Fatalf("expected http://192.168.1.133/?nvr, got %q", primary.LANURL)
	}
	if primary.PublicURL != "http://store-toptn1.video.io.vn/?nvr" {
		t.Fatalf("expected http://store-toptn1.video.io.vn/?nvr for *.video.io.vn, got %q", primary.PublicURL)
	}
	if len(rescues) != 2 {
		t.Fatalf("expected 2 rescues, got %d", len(rescues))
	}

	r83 := rescues[0]
	if r83.ID != "inut_204_83" || r83.IPSource != "host_vip_proxy" || r83.OriginalVIP != "192.168.1.239" {
		t.Fatalf("unexpected inut_204_83 rescue link: %+v", r83)
	}
	if r83.LANURL != "http://192.168.1.133/?nvr&rescue_peer=inut_204_83" {
		t.Fatalf("unexpected host_vip_proxy LAN URL: %q", r83.LANURL)
	}
	if r83.PublicURL != "http://store-toptn2.video.io.vn/?nvr" {
		t.Fatalf("expected sanitized public URL without secrets, got %q", r83.PublicURL)
	}
	if r83.HostedBy != "inut_204_38" || r83.CameraRange != "camera21..camera33" {
		t.Fatalf("unexpected metadata on r83: %+v", r83)
	}

	r122 := rescues[1]
	if r122.ID != "inut_205_122" || r122.IPSource != "direct_vip" || r122.LANURL != "http://192.168.5.122/?nvr" {
		t.Fatalf("unexpected direct VIP rescue link: %+v", r122)
	}

	// Host with no LAN/Virtual IP + rescue vip=="" -> public_only, never broken URL
	noIPBox := &Box{
		ID:          "inut_204_99",
		Name:        "No IP Box",
		StoreDomain: "store-noip.video.io.vn",
		RedBidaKeys: map[string]string{
			"rescue_box_json": `[{"name":"inut_204_83","enabled":true,"vip":"","match_hosts":["192.168.1.239"],"camera_offset":20,"camera_count":13,"frpc_subdomain":"store-toptn2"}]`,
		},
	}
	pNoIP, rNoIP := BuildBoxNVRLinks(noIPBox)
	if pNoIP.LANURL != "" || len(rNoIP) != 1 || rNoIP[0].IPSource != "public_only" || rNoIP[0].LANURL != "" || rNoIP[0].PublicURL != "http://store-toptn2.video.io.vn/?nvr" {
		t.Fatalf("expected clean public_only fallback without broken LAN URL: primary=%+v rescues=%+v", pNoIP, rNoIP)
	}

	// Custom .inut.io.vn domain keeps https:// scheme
	httpsBox := &Box{
		ID:          "inut_204_77",
		Name:        "HTTPS Venue",
		VirtualIP:   "192.168.1.177",
		StoreDomain: "club.p2p.inut.io.vn",
	}
	pHTTPS, _ := BuildBoxNVRLinks(httpsBox)
	if pHTTPS.PublicURL != "https://club.p2p.inut.io.vn/?nvr" {
		t.Fatalf("expected https:// for .inut.io.vn domain, got %q", pHTTPS.PublicURL)
	}
}

func TestReadRedBidaKeysIncludesRescueBoxJSONAndHeartbeatSyncsPeers(t *testing.T) {
	dir := t.TempDir()
	rescueJSON := `[{"name":"inut_204_83","enabled":true,"vip":"","match_hosts":["192.168.1.239","store-toptn2.video.io.vn"],"camera_offset":20,"camera_count":13,"public_site_url":"http://store-toptn2.video.io.vn","frpc_subdomain":"store-toptn2","ui_title":"Top CS2"}]`
	_ = os.WriteFile(filepath.Join(dir, "eth0_virtual_ip"), []byte("192.168.1.133/24\n"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "rescue_box_json"), []byte(rescueJSON), 0o644)

	keys := readRedBidaKeys(dir)
	if keys["rescue_box_json"] == "" || keys["eth0_virtual_ip"] != "192.168.1.133/24" {
		t.Fatalf("expected readRedBidaKeys to include rescue_box_json and eth0_virtual_ip, got %+v", keys)
	}

	b := &Box{ID: "inut_204_38"}
	applyBoxIdentity(b, HeartbeatPayload{
		LANIP:       "192.168.1.133",
		RedBidaKeys: keys,
	})
	if b.VirtualIP != "192.168.1.133" {
		t.Fatalf("expected bare VirtualIP 192.168.1.133, got %q", b.VirtualIP)
	}
	if len(b.RescuePeers) != 1 || b.RescuePeers[0].Name != "inut_204_83" {
		t.Fatalf("expected parsed RescuePeers from heartbeat, got %+v", b.RescuePeers)
	}

	// Subsequent heartbeat without rescue_box_json MUST clear stale RescuePeers
	delete(keys, "rescue_box_json")
	applyBoxIdentity(b, HeartbeatPayload{
		LANIP:       "192.168.1.133",
		RedBidaKeys: keys,
	})
	if len(b.RescuePeers) != 0 {
		t.Fatalf("expected stale RescuePeers cleared when rescue_box_json is removed, got %+v", b.RescuePeers)
	}
}

func TestBidaHubNVRLinksAcrossBoxDetailHandoverPortalRedBidaAndMCP(t *testing.T) {
	srv, _ := newTestHubServer(t)

	rescueJSON := `[{"name":"inut_204_83","enabled":true,"iface":"eth0","vip":"","match_hosts":["192.168.1.239","store-toptn2.video.io.vn"],"camera_offset":20,"camera_count":13,"public_site_url":"http://store-toptn2.video.io.vn/?nvr=shouldnotleak","frpc_subdomain":"store-toptn2","ui_title":"Top Billiards Thái Nguyên - CS2"}]`

	// Inject rescue_box_json onto inut_204_38 via RedBida apply API
	hdr := map[string]string{"X-Hub-Key": srv.cfg.APIKey}
	recApply, _ := doHubRequest(t, srv, http.MethodPost, "/fleet/api/boxes/inut_204_38/redbida/apply", map[string]any{
		"eth0_virtual_ip": "192.168.1.133",
		"store_domain":    "store-toptn1.video.io.vn",
		"cstore_domain":   "c-store-toptn1.video.io.vn",
		"keys": map[string]string{
			"rescue_box_json": rescueJSON,
		},
	}, hdr)
	if recApply.Code != http.StatusOK {
		t.Fatalf("redbida apply failed: %d %s", recApply.Code, recApply.Body.String())
	}

	// 1. Box detail API (/fleet/api/boxes/inut_204_38)
	recBox, boxData := doHubRequest(t, srv, http.MethodGet, "/fleet/api/boxes/inut_204_38", nil, hdr)
	if recBox.Code != http.StatusOK {
		t.Fatalf("box detail failed: %d", recBox.Code)
	}
	if strings.Contains(recBox.Body.String(), "shouldnotleak") {
		t.Fatalf("box detail leaked secret query param from public_site_url")
	}
	nvrLinksMap, _ := boxData["nvr_links"].(map[string]any)
	prim, _ := nvrLinksMap["primary"].(map[string]any)
	rescues, _ := nvrLinksMap["rescues"].([]any)
	if prim["lan_nvr_url"] != "http://192.168.1.133/?nvr" || len(rescues) != 1 {
		t.Fatalf("unexpected box detail nvr_links: %+v", nvrLinksMap)
	}
	r0 := rescues[0].(map[string]any)
	if r0["lan_nvr_url"] != "http://192.168.1.133/?nvr&rescue_peer=inut_204_83" || r0["public_nvr_url"] != "http://store-toptn2.video.io.vn/?nvr" {
		t.Fatalf("unexpected box detail rescue link: %+v", r0)
	}

	// 2. Handover Pack (/fleet/api/handover/inut_204_38)
	recHO, hoData := doHubRequest(t, srv, http.MethodGet, "/fleet/api/handover/inut_204_38", nil, hdr)
	if recHO.Code != http.StatusOK {
		t.Fatalf("handover failed: %d", recHO.Code)
	}
	if !strings.Contains(hoData["zalo_template"].(string), "http://192.168.1.133/?nvr") ||
		!strings.Contains(hoData["zalo_template"].(string), "http://192.168.1.133/?nvr&rescue_peer=inut_204_83") {
		t.Fatalf("handover zalo_template missing primary or rescue ?nvr VIP links: %s", hoData["zalo_template"])
	}
	hoLinks, _ := hoData["nvr_links"].([]any)
	if len(hoLinks) < 2 {
		t.Fatalf("expected >=2 handover nvr_links (boxes + rescue), got %+v", hoLinks)
	}

	// 3. Shop Owner Portal (/portal/{token}/api/status)
	portalTok := hoData["portal_token"].(string)
	recPortal, portalData := doHubRequest(t, srv, http.MethodGet, "/portal/"+portalTok+"/api/status", nil, nil)
	if recPortal.Code != http.StatusOK {
		t.Fatalf("portal status failed: %d", recPortal.Code)
	}
	if strings.Contains(recPortal.Body.String(), "shouldnotleak") {
		t.Fatalf("portal status leaked secret query param")
	}
	found438 := false
	for _, rawB := range portalData["boxes"].([]any) {
		bm := rawB.(map[string]any)
		if bm["id"] == "inut_204_38" {
			found438 = true
			nl := bm["nvr_link"].(map[string]any)
			rl := bm["rescue_nvr_links"].([]any)
			if nl["lan_nvr_url"] != "http://192.168.1.133/?nvr" || len(rl) != 1 {
				t.Fatalf("unexpected portal box 4.38 nvr links: nvr_link=%+v rescue=%+v", nl, rl)
			}
		}
	}
	if !found438 {
		t.Fatalf("expected inut_204_38 in portal status boxes")
	}

	// 4. MCP bidahub_box_inspect & bidahub_handover_pack parity + 0-secret check
	_, opTok, err := srv.Store().CreateMCPKey("nvr-test-op", "operator", "full", "admin")
	if err != nil {
		t.Fatalf("CreateMCPKey failed: %v", err)
	}
	recInspect, inspectData, isErr := callMCPTool(t, srv, "/mcp/"+opTok+"?mode=full", "bidahub_box_inspect", map[string]any{"box_id": "204.38"}, nil)
	if isErr || recInspect.Code != http.StatusOK {
		t.Fatalf("mcp box_inspect failed: isErr=%v code=%d body=%s", isErr, recInspect.Code, recInspect.Body.String())
	}
	if strings.Contains(recInspect.Body.String(), "shouldnotleak") {
		t.Fatalf("mcp box_inspect leaked secret")
	}
	scInspect, _ := inspectData["structuredContent"].(map[string]any)
	mcpNvrMap, _ := scInspect["nvr_links"].(map[string]any)
	mcpRescues, _ := mcpNvrMap["rescues"].([]any)
	if len(mcpRescues) != 1 || mcpRescues[0].(map[string]any)["lan_nvr_url"] != "http://192.168.1.133/?nvr&rescue_peer=inut_204_83" {
		t.Fatalf("mcp box_inspect missing rescue ?nvr LAN link: %#v", mcpNvrMap)
	}

	recMCPHO, mcpHOData, isErrHO := callMCPTool(t, srv, "/mcp/"+opTok+"?mode=full", "bidahub_handover_pack", map[string]any{"box_id": "204.38"}, nil)
	if isErrHO || recMCPHO.Code != http.StatusOK {
		t.Fatalf("mcp handover_pack failed: isErr=%v code=%d", isErrHO, recMCPHO.Code)
	}
	scHO, _ := mcpHOData["structuredContent"].(map[string]any)
	packMap, _ := scHO["pack"].(map[string]any)
	packNvrLinks, _ := packMap["nvr_links"].([]any)
	foundPrimaryMCP, foundRescueMCP := false, false
	for _, rawItem := range packNvrLinks {
		m := rawItem.(map[string]any)
		if m["lan_nvr_url"] == "http://192.168.1.133/?nvr" {
			foundPrimaryMCP = true
		}
		if m["lan_nvr_url"] == "http://192.168.1.133/?nvr&rescue_peer=inut_204_83" {
			foundRescueMCP = true
		}
	}
	if !foundPrimaryMCP || !foundRescueMCP {
		t.Fatalf("mcp handover_pack missing primary/rescue nvr_links: %#v", packNvrLinks)
	}

	// 4b. MCP update_redbida_config MUST sanitize rescue_box_json & sync RescuePeers (and clear when emptied)
	dirtyRescue := `[{"name":"inut_205_122","enabled":true,"iface":"lan0","vip":"192.168.5.122/24","camera_offset":20,"camera_count":16,"public_site_url":"http://u:mcpsecret@store-magic-1.video.io.vn/x?nvr=mcpbad&token=t1","frpc_subdomain":"store-magic-1"}]`
	recMut, _, isErrMut := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_operate", map[string]any{
		"action": "update_redbida_config",
		"box_id": "204.38",
		"keys": map[string]any{
			"rescue_box_json": dirtyRescue,
		},
	}, nil)
	if isErrMut || recMut.Code != http.StatusOK {
		t.Fatalf("mcp update_redbida_config failed: isErr=%v code=%d body=%s", isErrMut, recMut.Code, recMut.Body.String())
	}
	for _, forbidden := range []string{"mcpsecret", "mcpbad", "token=t1"} {
		if strings.Contains(recMut.Body.String(), forbidden) {
			t.Fatalf("mcp update_redbida_config leaked %q in response", forbidden)
		}
	}
	updatedBox, okBox := srv.Store().GetBox("inut_204_38")
	if !okBox || len(updatedBox.RescuePeers) != 1 || updatedBox.RescuePeers[0].Name != "inut_205_122" || updatedBox.RescuePeers[0].PublicSiteURL != "http://store-magic-1.video.io.vn" {
		t.Fatalf("expected MCP update_redbida_config to sanitize & sync RescuePeers, got %+v", updatedBox.RescuePeers)
	}
	if strings.Contains(updatedBox.RedBidaKeys["rescue_box_json"], "mcpbad") {
		t.Fatalf("stored RedBidaKeys[rescue_box_json] retained secret: %s", updatedBox.RedBidaKeys["rescue_box_json"])
	}

	// Emptying rescue_box_json via MCP clears RescuePeers cleanly
	recClear, _, isErrClear := callMCPTool(t, srv, "/mcp/"+opTok, "bidahub_operate", map[string]any{
		"action": "update_redbida_config",
		"box_id": "204.38",
		"keys": map[string]any{
			"rescue_box_json": "",
		},
	}, nil)
	if isErrClear || recClear.Code != http.StatusOK {
		t.Fatalf("mcp clear rescue_box_json failed: isErr=%v code=%d", isErrClear, recClear.Code)
	}
	clearedBox, _ := srv.Store().GetBox("inut_204_38")
	if len(clearedBox.RescuePeers) != 0 {
		t.Fatalf("expected MCP clear rescue_box_json to clear RescuePeers, got %+v", clearedBox.RescuePeers)
	}

	// 5. Embedded static UI contains ?nvr Virtual IP containers
	reqIdx := httptest.NewRequest(http.MethodGet, "/", nil)
	reqIdx.Header.Set("X-Hub-Key", srv.cfg.APIKey)
	recIdx := httptest.NewRecorder()
	srv.ServeHTTP(recIdx, reqIdx)
	if !strings.Contains(recIdx.Body.String(), `id="drawer-nvr-links"`) || !strings.Contains(recIdx.Body.String(), `id="handover-nvr-links-list"`) {
		t.Fatalf("index.html missing ?nvr virtual IP containers")
	}
}
