package importer

import (
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/internal/config"
)

func TestParseShinobi(t *testing.T) {
	// Placeholder creds/IPs — same shape as a Shinobi export. Hik RTSP path is
	// /Streaming/Channels/<n>; Dahua is /cam/realmonitor.
	data := `[
	 {"ke":"wifi","mid":"camera01","name":"Camera01","host":"10.0.0.10",
	  "details":{"auto_host":"rtsp://user1:secretA@10.0.0.10:554/Streaming/Channels/101","muser":"user1","mpass":"secretA"}},
	 {"mid":"dh01","name":"DahuaCam",
	  "details":{"auto_host":"rtsp://user2:secretB@10.0.0.20:554/cam/realmonitor?channel=1&subtype=0"}},
	 {"mid":"nohost","name":"Broken","details":{"auto_host":""}}
	]`
	res, err := ParseShinobi([]byte(data), 80, 37777)
	if err != nil {
		t.Fatalf("ParseShinobi: %v", err)
	}
	if len(res.Devices) != 2 || res.Skipped != 1 {
		t.Fatalf("got %d devices / %d skipped, want 2/1", len(res.Devices), res.Skipped)
	}
	hik := res.Devices[0]
	if hik.Name != "Camera01" || hik.Host != "10.0.0.10" || hik.Vendor != config.VendorHikvision ||
		hik.Username != "user1" || hik.Password != "secretA" || hik.Port != 80 {
		t.Errorf("hik parse wrong: %+v", hik)
	}
	dh := res.Devices[1]
	if dh.Vendor != config.VendorDahua || dh.Host != "10.0.0.20" || dh.Username != "user2" ||
		dh.Password != "secretB" || dh.Port != 37777 {
		t.Errorf("dahua detect wrong: %+v", dh)
	}
}

func TestParseShinobiStringifiedDetails(t *testing.T) {
	// Live Shinobi API returns details as a JSON-encoded STRING.
	data := `[{"mid":"cam1","name":"StrCam","details":"{\"auto_host\":\"rtsp://u:p@10.0.0.7:554/Streaming/Channels/101\",\"muser\":\"u\",\"mpass\":\"p\"}"}]`
	res, err := ParseShinobi([]byte(data), 80, 37777)
	if err != nil {
		t.Fatalf("ParseShinobi: %v", err)
	}
	if len(res.Devices) != 1 {
		t.Fatalf("got %d devices, want 1", len(res.Devices))
	}
	d := res.Devices[0]
	if d.Host != "10.0.0.7" || d.Vendor != config.VendorHikvision || d.Username != "u" || d.Password != "p" {
		t.Errorf("stringified details parsed wrong: %+v", d)
	}
}

func TestParseShinobiTVTMultiChannel(t *testing.T) {
	data := `[
	 {"mid":"camera01","name":"Camera01","host":"192.168.1.253",
	  "details":{"auto_host":"rtsp://rtsp:secret%40@192.168.1.253:554/chID=2&streamType=main&linkType=tcp","muser":"rtsp","mpass":"secret%40"}},
	 {"mid":"camera02","name":"Camera02","host":"192.168.1.253",
	  "details":{"auto_host":"rtsp://rtsp:secret%40@192.168.1.253:554/chID=3&streamType=main&linkType=tcp","muser":"rtsp","mpass":"secret%40"}}
	]`
	res, err := ParseShinobi([]byte(data), 8000, 37777)
	if err != nil {
		t.Fatalf("ParseShinobi TVT: %v", err)
	}
	if len(res.Devices) != 2 {
		t.Fatalf("got %d devices, want 2", len(res.Devices))
	}
	if res.Devices[0].Vendor != config.VendorTVT || res.Devices[0].Port != 80 || res.Devices[0].NVRChannel != 2 || res.Devices[0].ID != "192.168.1.253:80-c2" {
		t.Fatalf("unexpected TVT device[0]: %+v", res.Devices[0])
	}
	if res.Devices[1].Vendor != config.VendorTVT || res.Devices[1].NVRChannel != 3 || res.Devices[1].Password != "secret@" {
		t.Fatalf("unexpected TVT device[1]: %+v", res.Devices[1])
	}
}

