package label

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

type LabelData struct {
	Cell               string    // Номер ячейки
	Barcode            string    // ШК товара
	ScannedCode        string    // Скан-код
	EncodedScannedCode string    // Скрытый QR код
	ItemTitle          string    // Описание
	AcceptedAt         time.Time // Время приемки
	LabelSize          string    // Размер: "58x40" или "40x30"
}

type LabelDimensions struct {
	WidthDots  int
	HeightDots int
	WidthMm    int
	HeightMm   int
}

func GetDimensions(size string) LabelDimensions {
	switch strings.TrimSpace(strings.ToLower(size)) {
	case "40x30", "40х30":
		return LabelDimensions{
			WidthDots:  320,
			HeightDots: 240,
			WidthMm:    40,
			HeightMm:   30,
		}
	default: // "58x40"
		return LabelDimensions{
			WidthDots:  464,
			HeightDots: 320,
			WidthMm:    58,
			HeightMm:   40,
		}
	}
}

func ExtractItemDescription(infoJSON string) string {
	if infoJSON == "" {
		return ""
	}
	var data struct {
		Brand     string `json:"brand"`
		GoodsName string `json:"goods_name"`
		Color     string `json:"color"`
	}
	if err := json.Unmarshal([]byte(infoJSON), &data); err != nil {
		return ""
	}

	var parts []string
	if data.Brand != "" {
		parts = append(parts, data.Brand)
	}
	if data.GoodsName != "" {
		parts = append(parts, data.GoodsName)
	}
	if data.Color != "" {
		parts = append(parts, "("+data.Color+")")
	}
	return strings.Join(parts, " ")
}

const (
	LabelWidthDots  = 464 // 58 мм * 8 точек/мм (203 DPI)
	LabelHeightDots = 320 // 40 мм * 8 точек/мм (203 DPI)
)

var (
	fontBold *opentype.Font
	fontReg  *opentype.Font
)

func init() {
	loadFonts()
}

// loadFonts безопасно загружает системные шрифты Windows с гарантированным fallback
func loadFonts() {
	winDir := os.Getenv("WINDIR")
	if winDir == "" {
		winDir = os.Getenv("SystemRoot")
	}
	if winDir == "" {
		winDir = `C:\Windows`
	}

	fontsDir := filepath.Join(winDir, "Fonts")

	// Кандидаты для жирного шрифта
	boldCandidates := []string{
		filepath.Join(fontsDir, "arialbd.ttf"),
		filepath.Join(fontsDir, "tahomabd.ttf"),
		filepath.Join(fontsDir, "calibrib.ttf"),
		filepath.Join(fontsDir, "segoeuib.ttf"),
		filepath.Join(fontsDir, "arial.ttf"),
		`C:\Windows\Fonts\arialbd.ttf`,
		`C:\Windows\Fonts\arial.ttf`,
	}

	for _, p := range boldCandidates {
		b, err := os.ReadFile(p)
		if err == nil {
			f, err := opentype.Parse(b)
			if err == nil {
				fontBold = f
				break
			}
		}
	}

	// Кандидаты для обычного шрифта
	regCandidates := []string{
		filepath.Join(fontsDir, "arial.ttf"),
		filepath.Join(fontsDir, "tahoma.ttf"),
		filepath.Join(fontsDir, "calibri.ttf"),
		filepath.Join(fontsDir, "segoeui.ttf"),
		`C:\Windows\Fonts\arial.ttf`,
	}

	for _, p := range regCandidates {
		b, err := os.ReadFile(p)
		if err == nil {
			f, err := opentype.Parse(b)
			if err == nil {
				fontReg = f
				break
			}
		}
	}

	// 100% надежный встроенный fallback (на случай нестандартной сборки Windows)
	if fontBold == nil {
		f, err := opentype.Parse(gobold.TTF)
		if err == nil {
			fontBold = f
			log.Println("[Label] Использован встроенный резервный шрифт GoBold")
		}
	}
	if fontReg == nil {
		f, err := opentype.Parse(goregular.TTF)
		if err == nil {
			fontReg = f
			log.Println("[Label] Использован встроенный резервный шрифт GoRegular")
		}
	}
}

func getFace(f *opentype.Font, size float64) (font.Face, error) {
	if f == nil {
		return nil, fmt.Errorf("font not loaded")
	}
	return opentype.NewFace(f, &opentype.FaceOptions{
		Size:    size,
		DPI:     203,
		Hinting: font.HintingFull,
	})
}

// fitFontFace подбирает максимальный размер шрифта так, чтобы текст гарантированно поместился в maxWidth
func fitFontFace(f *opentype.Font, text string, startSize float64, minSize float64, maxWidth int) font.Face {
	size := startSize
	for size >= minSize {
		face, err := getFace(f, size)
		if err == nil {
			d := &font.Drawer{Face: face}
			adv := d.MeasureString(text).Round()
			if adv <= maxWidth {
				return face
			}
		}
		size -= 2.0
	}
	face, _ := getFace(f, minSize)
	return face
}

