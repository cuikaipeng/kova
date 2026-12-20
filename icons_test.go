package main

import (
	"bytes"
	"image/png"
	"testing"

	"kero/internal/proto"
)

func TestProgramIconPi(t *testing.T) {
	if programIcons["pi"] == nil {
		t.Fatal("pi icon is not registered")
	}
	got := programIcon(&proto.Pane{Agent: "pi", Process: "pi", Runtime: "node"})
	if got != programIcons["pi"] {
		t.Fatalf("got %p, want pi icon %p (node=%p)", got, programIcons["pi"], programIcons["node"])
	}
}

func TestAdaptiveAppAndTrayIcons(t *testing.T) {
	lightBytes := appIconPNG(false)
	darkBytes := appIconPNG(true)
	if bytes.Equal(lightBytes, darkBytes) {
		t.Fatal("light and dark app icons should differ")
	}
	lightImg, err := png.Decode(bytes.NewReader(lightBytes))
	if err != nil {
		t.Fatalf("decode light app icon: %v", err)
	}
	darkImg, err := png.Decode(bytes.NewReader(darkBytes))
	if err != nil {
		t.Fatalf("decode dark app icon: %v", err)
	}
	if lightImg.Bounds().Dx() != 1024 || lightImg.Bounds().Dy() != 1024 {
		t.Fatalf("light app icon bounds = %v, want 1024x1024", lightImg.Bounds())
	}
	if darkImg.Bounds().Dx() != 1024 || darkImg.Bounds().Dy() != 1024 {
		t.Fatalf("dark app icon bounds = %v, want 1024x1024", darkImg.Bounds())
	}
	// Sample upper-right squircle background (750, 200): light icon should be bright, dark icon dark.
	lr, lg, lb, _ := lightImg.At(750, 200).RGBA()
	dr, dg, db, _ := darkImg.At(750, 200).RGBA()
	if (lr+lg+lb)/3 <= (dr+dg+db)/3 {
		t.Fatalf("expected light icon bg brighter than dark icon bg: light=(%d,%d,%d) dark=(%d,%d,%d)", lr>>8, lg>>8, lb>>8, dr>>8, dg>>8, db>>8)
	}

	// macOS menu bar always uses the template image.
	for _, dark := range []bool{false, true} {
		b, tmpl := trayIconFor("darwin", dark)
		if !tmpl || !bytes.Equal(b, trayTemplate) {
			t.Fatalf("darwin trayIconFor(dark=%v) = template:%v, want trayTemplate", dark, tmpl)
		}
	}
	// Windows and Linux swap 64x64 light/dark color icons.
	for _, goos := range []string{"windows", "linux"} {
		lb, lt := trayIconFor(goos, false)
		db, dt := trayIconFor(goos, true)
		if lt || dt || bytes.Equal(lb, db) {
			t.Fatalf("%s tray icons should be distinct non-template PNGs", goos)
		}
		for name, raw := range map[string][]byte{"light": lb, "dark": db} {
			im, err := png.Decode(bytes.NewReader(raw))
			if err != nil {
				t.Fatalf("decode %s %s tray icon: %v", goos, name, err)
			}
			if im.Bounds().Dx() != 64 || im.Bounds().Dy() != 64 {
				t.Fatalf("%s %s tray icon bounds = %v, want 64x64", goos, name, im.Bounds())
			}
		}
	}
}
