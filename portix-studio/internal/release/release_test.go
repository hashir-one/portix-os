package release

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func TestGlobAndPrefixedTagSelection(t *testing.T) {
	rels := []ReleaseInfo{
		{
			TagName: "pc-x86_64-v0.1.0",
			Assets: []ReleaseAsset{
				{Name: "portix-os-pc-x86_64-0.1.0.iso"},
				{Name: "portix-os-pc-x86_64-portable-0.1.0.img.xz"},
			},
		},
		{
			TagName: "v1.0.3",
			Assets: []ReleaseAsset{
				{Name: "portix-os-v1.0.3-on5xelte-twrp.zip"},
				{Name: "SHA256SUMS.txt"},
			},
		},
	}
	mob := SelectLatestForProfile(rels, []string{"mobile-on5xelte-v", "v"}, "*on5xelte*-twrp.zip", "")
	if mob == nil || mob.MatchedAsset == nil || mob.TagName != "v1.0.3" {
		t.Fatalf("expected legacy v1.0.3 mobile match, got %+v", mob)
	}
	pc := SelectLatestForProfile(rels, []string{"pc-x86_64-v"}, "*pc-x86_64*.iso", "*pc-x86_64*portable*.img*")
	if pc == nil || pc.MatchedAsset == nil || pc.PortableAsset == nil {
		t.Fatalf("expected both installer & portable assets, got %+v", pc)
	}
	multi := FilterForProfile(append([]ReleaseInfo{
		{
			TagName: "pc-x86_64-v0.2.0",
			Assets: []ReleaseAsset{
				{Name: "portix-os-pc-x86_64-0.2.0.iso"},
				{Name: "portix-os-pc-x86_64-portable-0.2.0.img.xz"},
			},
		},
	}, rels...), []string{"pc-x86_64-v"}, "*pc-x86_64*.iso", "*pc-x86_64*portable*.img*")
	if len(multi) != 2 || multi[0].TagName != "pc-x86_64-v0.2.0" || multi[1].TagName != "pc-x86_64-v0.1.0" {
		t.Fatalf("expected 2 PC releases ordered newest first, got %+v", multi)
	}
}

func TestDownloadAndVerifyOverwritesExisting(t *testing.T) {
	p1 := []byte("old-payload")
	p2 := []byte("new-payload-verified")
	s2 := sha256.Sum256(p2)
	h2 := hex.EncodeToString(s2[:])
	cur := p1
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(cur)
	}))
	defer srv.Close()
	dst := filepath.Join(t.TempDir(), "asset.iso")
	if _, err := DownloadAndVerify(srv.URL, "", dst, "", nil); err != nil {
		t.Fatalf("first download failed: %v", err)
	}
	cur = p2
	if got, err := DownloadAndVerify(srv.URL, "", dst, h2, nil); err != nil || got != h2 {
		t.Fatalf("overwrite download failed: got=%s err=%v", got, err)
	}
}

func TestDownloadAndVerifyRejectsTamper(t *testing.T) {
	payload := []byte("portix-studio-test-payload")
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dst := filepath.Join(t.TempDir(), "file.bin")
	if got, err := DownloadAndVerify(srv.URL, "", dst, hexSum, nil); err != nil || got != hexSum {
		t.Fatalf("expected clean download: got=%s err=%v", got, err)
	}
	badDst := filepath.Join(t.TempDir(), "bad.bin")
	if _, err := DownloadAndVerify(srv.URL, "", badDst, "0000000000000000000000000000000000000000000000000000000000000000", nil); err == nil {
		t.Fatal("expected tamper error")
	}
}

func TestParseSHA256Sums(t *testing.T) {
	in := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa  foo.zip\n" +
		"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb *dir/bar.img\n" +
		"# comment\nbad line\n"
	m := ParseSHA256Sums(in)
	if len(m) != 2 || m["foo.zip"] == "" || m["bar.img"] == "" {
		t.Fatalf("unexpected parse map: %+v", m)
	}
}