// RenderLabel создает этикетку 58х40 мм или 40х30 мм:
// ОГРОМНЫЙ НОМЕР ЯЧЕЙКИ на всю площадь и внизу дата и время (без ШК)
func RenderLabel(data LabelData) (*image.RGBA, error) {
	dims := GetDimensions(data.LabelSize)
	img := image.NewRGBA(image.Rect(0, 0, dims.WidthDots, dims.HeightDots))
	// Белый фон
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)

	black := image.NewUniform(color.Black)

	// Номер ячейки
	cellText := strings.TrimSpace(data.Cell)
	if cellText == "" || cellText == "0" {
		cellText = "БЕЗ МЕСТА"
	}

	runesCount := len([]rune(cellText))
	var cellSize float64
	var cellY int

	timeStr := data.AcceptedAt.Format("02.01.2006   15:04:05")
	if data.AcceptedAt.IsZero() {
		timeStr = time.Now().Format("02.01.2006   15:04:05")
	}

	if dims.WidthMm == 40 && dims.HeightMm == 30 {
		// ==========================================
		// --- КОМПАКТНЫЙ РАЗМЕР: 40х30 мм (320x240) ---
		// ==========================================
		maxCellWidth := dims.WidthDots - 24 // 296 точек (запас по 12 точек с боков)
		if runesCount <= 2 {
			cellSize = 76.0
			cellY = 168
		} else if runesCount <= 3 {
			cellSize = 64.0
			cellY = 164
		} else if runesCount <= 5 {
			cellSize = 50.0
			cellY = 158
		} else if runesCount <= 8 {
			cellSize = 36.0
			cellY = 152
		} else {
			cellSize = 24.0
			cellY = 146
		}

		faceCellNumber := fitFontFace(fontBold, cellText, cellSize, 16.0, maxCellWidth)
		drawTextCenter(img, faceCellNumber, cellText, dims.WidthDots/2, cellY, black)

		// Дата и время аккуратно снизу (40х30)
		faceTime := fitFontFace(fontBold, timeStr, 7.2, 5.5, dims.WidthDots-16)
		drawTextCenter(img, faceTime, timeStr, dims.WidthDots/2, 216, black)

	} else {
		// ==========================================
		// --- СТАНДАРТНЫЙ РАЗМЕР: 58х40 мм (464x320) ---
		// ==========================================
		maxCellWidth := dims.WidthDots - 28 // 436 точек (запас по 14 точек с боков)
		if runesCount <= 2 {
			// 1-2 цифры (например, "82", "5", "16") — размер 105pt
			cellSize = 105.0
			cellY = 222
		} else if runesCount <= 3 {
			// 3 цифры (например, "300", "612") — размер 90pt
			cellSize = 90.0
			cellY = 215
		} else if runesCount <= 5 {
			// 4-5 знаков (например, "14-Б", "А-12") — размер 70pt
			cellSize = 70.0
			cellY = 205
		} else if runesCount <= 8 {
			cellSize = 50.0
			cellY = 195
		} else {
			cellSize = 32.0
			cellY = 185
		}

		faceCellNumber := fitFontFace(fontBold, cellText, cellSize, 18.0, maxCellWidth)
		drawTextCenter(img, faceCellNumber, cellText, dims.WidthDots/2, cellY, black)

		// Дата и время аккуратно снизу (58х40)
		faceTime := fitFontFace(fontBold, timeStr, 9.0, 7.0, dims.WidthDots-20)
		drawTextCenter(img, faceTime, timeStr, dims.WidthDots/2, 285, black)
	}

	return img, nil
}

func ToTSPLBitmap(img image.Image) []byte {
	bounds := img.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()

	widthBytes := (width + 7) / 8
	widthMm := (width + 4) / 8
	heightMm := (height + 4) / 8

	var buf bytes.Buffer
	buf.WriteString(fmt.Sprintf("SIZE %d mm, %d mm\r\n", widthMm, heightMm))
	buf.WriteString("GAP 2 mm, 0 mm\r\n")
	buf.WriteString("DIRECTION 1\r\n")
	buf.WriteString("REFERENCE 0, 0\r\n")
	buf.WriteString("CLS\r\n")
	buf.WriteString(fmt.Sprintf("BITMAP 0, 0, %d, %d, 0, ", widthBytes, height))

	rawBitmap := make([]byte, widthBytes*height)
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			c := img.At(x, y)
			r, g, b, _ := c.RGBA()
			isDark := (r+g+b)/3 < 0x8000
			if !isDark {
				byteIdx := y*widthBytes + (x / 8)
				bitIdx := 7 - (x % 8)
				rawBitmap[byteIdx] |= (1 << bitIdx)
			}
		}
	}

	buf.Write(rawBitmap)
	buf.WriteString("\r\nPRINT 1, 1\r\n")

	return buf.Bytes()
}

func ToPNG(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func drawTextCenter(img *image.RGBA, f font.Face, text string, centerX, y int, col *image.Uniform) {
	if f == nil {
		return
	}
	d := &font.Drawer{Face: f}
	adv := d.MeasureString(text)
	startX := centerX - (adv.Round() / 2)
	d.Dst = img
	d.Src = col
	d.Dot = fixed.Point26_6{X: fixed.I(startX), Y: fixed.I(y)}
	d.DrawString(text)
}
