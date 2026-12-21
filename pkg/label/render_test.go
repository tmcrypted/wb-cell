package label

import (
	"bytes"
	"testing"
	"time"
)

func TestRenderLabelSizes(t *testing.T) {
	cases := []struct {
		size       string
		wantWidth  int
		wantHeight int
		wantTSPL   string
	}{
		{"58x40", 464, 320, "SIZE 58 mm, 40 mm"},
		{"40x30", 320, 240, "SIZE 40 mm, 30 mm"},
		{"", 464, 320, "SIZE 58 mm, 40 mm"},
	}

	for _, tc := range cases {
		img, err := RenderLabel(LabelData{
			Cell:       "82",
			Barcode:    "2048661157655",
			AcceptedAt: time.Date(2026, 12, 21, 13, 30, 0, 0, time.UTC),
			LabelSize:  tc.size,
		})
		if err != nil {
			t.Fatalf("RenderLabel(%q) failed: %v", tc.size, err)
		}

		if img.Bounds().Dx() != tc.wantWidth || img.Bounds().Dy() != tc.wantHeight {
			t.Fatalf("RenderLabel(%q) got %dx%d, want %dx%d",
				tc.size, img.Bounds().Dx(), img.Bounds().Dy(), tc.wantWidth, tc.wantHeight)
		}

		pngBytes, err := ToPNG(img)
		if err != nil || len(pngBytes) == 0 {
			t.Fatalf("ToPNG(%q) failed: err=%v len=%d", tc.size, err, len(pngBytes))
		}

		tspl := ToTSPLBitmap(img)
		if !bytes.Contains(tspl, []byte(tc.wantTSPL)) {
			t.Fatalf("ToTSPLBitmap(%q) missing %q", tc.size, tc.wantTSPL)
		}
		if !bytes.Contains(tspl, []byte("PRINT 1, 1")) {
			t.Fatalf("ToTSPLBitmap(%q) missing PRINT command", tc.size)
		}
	}
}
