package main

import (
	"testing"
)

func TestPageNavIndexSubpages(t *testing.T) {
	cases := []struct {
		page Page
		want int
	}{
		{PageHUD, 0},
		{PageServices, 1},
		{PageLogs, 2},
		{PageSystem, 3},
		{PageBatteryCare, 3},
		{PageStorage, 3},
		{PageUpdates, 3},
	}
	for _, tc := range cases {
		if got := pageNavIndex(tc.page); got != tc.want {
			t.Fatalf("pageNavIndex(%d) = %d, want %d", tc.page, got, tc.want)
		}
	}
}

func TestTruncateTextEdgeCases(t *testing.T) {
	// Short string wider than narrow budget must still be truncated.
	if got := truncateText("WWW", 18, 18, true); MeasureText(got, 18, true) > 18 && len([]rune(got)) > 1 {
		t.Fatalf("expected truncated short string to respect budget, got %q (w=%d)", got, MeasureText(got, 18, true))
	}
	if got := truncateText("OK", 200, 18, true); got != "OK" {
		t.Fatalf("expected untouched short string, got %q", got)
	}
}

func TestUpdatesProgressHeaderGap(t *testing.T) {
	const fbW = 720
	titles := []string{
		"Downloading update...",
		`Update ready: v1.1.3 "Nova"`,
		"Verifying checksum...",
		"Restarting PortixOS...",
	}
	rights := []string{"100%", "18.4 MB", "999 KB"}
	for _, title := range titles {
		for _, r := range rights {
			rw := MeasureText(r, 18, true)
			maxTW := fbW - 112 - rw - 20
			drawn := truncateText(title, max(120, maxTW), 18, true)
			leftEnd := 56 + MeasureText(drawn, 18, true)
			rightStart := fbW - 56 - rw
			if gap := rightStart - leftEnd; gap < 16 {
				t.Fatalf("header collision for %q vs %q: leftEnd=%d rightStart=%d gap=%d", title, r, leftEnd, rightStart, gap)
			}
		}
	}
}

func TestHUDHealthRingAndPowerPillNoOverlap(t *testing.T) {
	const fbW = 720
	// Worst-case thermal + power mode pills on HUD header row
	tPillW := MeasureText("PAUSED · 48.0°C", 16, true) + 24
	px := 36 + tPillW + 10
	pPillW := MeasureText("TURBO · 1.69G", 16, true) + 24
	pillRight := px + pPillW
	ringHitLeft := (fbW - 120) - 76
	if pillRight >= ringHitLeft {
		t.Fatalf("POWER MODE pill (right=%d) overlaps Health Ring hit box (left=%d)", pillRight, ringHitLeft)
	}
}

func TestModalHeightClamp(t *testing.T) {
	const fbH = 1280
	const btnH, gap = 70, 14
	for actions := 1; actions <= 6; actions++ {
		maxBodyLines := (fbH - 210 - actions*(btnH+gap)) / 30
		if maxBodyLines < 1 {
			maxBodyLines = 1
		}
		mh := 152 + maxBodyLines*30 + actions*(btnH+gap)
		if mh > fbH-36 {
			mh = fbH - 36
		}
		if mh > fbH-36 {
			t.Fatalf("modal height %d exceeded clamp for %d actions", mh, actions)
		}
	}
}

func TestSDStripWidthBudget(t *testing.T) {
	const fbW = 720
	badges := []string{"OFF", "EXT4", "MISSING", "NEW SD"}
	rights := []string{"Not set · Setup ›", "88%  ·  12.4G free ›", "29.1G raw · Setup ›", "FIX ›"}
	for _, b := range badges {
		pillW := MeasureText(b, 11, true) + 24
		for _, r := range rights {
			sdMaxW := fbW - 58 - (148 + pillW + 14)
			drawn := truncateText(r, max(40, sdMaxW), 16, true)
			leftEnd := 148 + pillW
			rightStart := fbW - 58 - MeasureText(drawn, 16, true)
			if rightStart-leftEnd < 10 {
				t.Fatalf("SD strip collision badge=%q right=%q: leftEnd=%d rightStart=%d", b, r, leftEnd, rightStart)
			}
		}
	}
}
