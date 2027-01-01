package main

import (
	"image"
	"image/color"
	"testing"
)

func TestAdjustLoadAvgForTEE(t *testing.T) {
	if got := adjustLoadAvgForTEE("3.30 3.08 3.03", 3); got != "0.30 0.08 0.03" {
		t.Fatalf("got %q, want 0.30 0.08 0.03", got)
	}
	if got := adjustLoadAvgForTEE("2.80 1.50 0.50", 3); got != "0.00 0.00 0.00" {
		t.Fatalf("expected clamp to zero, got %q", got)
	}
	if got := adjustLoadAvgForTEE("1.10 0.90 0.40", 0); got != "1.10 0.90 0.40" {
		t.Fatalf("expected unchanged when tee=0, got %q", got)
	}
}

func TestDrawTextNonPremultipliedAlphaNoGreenOverflow(t *testing.T) {
	dst := image.NewRGBA(image.Rect(0, 0, 120, 120))
	// Background dark slate (#06090f)
	for y := 0; y < 120; y++ {
		for x := 0; x < 120; x++ {
			dst.SetRGBA(x, y, color.RGBA{6, 9, 15, 255})
		}
	}
	// Passing alpha=100 with G=211, B=238 previously overflowed B in draw.Over, turning cyan green.
	DrawText(dst, 20, 90, ":", 78, false, color.RGBA{34, 211, 238, 100})
	sawCyan := false
	for y := 0; y < 120; y++ {
		for x := 0; x < 120; x++ {
			p := dst.RGBAAt(x, y)
			if p.G > 40 {
				if p.B < p.G {
					t.Fatalf("cyan pixel turned green at (%d,%d): %+v", x, y, p)
				}
				sawCyan = true
			}
		}
	}
	if !sawCyan {
		t.Fatalf("expected rendered colon pixels")
	}
}

func TestPageNavIndexIncludesWifiList(t *testing.T) {
	if got := pageNavIndex(PageWifiList); got != 3 {
		t.Fatalf("pageNavIndex(PageWifiList) = %d, want 3", got)
	}
}

func TestReadLogTailUnknownAndKnownSources(t *testing.T) {
	if lines := ReadLogTail("doesnotexist", 10); len(lines) != 1 || lines[0] != "(unknown log source)" {
		t.Fatalf("unexpected unknown result: %+v", lines)
	}
	// Ensure ui & ota keys are recognized (not treated as unknown).
	for _, k := range []string{"ui", "ota", "thermal"} {
		lines := ReadLogTail(k, 5)
		if len(lines) > 0 && lines[0] == "(unknown log source)" {
			t.Fatalf("source %q should be recognized", k)
		}
	}
}