func TestParseShinobiSeetong(t *testing.T) {
	const md5Sample = "0123456789abcdef0123456789abcdef"
	const testFixtureCred = "fixture-seetong-plain"
	data := `[
	 {"mid":"cam01","name":"Luxury Cam 01","host":"192.168.1.181",
	  "details":{"auto_host":"rtsp://192.168.1.181:554/mpeg4?username=admin&password=` + md5Sample + `","muser":"admin","mpass":"` + testFixtureCred + `"}},
	 {"mid":"cam02","name":"Luxury Cam 02","host":"192.168.1.182",
	  "details":{"auto_host":"rtsp://192.168.1.182:554/mpeg4cif?username=operator&password=` + md5Sample + `"}},
	 {"mid":"cam03","name":"Luxury Cam 03","host":"192.168.1.183",
	  "details":{"auto_host":"rtsp://192.168.1.183:554/live?username=admin&password=` + md5Sample + `"}}
	]`
	res, err := ParseShinobi([]byte(data), 8000, 37777)
	if err != nil {
		t.Fatalf("ParseShinobi Seetong: %v", err)
	}
	if len(res.Devices) != 3 {
		t.Fatalf("got %d devices, want 3", len(res.Devices))
	}
	for i, d := range res.Devices {
		if d.Vendor != config.VendorSeetong {
			t.Errorf("device[%d] vendor = %q, want %q", i, d.Vendor, config.VendorSeetong)
		}
		if d.Port != 8091 {
			t.Errorf("device[%d] port = %d, want 8091", i, d.Port)
		}
	}
	if res.Devices[0].Password != testFixtureCred {
		t.Errorf("device[0] plaintext cred mismatch: %+v", res.Devices[0])
	}
	// Query username extracted, MD5 hash MUST NOT be stored as plaintext Password.
	if res.Devices[1].Username != "operator" || res.Devices[1].Password != "" {
		t.Errorf("device[1] unexpected creds: user=%q pass=%q", res.Devices[1].Username, res.Devices[1].Password)
	}
}

func TestParseShinobiVNFleetFiveVendorsAndPriority(t *testing.T) {
	const testFixtureCred = "fixture-import-cred-01"
	data := `[
	 {"mid":"td01","name":"Tiandy IPC","host":"192.168.1.30",
	  "details":{"auto_host":"rtsp://admin:` + testFixtureCred + `@192.168.1.30:554/1/1?transmode=unicast&profile=vaom"}},
	 {"mid":"td02","name":"Tiandy Short Ch2","host":"192.168.1.31",
	  "details":{"auto_host":"rtsp://admin:` + testFixtureCred + `@192.168.1.31:554/2/1"}},
	 {"mid":"unv01","name":"Uniview IPC","host":"192.168.1.40",
	  "details":{"auto_host":"rtsp://admin:` + testFixtureCred + `@192.168.1.40:554/media/video1"}},
	 {"mid":"unv02","name":"Uniview NVR Ch3","host":"192.168.1.41",
	  "details":{"auto_host":"rtsp://admin:` + testFixtureCred + `@192.168.1.41:554/unicast/c3/s0/live"}},
	 {"mid":"tp01","name":"Tapo IPC","host":"192.168.1.50",
	  "details":{"auto_host":"rtsp://admin:` + testFixtureCred + `@192.168.1.50:554/stream1"}},
	 {"mid":"tp02","name":"VIGI NVR Ch4","host":"192.168.1.51",
	  "details":{"auto_host":"rtsp://admin:` + testFixtureCred + `@192.168.1.51:554/live/4/1/avm"}},
	 {"mid":"ov01","name":"HeroSpeed ONVIF","host":"192.168.1.60",
	  "details":{"auto_host":"rtsp://admin:` + testFixtureCred + `@192.168.1.60:80/0"}},
	 {"mid":"ov02","name":"Generic ONVIF","host":"192.168.1.61",
	  "details":{"auto_host":"rtsp://admin:` + testFixtureCred + `@192.168.1.61:554/onvif1"}}
	]`
	res, err := ParseShinobi([]byte(data), 8000, 37777)
	if err != nil {
		t.Fatalf("ParseShinobi: %v", err)
	}
	want := []struct {
		vendor config.Vendor
		port   int
		ch     int
	}{
		{config.VendorTiandy, 80, 1},
		{config.VendorTiandy, 80, 2},
		{config.VendorUniview, 80, 1},
		{config.VendorUniview, 80, 3},
		{config.VendorTPLink, 443, 0},
		{config.VendorTPLink, 443, 4},
		{config.VendorONVIF, 80, 0},
		{config.VendorONVIF, 80, 0},
	}
	if len(res.Devices) != len(want) {
		t.Fatalf("len(Devices) = %d, want %d", len(res.Devices), len(want))
	}
	for i, w := range want {
		d := res.Devices[i]
		if d.Vendor != w.vendor || d.Port != w.port || d.NVRChannel != w.ch {
			t.Errorf("device[%d] (%s) = vendor:%q port:%d ch:%d, want vendor:%q port:%d ch:%d",
				i, d.Name, d.Vendor, d.Port, d.NVRChannel, w.vendor, w.port, w.ch)
		}
	}
}
