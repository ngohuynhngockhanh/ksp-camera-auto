//go:build prod_obf

package bidahub

import (
	"bytes"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"
)

func TestBidaHubProdObfEmbeddedAssets(t *testing.T) {
	if !isProdObf {
		t.Fatalf("expected isProdObf == true under -tags prod_obf")
	}
	obfIdentRe := regexp.MustCompile(`i_[0-9a-f]{4}_0x[0-9a-f]+`)

	required := []string{"index.html", "login.html", "portal.html", "app.js", "style.css"}
	for _, name := range required {
		data, err := fs.ReadFile(StaticFS, staticEmbedPrefix+name)
		if err != nil {
			t.Fatalf("read %s: %v", staticEmbedPrefix+name, err)
		}
		if len(data) == 0 {
			t.Fatalf("empty embedded asset %s", name)
		}
		ext := strings.ToLower(path.Ext(name))
		switch ext {
		case ".js":
			if !bytes.HasPrefix(data, []byte("/*!")) {
				t.Errorf("%s missing /*! banner", name)
			}
			if !obfIdentRe.Match(data) {
				t.Errorf("%s missing obfuscated Mức 2 identifiers", name)
			}
		case ".css":
			if !bytes.HasPrefix(data, []byte("/*!")) {
				t.Errorf("%s missing /*! banner", name)
			}
		case ".html":
			if !bytes.Contains(data, []byte("SPDX-License-Identifier: LicenseRef-iNut-JSC-Proprietary")) {
				t.Errorf("%s missing HTML legal comment", name)
			}
			if !bytes.Contains(data, []byte("noindex, nofollow, noarchive, nosnippet, noai, noimageai")) {
				t.Errorf("%s missing meta robots anti-AI tag", name)
			}
			if !obfIdentRe.Match(data) {
				t.Errorf("%s inline <script> not obfuscated with Mức 2 identifiers", name)
			}
		}
	}

	_ = fs.WalkDir(StaticFS, ".", func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(strings.ToLower(p), ".map") {
			t.Errorf("forbidden .map file embedded in bidahub prod_obf: %s", p)
		}
		return nil
	})
}
