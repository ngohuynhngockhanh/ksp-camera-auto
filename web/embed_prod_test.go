//go:build prod_obf

package web_test

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"

	"github.com/ngohuynhngockhanh/ksp-camera-auto/web"
)

func TestProdObfEmbeddedAssets(t *testing.T) {
	if !web.IsProdObf {
		t.Fatalf("expected web.IsProdObf == true under -tags prod_obf")
	}
	staticFS, err := web.Static()
	if err != nil {
		t.Fatalf("web.Static() failed: %v", err)
	}

	requiredFiles := []string{
		"index.html",
		"login.html",
		"style.css",
		"ui-core.js",
		"app.js",
		"qrcode.min.js",
		"js/phase1-boot.js",
		"js/views/redbida/index.js",
		"css/views/redbida.css",
		"help/help-index.json",
	}
	for _, file := range requiredFiles {
		data, err := fs.ReadFile(staticFS, file)
		if err != nil {
			t.Fatalf("read required embedded file %s: %v", file, err)
		}
		if len(data) == 0 {
			t.Fatalf("embedded file %s is empty", file)
		}
	}

	obfIdentRe := regexp.MustCompile(`i_[0-9a-f]{4}_0x[0-9a-f]+`)
	jsCount := 0
	cssCount := 0
	htmlCount := 0

	err = fs.WalkDir(staticFS, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		ext := strings.ToLower(path.Ext(p))
		if ext == ".map" || strings.HasSuffix(strings.ToLower(p), ".map") {
			t.Errorf("forbidden source map embedded in prod_obf bundle: %s", p)
			return nil
		}
		data, err := fs.ReadFile(staticFS, p)
		if err != nil {
			t.Errorf("read %s: %v", p, err)
			return nil
		}
		switch ext {
		case ".js", ".mjs":
			jsCount++
			if !bytes.HasPrefix(data, []byte("/*!")) {
				t.Errorf("JS %s does not start with /*! copyright banner", p)
			}
			if !bytes.Contains(data, []byte("SPDX-License-Identifier: LicenseRef-iNut-JSC-Proprietary")) {
				t.Errorf("JS %s missing SPDX proprietary license header", p)
			}
			if path.Base(p) != "qrcode.min.js" && !obfIdentRe.Match(data) {
				t.Errorf("JS %s missing expected Mức 2 hexadecimal obfuscated identifiers (i_<hex4>_0x...)", p)
			}
		case ".css":
			cssCount++
			if !bytes.HasPrefix(data, []byte("/*!")) {
				t.Errorf("CSS %s does not start with /*! copyright banner", p)
			}
			if !bytes.Contains(data, []byte("SPDX-License-Identifier: LicenseRef-iNut-JSC-Proprietary")) {
				t.Errorf("CSS %s missing SPDX proprietary license header", p)
			}
		case ".html":
			htmlCount++
			if !bytes.Contains(data, []byte("SPDX-License-Identifier: LicenseRef-iNut-JSC-Proprietary")) {
				t.Errorf("HTML %s missing bilingual legal comment", p)
			}
			if !bytes.Contains(data, []byte("noindex, nofollow, noarchive, nosnippet, noai, noimageai")) {
				t.Errorf("HTML %s missing anti-AI meta robots tag", p)
			}
			if !bytes.Contains(data, []byte(`meta name="copyright"`)) {
				t.Errorf("HTML %s missing meta copyright tag", p)
			}
		case ".json":
			var parsed any
			if err := json.Unmarshal(data, &parsed); err != nil {
				t.Errorf("JSON %s corrupted during build: %v", p, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir staticFS: %v", err)
	}
	if jsCount < 40 || cssCount < 5 || htmlCount < 2 {
		t.Fatalf("unexpectedly few embedded files: js=%d css=%d html=%d", jsCount, cssCount, htmlCount)
	}

	// Verify runtime guard presence in ui-core.js (stringArray base64 or defineProperty)
	uiCore, err := staticFS.Open("ui-core.js")
	if err != nil {
		t.Fatalf("open ui-core.js: %v", err)
	}
	defer uiCore.Close()
	uiBytes, _ := io.ReadAll(uiCore)
	if bytes.Contains(uiBytes, []byte("/* Shared UI primitives.")) {
		t.Errorf("ui-core.js still contains raw source comments under prod_obf")
	}

	// Verify 0 internal top-level function/variable names survive in app.js and ESM modules
	appBytes, err := fs.ReadFile(staticFS, "app.js")
	if err != nil {
		t.Fatalf("read app.js: %v", err)
	}
	for _, sym := range []string{
		"function rememberProbeResult",
		"normalizedHash",
		"cameraHashParts",
		"currentAutomationTask",
		"currentCameraTask",
		"renderCameraTask",
		"renderAutomationTask",
		"wireSettingsPopover",
		"resolveLegacyHash",
		"NAV_ITEMS",
		"HASH_ALIASES",
	} {
		if bytes.Contains(appBytes, []byte(sym)) {
			t.Errorf("app.js leaked plaintext internal identifier %q under prod_obf", sym)
		}
	}

	mqttBytes, err := fs.ReadFile(staticFS, "js/views/mqtt-relay.js")
	if err != nil {
		t.Fatalf("read js/views/mqtt-relay.js: %v", err)
	}
	for _, sym := range []string{"sanitizeProfileForSave", "detectTransportInfo", "detectBrokerHint"} {
		if bytes.Contains(mqttBytes, []byte(sym)) {
			t.Errorf("js/views/mqtt-relay.js leaked non-exported internal helper %q under prod_obf", sym)
		}
	}
}
