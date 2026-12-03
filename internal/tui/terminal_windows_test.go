//go:build windows

package tui

import "testing"

func TestTopologyConsoleGlyphCapabilityRequiresEveryRendererGlyph(t *testing.T) {
	if !topologyConsoleGlyphsSupported([]uint16{1, 2, 3, 4, 5}) {
		t.Fatal("complete topology glyph set was rejected")
	}
	for index := 0; index < 5; index++ {
		glyphs := []uint16{1, 2, 3, 4, 5}
		glyphs[index] = 0xffff
		if topologyConsoleGlyphsSupported(glyphs) {
			t.Errorf("missing renderer glyph %d was accepted", index)
		}
	}
	if topologyConsoleGlyphsSupported([]uint16{1, 2, 3, 4}) {
		t.Fatal("incomplete topology glyph set was accepted")
	}
}
