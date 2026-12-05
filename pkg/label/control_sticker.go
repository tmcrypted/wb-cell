package label

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"strings"

	"github.com/boombuler/barcode"
	"github.com/boombuler/barcode/qr"
)

// RenderControlSticker создает служебную наклейку со сканируемым QR-кодом
// для активации диапазона (например, 600_699) или отмены (25825).
func RenderControlSticker(title, code, subtitle, labelSize string) (*image.RGBA, error) {
	dims := GetDimensions(labelSize)
	img := image.NewRGBA(image.Rect(0, 0, dims.WidthDots, dims.HeightDots))
	// Белый фон
	draw.Draw(img, img.Bounds(), image.White, image.Point{}, draw.Src)

	black := image.NewUniform(color.Black)

	// Генерируем QR-код
	qrCode, err := qr.Encode(code, qr.M, qr.Auto)
	if err != nil {
		return nil, fmt.Errorf("failed to encode QR code: %w", err)
	}

	var qrSize int
	var titleY, qrY, codeY, subY int
	var titlePt, codePt, subPt float64

	if dims.WidthMm == 40 && dims.HeightMm == 30 {
		// 40x30 мм (320x240)
		qrSize = 130
		titleY = 26
		qrY = 38
		codeY = 196
		subY = 224
		titlePt = 11.0
		codePt = 9.5
		subPt = 7.0
	} else {
		// 58x40 мм (464x320)
		qrSize = 180
		titleY = 34
		qrY = 48
		codeY = 258
		subY = 295
		titlePt = 15.0
		codePt = 12.0
		subPt = 9.0
	}

	scaledQR, err := barcode.Scale(qrCode, qrSize, qrSize)
	if err != nil {
		return nil, fmt.Errorf("failed to scale QR code: %w", err)
	}

	// 1. Заголовок вверху
	faceTitle := fitFontFace(fontBold, strings.ToUpper(title), titlePt, 8.0, dims.WidthDots-16)
	drawTextCenter(img, faceTitle, strings.ToUpper(title), dims.WidthDots/2, titleY, black)

	// 2. Отрисовка QR-кода по центру
	qrX := (dims.WidthDots - qrSize) / 2
	qrRect := image.Rect(qrX, qrY, qrX+qrSize, qrY+qrSize)
	draw.Draw(img, qrRect, scaledQR, image.Point{}, draw.Over)

	// 3. Текст кода под QR
	codeText := fmt.Sprintf("КОД: %s", code)
	faceCode := fitFontFace(fontBold, codeText, codePt, 7.0, dims.WidthDots-16)
	drawTextCenter(img, faceCode, codeText, dims.WidthDots/2, codeY, black)

	// 4. Подзаголовок / подсказка внизу
	if subtitle != "" {
		faceSub := fitFontFace(fontReg, subtitle, subPt, 6.0, dims.WidthDots-16)
		drawTextCenter(img, faceSub, subtitle, dims.WidthDots/2, subY, black)
	}

	return img, nil
}
