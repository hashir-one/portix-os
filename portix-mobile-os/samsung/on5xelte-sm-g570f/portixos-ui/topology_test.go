package main

import "testing"

func TestDualLaneTopologyGeometryNoOverlap(t *testing.T) {
	const fbW = 720
	const gy = 682
	lay := calcTopologyLayout(fbW, gy)

	// Node wells must stay clear of card margins (x=32..688) and center cloud pill (cx±26).
	if lay.lx-22 < 36 || lay.rx+22 > fbW-36 {
		t.Fatalf("nodes too close to card edges: lx=%d rx=%d", lay.lx, lay.rx)
	}
	leftArcSpan := (lay.cx - 29) - (lay.lx + 22)
	rightArcSpan := (lay.rx - 22) - (lay.cx + 29)
	if leftArcSpan < 160 || rightArcSpan < 160 || leftArcSpan != rightArcSpan {
		t.Fatalf("arcs asymmetric or cramped: left=%d right=%d", leftArcSpan, rightArcSpan)
	}

	// Labels must not overlap horizontally on the legend row.
	wanRight := lay.lx + MeasureText("WAN", 12, true)/2
	j5Left := lay.rx - MeasureText("J5", 12, true)/2
	for _, lbl := range []string{"IPv6 DIRECT  +  CF TUNNEL", "CF TUNNEL ONLY", "TUNNEL DISCONNECTED", "NO INTERNET", "NO WI-FI"} {
		lw := MeasureText(lbl, 11, true)
		if lay.cx-lw/2 <= wanRight+16 || lay.cx+lw/2 >= j5Left-16 {
			t.Fatalf("legend %q overlaps WAN/J5 labels", lbl)
		}
	}

	// Endpoint rows must stay inside the 236px card bottom.
	lastRowY := lay.rowBaseY + 2*lay.rowStep
	if lay.divY <= lay.legendY+4 || lastRowY+18 > gy+236 {
		t.Fatalf("vertical bounds exceeded: divY=%d lastRowY=%d cardBot=%d", lay.divY, lastRowY, gy+236)
	}
}
