package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestParseADBDevices(t *testing.T) {
	out := `List of devices attached
* daemon not running; starting now at tcp:5037
4200ab1234	recovery product:on5xeltedd model:SM_G570F device:on5xelte transport_id:1
9999cd5678	unauthorized transport_id:2
`
	devs := ParseADBDevices(out)
	if len(devs) != 2 {
		t.Fatalf("expected 2 devices, got %d: %+v", len(devs), devs)
	}
	if devs[0].Serial != "4200ab1234" || devs[0].State != "recovery" || devs[0].Device != "on5xelte" {
		t.Fatalf("unexpected dev[0]: %+v", devs[0])
	}
	if devs[1].State != "unauthorized" {
		t.Fatalf("unexpected dev[1]: %+v", devs[1])
	}
}

func TestIsSupportedSMG570F(t *testing.T) {
	if !IsSupportedSMG570F("on5xelte", "SM-G570F", "G570FXXU3CUA1") {
		t.Fatal("expected SM-G570F accepted")
	}
	if !IsSupportedSMG570F("", "SM_G570F", "") {
		t.Fatal("expected SM_G570F accepted")
	}
	bad := [][3]string{
		{"", "", ""},
		{"grandpplte", "SM-G532F", "G532F"},
		{"sailfish", "Pixel", "8996"},
		{"j5lte", "SM-J500F", "J500F"},
	}
	for _, c := range bad {
		if IsSupportedSMG570F(c[0], c[1], c[2]) {
			t.Fatalf("expected rejected: %+v", c)
		}
	}
}

func TestParseSHA256SumsAndSelectAsset(t *testing.T) {
	sum := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	parsed := ParseSHA256Sums(sum + "  portix-os-v1.0.3-on5xelte-twrp.zip\n# comment\nbad line\n")
	if parsed["portix-os-v1.0.3-on5xelte-twrp.zip"] != sum {
		t.Fatalf("unexpected parsed map: %+v", parsed)
	}
	assets := []ReleaseAsset{
		{Name: "SHA256SUMS.txt"},
		{Name: "portix-os-boot-oc1690.img"},
		{Name: "portix-os-v1.0.3-on5xelte-twrp.zip"},
	}
	got := SelectTWRPAsset(assets)
	if got == nil || got.Name != "portix-os-v1.0.3-on5xelte-twrp.zip" {
		t.Fatalf("unexpected selected asset: %+v", got)
	}
}

func TestDownloadAndVerify(t *testing.T) {
	payload := []byte("portixos-release-bytes")
	h := sha256.Sum256(payload)
	goodSum := hex.EncodeToString(h[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(payload)
	}))
	defer srv.Close()

	dir := t.TempDir()
	dest := filepath.Join(dir, "ok.zip")
	if _, err := DownloadAndVerify(srv.URL, dest, goodSum, nil); err != nil {
		t.Fatalf("expected valid download, got %v", err)
	}
	if _, ok, err := VerifyFileSHA256(dest, goodSum); err != nil || !ok {
		t.Fatalf("VerifyFileSHA256 failed: ok=%v err=%v", ok, err)
	}

	badDest := filepath.Join(dir, "bad.zip")
	if _, err := DownloadAndVerify(srv.URL, badDest, "0000000000000000000000000000000000000000000000000000000000000000", nil); err == nil {
		t.Fatal("expected SHA-256 mismatch error")
	}
	if _, err := os.Stat(badDest); !os.IsNotExist(err) {
		t.Fatal("tampered download must not be committed to destination")
	}
}

func TestExtractZipSafeRejectsZipSlip(t *testing.T) {
	dir := t.TempDir()
	zp := filepath.Join(dir, "evil.zip")
	f, err := os.Create(zp)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("../escape.txt")
	_, _ = w.Write([]byte("nope"))
	_ = zw.Close()
	_ = f.Close()

	if err := extractZipSafe(zp, filepath.Join(dir, "out")); err == nil {
		t.Fatal("expected zip-slip path rejected")
	}
}
