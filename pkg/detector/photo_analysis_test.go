package detector

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"testing"
)

func encodeTestPNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("png.Encode failed: %v", err)
	}
	return buf.Bytes()
}

func TestAnalyzeProfilePhoto_QRFinder(t *testing.T) {
	// Draw a 64x64 image containing a 21x21 QR-style 1:1:3:1:1 finder pattern (module=3px).
	img := image.NewRGBA(image.Rect(0, 0, 64, 64))
	for y := 0; y < 64; y++ {
		for x := 0; x < 64; x++ {
			img.Set(x, y, color.White)
		}
	}
	drawFinder := func(ox, oy, mod int) {
		for my := 0; my < 7; my++ {
			for mx := 0; mx < 7; mx++ {
				dark := my == 0 || my == 6 || mx == 0 || mx == 6 ||
					(my >= 2 && my <= 4 && mx >= 2 && mx <= 4)
				c := color.White
				if dark {
					c = color.Black
				}
				for dy := 0; dy < mod; dy++ {
					for dx := 0; dx < mod; dx++ {
						img.Set(ox+mx*mod+dx, oy+my*mod+dy, c)
					}
				}
			}
		}
	}
	drawFinder(6, 6, 3)
	drawFinder(36, 6, 3)

	res := AnalyzeProfilePhoto(encodeTestPNG(t, img))
	if !res.Analyzed {
		t.Fatalf("expected photo to be analyzed")
	}
	if !res.HasQRPattern {
		t.Errorf("expected HasQRPattern=true for QR finder pattern image, got %+v", res)
	}
}

func TestAnalyzeProfilePhoto_TextBandsVsNatural(t *testing.T) {
	// Text-band banner: alternating rows of dense vertical strokes and blank gaps
	banner := image.NewRGBA(image.Rect(0, 0, 128, 128))
	for y := 0; y < 128; y++ {
		isTextRow := (y/8)%2 == 1
		for x := 0; x < 128; x++ {
			if isTextRow && x >= 16 && x < 112 && (x%4 < 2) {
				banner.Set(x, y, color.Black)
			} else {
				banner.Set(x, y, color.White)
			}
		}
	}
	bRes := AnalyzeProfilePhoto(encodeTestPNG(t, banner))
	if !bRes.HasTextBands {
		t.Errorf("expected HasTextBands=true for alternating text-band banner, got %+v", bRes)
	}
	if bRes.Top3ColorRatio < 0.90 || bRes.GrayscaleRatio < 0.90 || bRes.AxisAlignedEdgeRatio < 0.50 {
		t.Errorf("expected banner top3/grayscale/axis-aligned ratios to be high, got top3=%.2f gray=%.2f axis=%.2f",
			bRes.Top3ColorRatio, bRes.GrayscaleRatio, bRes.AxisAlignedEdgeRatio)
	}

	// Smooth natural gradient: should NOT trigger QR or text bands
	grad := image.NewRGBA(image.Rect(0, 0, 192, 192))
	for y := 0; y < 192; y++ {
		for x := 0; x < 192; x++ {
			grad.Set(x, y, color.RGBA{R: uint8((x * 255) / 192), G: uint8((y * 255) / 192), B: 128, A: 255})
		}
	}
	gRes := AnalyzeProfilePhoto(encodeTestPNG(t, grad))
	if gRes.HasQRPattern || gRes.HasTextBands {
		t.Errorf("expected smooth gradient not to trigger QR or TextBands, got %+v", gRes)
	}
}
