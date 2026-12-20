package allocation

import (
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"
	"wb_stickers/pkg/config"
	"wb_stickers/pkg/label"

	_ "modernc.org/sqlite"
)

var (
	ErrNotInManifest               = errors.New("товар отсутствует в поставке (манифесте) вашего ПВЗ")
	ErrItemAlreadyIssuedOrReturned = errors.New("товар уже выдан клиенту или отправлен на возврат")
	ErrRangeFull                   = errors.New("все ячейки в этом диапазоне заняты")
)

type AllocationResult struct {
	ItemUID      string
	BuyerID      int64
	BuyerSID     string
	TargetCell   int
	Reaccepted   bool
	SearchBase64 string
	Barcode      string
	ItemTitle    string
}

type Allocator struct {
	dbPath              string
	mu                  sync.Mutex
	buyerRecentCells    map[int64]int
	buyerRecentCellsSID map[string]int
	recentExpiry        map[int64]time.Time
	recentExpirySID     map[string]time.Time
	allocatedCells      map[int]time.Time
}

func NewAllocator(dbPath string) *Allocator {
	return &Allocator{
		dbPath:              dbPath,
		buyerRecentCells:    make(map[int64]int),
		buyerRecentCellsSID: make(map[string]int),
		recentExpiry:        make(map[int64]time.Time),
		recentExpirySID:     make(map[string]time.Time),
		allocatedCells:      make(map[int]time.Time),
	}
}

func (a *Allocator) SetDBPath(path string) {
	if path == "" {
		return
	}
	a.mu.Lock()
	a.dbPath = path
	a.mu.Unlock()
}

// DecodeFlowerQR декодирует WB QR-код цветка (например, *CdC8qaon, *DK+a7pNF или *DZ67New3) в 11-значный shk_code
func DecodeFlowerQR(code string) (int64, string, bool) {
	s := strings.TrimSpace(code)
	if strings.HasPrefix(s, "*") {
		s = s[1:]
	} else if len(s) == 9 && s[0] == '8' {
		s = s[1:]
	}
	if len(s) < 7 {
		return 0, "", false
	}
	b64 := s
	if len(b64) > 8 {
		b64 = b64[:8]
	}
	if len(b64) == 7 {
		b64 += "="
	}

	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		raw, err = base64.RawStdEncoding.DecodeString(b64)
	}
	if err != nil {
		raw, err = base64.URLEncoding.DecodeString(b64)
	}
	if err != nil {
		raw, err = base64.RawURLEncoding.DecodeString(b64)
	}
	if err != nil || len(raw) < 5 {
		return 0, "", false
	}

	var val int64
	for i := 0; i < 5; i++ {
		val = (val << 8) | int64(raw[i])
	}
	if val > 0 {
		return val, "*" + strings.TrimRight(b64, "="), true
	}
	return 0, "", false
}

// findInGoodsInPickPointByFlowerPrefix ищет товар на складе ПВЗ по QR цветка нечувствительно к регистру
func findInGoodsInPickPointByFlowerPrefix(db *sql.DB, target string) (itemUID string, buyerID int64, buyerSID string, currentCell int, status, info, barcode string, flowerCode string, found bool) {
	clean := strings.ToUpper(strings.TrimPrefix(strings.TrimPrefix(target, "*"), "8"))
	if len(clean) > 7 {
		clean = clean[:7]
	}
	if len(clean) < 5 {
		return "", 0, "", 0, "", "", "", "", false
	}

	rows, err := db.Query(`SELECT item_uid, COALESCE(buyer_id, 0), COALESCE(buyer_sid, ''), COALESCE(cell, 0), COALESCE(status, ''), COALESCE(info, ''), COALESCE(barcode, ''), COALESCE(shk_code, 0), COALESCE(sticker_code, 0), COALESCE(scanned_code, ''), COALESCE(encoded_scanned_code, '') FROM goods_in_pick_point ORDER BY rowid DESC LIMIT 1000`)
	if err != nil {
		return "", 0, "", 0, "", "", "", "", false
	}
	defer rows.Close()

	for rows.Next() {
		var uid, bsid, st, inf, bc, scCode, encScanned string
		var bid, cell, shk, sticker int64
		if err := rows.Scan(&uid, &bid, &bsid, &cell, &st, &inf, &bc, &shk, &sticker, &scCode, &encScanned); err == nil {
			if encScanned != "" {
				cleanEnc := strings.ToUpper(strings.TrimPrefix(encScanned, "*"))
				if len(cleanEnc) >= len(clean) && cleanEnc[:len(clean)] == clean {
					return uid, bid, bsid, int(cell), st, inf, bc, encScanned, true
				}
			}

			candidates := []int64{}
			if shk > 0 {
				candidates = append(candidates, shk)
			}
			if sticker > 0 && sticker != shk {
				candidates = append(candidates, sticker)
			}
			if scNum, err := strconv.ParseInt(scCode, 10, 64); err == nil && scNum > 0 && scNum != shk && scNum != sticker {
				candidates = append(candidates, scNum)
			}

			for _, num := range candidates {
				var b [5]byte
				b[0] = byte(num >> 32)
				b[1] = byte(num >> 24)
				b[2] = byte(num >> 16)
				b[3] = byte(num >> 8)
				b[4] = byte(num)
				enc := base64.StdEncoding.EncodeToString(b[:])
				if len(enc) >= len(clean) && strings.EqualFold(enc[:len(clean)], clean) {
					fl := encScanned
					if fl == "" {
						fl = "*" + strings.TrimRight(enc, "=")
					}
					return uid, bid, bsid, int(cell), st, inf, bc, fl, true
				}
			}
		}
	}
	return "", 0, "", 0, "", "", "", "", false
}

// findInGoodsOnWayByFlowerPrefix осуществляет нечувствительный к регистру поиск по QR цветка в манифесте
func findInGoodsOnWayByFlowerPrefix(db *sql.DB, target string) (itemUID string, buyerID int64, buyerSID, info, barcode string, flowerCode string, found bool) {
	clean := strings.ToUpper(strings.TrimPrefix(strings.TrimPrefix(target, "*"), "8"))
	if len(clean) > 7 {
		clean = clean[:7]
	}
	if len(clean) < 5 {
		return "", 0, "", "", "", "", false
	}

	rows, err := db.Query(`SELECT item_uid, COALESCE(buyer_id, 0), COALESCE(buyer_sid, ''), COALESCE(info, ''), COALESCE(barcode, ''), COALESCE(shk_code, 0), COALESCE(sticker_code, 0) FROM goods_on_way ORDER BY rowid DESC LIMIT 1000`)
	if err != nil {
		return "", 0, "", "", "", "", false
	}
	defer rows.Close()

	for rows.Next() {
		var uid, bsid, inf, bc string
		var bid, shk, sticker int64
		if err := rows.Scan(&uid, &bid, &bsid, &inf, &bc, &shk, &sticker); err == nil {
			candidates := []int64{}
			if shk > 0 {
				candidates = append(candidates, shk)
			}
			if sticker > 0 && sticker != shk {
				candidates = append(candidates, sticker)
			}

			for _, num := range candidates {
				var b [5]byte
				b[0] = byte(num >> 32)
				b[1] = byte(num >> 24)
				b[2] = byte(num >> 16)
				b[3] = byte(num >> 8)
				b[4] = byte(num)
				enc := base64.StdEncoding.EncodeToString(b[:])
				if len(enc) >= len(clean) && strings.EqualFold(enc[:len(clean)], clean) {
					return uid, bid, bsid, inf, bc, "*" + strings.TrimRight(enc, "="), true
				}
			}
		}
	}
	return "", 0, "", "", "", "", false
}

func (a *Allocator) getRecentCellForBuyer(buyerID int64, buyerSID string, minCell, maxCell int) int {
	if buyerID > 0 {
		if c, ok := a.buyerRecentCells[buyerID]; ok && c >= minCell && c <= maxCell {
			return c
		}
	}
	if buyerSID != "" {
		if c, ok := a.buyerRecentCellsSID[buyerSID]; ok && c >= minCell && c <= maxCell {
			return c
		}
	}
	return 0
}

func findExistingCellForBuyer(db *sql.DB, buyerID int64, buyerSID string, minCell, maxCell int) int {
	var query string
	var args []interface{}

	if buyerID > 0 && buyerSID != "" {
		query = `SELECT cell FROM goods_in_pick_point 
			WHERE (buyer_id = ? OR buyer_sid = ?) 
			  AND cell BETWEEN ? AND ? 
			  AND status NOT IN ('delivered', 'issued', 'returned', 'utilization')
			ORDER BY rowid DESC LIMIT 1`
		args = []interface{}{buyerID, buyerSID, minCell, maxCell}
	} else if buyerID > 0 {
		query = `SELECT cell FROM goods_in_pick_point 
			WHERE buyer_id = ? 
			  AND cell BETWEEN ? AND ? 
			  AND status NOT IN ('delivered', 'issued', 'returned', 'utilization')
			ORDER BY rowid DESC LIMIT 1`
		args = []interface{}{buyerID, minCell, maxCell}
	} else if buyerSID != "" {
		query = `SELECT cell FROM goods_in_pick_point 
			WHERE buyer_sid = ? 
			  AND cell BETWEEN ? AND ? 
			  AND status NOT IN ('delivered', 'issued', 'returned', 'utilization')
			ORDER BY rowid DESC LIMIT 1`
		args = []interface{}{buyerSID, minCell, maxCell}
	}

	if query == "" {
		return 0
	}

	var cell int
	if err := db.QueryRow(query, args...).Scan(&cell); err == nil && cell >= minCell && cell <= maxCell {
		return cell
	}
	return 0
}

// FindOrAllocateCell находит товар в БД, проверяет безопасность и вычисляет целевую ячейку
func (a *Allocator) FindOrAllocateCell(scannedCode string, rng config.CellRange) (*AllocationResult, error) {
	code := strings.TrimSpace(scannedCode)
	if code == "" {
		return nil, fmt.Errorf("пустой штрихкод")
	}

	db, err := sql.Open("sqlite", a.dbPath)
	if err != nil {
		return nil, fmt.Errorf("ошибка открытия базы данных: %w", err)
	}
	defer db.Close()

	cleanCode := code
	if len(cleanCode) == 9 && cleanCode[0] == '8' {
		cleanCode = "*" + cleanCode[1:]
	}

	shkFromFlower, flowerCode, isFlower := DecodeFlowerQR(cleanCode)
	shkStr := ""
	if isFlower {
		shkStr = fmt.Sprintf("%d", shkFromFlower)
	} else if _, err := strconv.ParseInt(cleanCode, 10, 64); err == nil {
		shkStr = cleanCode
	}

	subCode := ""
	if len(cleanCode) > 2 {
		subCode = cleanCode[1:]
	}

	var itemUID, buyerSID, info, barcode, scanned, encScanned, status string
	var buyerID int64
	var currentCell int
	var isReaccept bool

	// 1. Сначала проверяем, не принят ли уже этот товар (goods_in_pick_point)
	queryGIPP := `
		SELECT 
			g.item_uid,
			COALESCE(g.buyer_id, 0),
			COALESCE(g.buyer_sid, ''),
			COALESCE(g.cell, 0),
			COALESCE(g.status, ''),
			COALESCE(g.info, ''),
			COALESCE(g.barcode, ''),
			COALESCE(g.scanned_code, ''),
			COALESCE(g.encoded_scanned_code, '')
		FROM goods_in_pick_point g
		WHERE (g.scanned_code = ? AND g.scanned_code != '') 
		   OR (? != '' AND g.scanned_code = ?)
		   OR (g.barcode = ? AND g.barcode != '') 
		   OR (? != '' AND g.barcode = ?)
		   OR (g.shk_code > 0 AND CAST(g.shk_code AS TEXT) = ?)
		   OR (g.shk_code > 0 AND ? != '' AND CAST(g.shk_code AS TEXT) = ?)
		   OR (g.sticker_code > 0 AND CAST(g.sticker_code AS TEXT) = ?)
		   OR (g.sticker_code > 0 AND ? != '' AND CAST(g.sticker_code AS TEXT) = ?)
		   OR (g.encoded_scanned_code = ? AND g.encoded_scanned_code != '') 
		   OR (length(?) > 3 AND UPPER(g.encoded_scanned_code) LIKE '%' || UPPER(?) || '%')
		   OR (g.item_uid = ? AND g.item_uid != '')
		ORDER BY g.rowid DESC
		LIMIT 1;
	`
	err = db.QueryRow(queryGIPP,
		cleanCode,
		shkStr, shkStr,
		cleanCode,
		shkStr, shkStr,
		cleanCode,
		shkStr, shkStr,
		cleanCode,
		shkStr, shkStr,
		cleanCode,
		subCode, subCode,
		cleanCode,
	).Scan(
		&itemUID, &buyerID, &buyerSID, &currentCell, &status, &info, &barcode, &scanned, &encScanned,
	)

	// Попытка 1.1: нечувствительный к регистру поиск по принятым товарам в goods_in_pick_point
	if err != nil || itemUID == "" {
		if uid, bid, bsid, cCell, st, inf, bc, flCode, ok := findInGoodsInPickPointByFlowerPrefix(db, cleanCode); ok {
			itemUID = uid
			buyerID = bid
			buyerSID = bsid
			currentCell = cCell
			status = st
			info = inf
			barcode = bc
			if flowerCode == "" {
				flowerCode = flCode
			}
			err = nil
		}
	}

	if err == nil && itemUID != "" {
		// Товар уже числится на складе
		normStatus := strings.ToLower(status)
		if normStatus == "issued" || normStatus == "delivered" || normStatus == "returned" || normStatus == "utilization" {
			return nil, ErrItemAlreadyIssuedOrReturned
		}
		isReaccept = true
	} else {
		// 2. Если товара нет на складе, проверяем манифест ожидаемых поставок (goods_on_way)
		queryGOW := `
			SELECT 
				g.item_uid,
				COALESCE(g.buyer_id, 0),
				COALESCE(g.buyer_sid, ''),
				COALESCE(g.info, ''),
				COALESCE(g.barcode, '')
			FROM goods_on_way g
			WHERE (g.barcode = ? AND g.barcode != '') 
			   OR (? != '' AND g.barcode = ?)
			   OR (g.shk_code > 0 AND CAST(g.shk_code AS TEXT) = ?) 
			   OR (g.shk_code > 0 AND ? != '' AND CAST(g.shk_code AS TEXT) = ?)
			   OR (g.sticker_code > 0 AND CAST(g.sticker_code AS TEXT) = ?)
			   OR (g.sticker_code > 0 AND ? != '' AND CAST(g.sticker_code AS TEXT) = ?)
			   OR (g.item_uid = ? AND g.item_uid != '')
			ORDER BY g.rowid DESC
			LIMIT 1;
		`
		err = db.QueryRow(queryGOW,
			cleanCode,
			shkStr, shkStr,
			cleanCode,
			shkStr, shkStr,
			cleanCode,
			shkStr, shkStr,
			cleanCode,
		).Scan(
			&itemUID, &buyerID, &buyerSID, &info, &barcode,
		)
		if err != nil || itemUID == "" {
			// Попытка 2.1: нечувствительный к регистру поиск по манифесту
			if uid, bid, bsid, inf, bc, flCode, ok := findInGoodsOnWayByFlowerPrefix(db, cleanCode); ok {
				itemUID = uid
				buyerID = bid
				buyerSID = bsid
				info = inf
				barcode = bc
				if flowerCode == "" {
					flowerCode = flCode
				}
			} else {
				// Внимание: товара нет ни на складе, ни в ожидаемой поставке этого ПВЗ!
				return nil, ErrNotInManifest
			}
		}
		isReaccept = false
	}

	// 3. Вычисление ячейки (группировка по клиенту или первая свободная)
	a.mu.Lock()
	defer a.mu.Unlock()

	a.cleanupExpired()

	var targetCell int

	// Если товар уже был принят ранее, сервер WB сохраняет его текущую ячейку
	if isReaccept && currentCell > 0 {
		targetCell = currentCell
	} else {
		// 3.1. Для нового товара: проверяем недавнюю ячейку покупателя в памяти
		targetCell = a.getRecentCellForBuyer(buyerID, buyerSID, rng.MinCell, rng.MaxCell)

		// 3.2. Если в памяти нет, проверяем в базе goods_in_pick_point
		if targetCell == 0 {
			targetCell = findExistingCellForBuyer(db, buyerID, buyerSID, rng.MinCell, rng.MaxCell)
		}

		// 3.3. Если ячейки у клиента нет — ищем минимальную свободную ячейку в диапазоне [MinCell..MaxCell]
		if targetCell == 0 {
			// Собираем все занятые ячейки в диапазоне из базы
			occupied := make(map[int]bool)
			rows, err := db.Query(`
				SELECT DISTINCT cell FROM goods_in_pick_point 
				WHERE cell >= ? AND cell <= ? AND status NOT IN ('delivered', 'issued', 'returned')
			`, rng.MinCell, rng.MaxCell)
			if err == nil {
				for rows.Next() {
					var c int
					if rows.Scan(&c) == nil && c > 0 {
						occupied[c] = true
					}
				}
				rows.Close()
			}

			// Добавляем недавно занятые в оперативной памяти
			for c := range a.allocatedCells {
				occupied[c] = true
			}

			// Ищем первое свободное число от MinCell до MaxCell
			for c := rng.MinCell; c <= rng.MaxCell; c++ {
				if !occupied[c] {
					targetCell = c
					break
				}
			}
		}
	}

	// 3.4. Если свободная ячейка так и не найдена — диапазон переполнен!
	if targetCell == 0 {
		return nil, ErrRangeFull
	}

	// Запоминаем ячейку за покупателем и помечаем как занятую
	now := time.Now()
	if buyerID > 0 {
		a.buyerRecentCells[buyerID] = targetCell
		a.recentExpiry[buyerID] = now.Add(2 * time.Hour)
	}
	a.allocatedCells[targetCell] = now.Add(2 * time.Hour)

	// Формируем search_base64 для запроса в WB
	searchStr := cleanCode
	if encScanned != "" {
		searchStr = encScanned
	} else if flowerCode != "" {
		searchStr = flowerCode
	}
	searchB64 := base64.StdEncoding.EncodeToString([]byte(searchStr))

	title := label.ExtractItemDescription(info)

	return &AllocationResult{
		ItemUID:      itemUID,
		BuyerID:      buyerID,
		BuyerSID:     buyerSID,
		TargetCell:   targetCell,
		Reaccepted:   isReaccept,
		SearchBase64: searchB64,
		Barcode:      barcode,
		ItemTitle:    title,
	}, nil
}

func (a *Allocator) cleanupExpired() {
	now := time.Now()
	for b, exp := range a.recentExpiry {
		if now.After(exp) {
			delete(a.recentExpiry, b)
			delete(a.buyerRecentCells, b)
		}
	}
	for b, exp := range a.recentExpirySID {
		if now.After(exp) {
			delete(a.recentExpirySID, b)
			delete(a.buyerRecentCellsSID, b)
		}
	}
	for c, exp := range a.allocatedCells {
		if now.After(exp) {
			delete(a.allocatedCells, c)
		}
	}
}

// FindOrAllocateTransferCell находит уже принятый товар (goods_in_pick_point) для переноса в диапазон [rng.MinCell..rng.MaxCell]
func (a *Allocator) FindOrAllocateTransferCell(scannedCode string, rng config.CellRange) (*AllocationResult, error) {
	code := strings.TrimSpace(scannedCode)
	if code == "" {
		return nil, fmt.Errorf("пустой штрихкод")
	}

	db, err := sql.Open("sqlite", a.dbPath)
	if err != nil {
		return nil, fmt.Errorf("ошибка открытия базы данных: %w", err)
	}
	defer db.Close()

	cleanCode := code
	if len(cleanCode) == 9 && cleanCode[0] == '8' {
		cleanCode = "*" + cleanCode[1:]
	}

	shkFromFlower, flowerCode, isFlower := DecodeFlowerQR(cleanCode)
	shkStr := ""
	if isFlower {
		shkStr = fmt.Sprintf("%d", shkFromFlower)
	} else if _, err := strconv.ParseInt(cleanCode, 10, 64); err == nil {
		shkStr = cleanCode
	}

	subCode := ""
	if len(cleanCode) > 2 {
		subCode = cleanCode[1:]
	}

	var itemUID, buyerSID, info, barcode, scanned, encScanned, status string
	var buyerID int64
	var currentCell int

	// Ищем исключительно среди принятых товаров (goods_in_pick_point)
	queryGIPP := `
		SELECT 
			g.item_uid,
			COALESCE(g.buyer_id, 0),
			COALESCE(g.buyer_sid, ''),
			COALESCE(g.cell, 0),
			COALESCE(g.status, ''),
			COALESCE(g.info, ''),
			COALESCE(g.barcode, ''),
			COALESCE(g.scanned_code, ''),
			COALESCE(g.encoded_scanned_code, '')
		FROM goods_in_pick_point g
		WHERE (g.scanned_code = ? AND g.scanned_code != '') 
		   OR (? != '' AND g.scanned_code = ?)
		   OR (g.barcode = ? AND g.barcode != '') 
		   OR (? != '' AND g.barcode = ?)
		   OR (g.shk_code > 0 AND CAST(g.shk_code AS TEXT) = ?)
		   OR (g.shk_code > 0 AND ? != '' AND CAST(g.shk_code AS TEXT) = ?)
		   OR (g.sticker_code > 0 AND CAST(g.sticker_code AS TEXT) = ?)
		   OR (g.sticker_code > 0 AND ? != '' AND CAST(g.sticker_code AS TEXT) = ?)
		   OR (g.encoded_scanned_code = ? AND g.encoded_scanned_code != '') 
		   OR (length(?) > 3 AND UPPER(g.encoded_scanned_code) LIKE '%' || UPPER(?) || '%')
		   OR (g.item_uid = ? AND g.item_uid != '')
		ORDER BY g.rowid DESC
		LIMIT 1;
	`
	err = db.QueryRow(queryGIPP,
		cleanCode,
		shkStr, shkStr,
		cleanCode,
		shkStr, shkStr,
		cleanCode,
		shkStr, shkStr,
		cleanCode,
		shkStr, shkStr,
		cleanCode,
		subCode, subCode,
		cleanCode,
	).Scan(
		&itemUID, &buyerID, &buyerSID, &currentCell, &status, &info, &barcode, &scanned, &encScanned,
	)

	// Попытка: нечувствительный к регистру поиск по принятым товарам в goods_in_pick_point
	if err != nil || itemUID == "" {
		if uid, bid, bsid, cCell, st, inf, bc, flCode, ok := findInGoodsInPickPointByFlowerPrefix(db, cleanCode); ok {
			itemUID = uid
			buyerID = bid
			buyerSID = bsid
			currentCell = cCell
			status = st
			info = inf
			barcode = bc
			if flowerCode == "" {
				flowerCode = flCode
			}
			err = nil
		}
	}

	if err != nil || itemUID == "" {
		return nil, errors.New("товар еще не принят на склад (для первичной приемки используйте QR 600_699)")
	}

	normStatus := strings.ToLower(status)
	if normStatus == "issued" || normStatus == "delivered" || normStatus == "returned" || normStatus == "utilization" {
		return nil, ErrItemAlreadyIssuedOrReturned
	}

	if buyerSID == "" && buyerID > 0 {
		buyerSID = fmt.Sprintf("%d", buyerID)
	}

	// 2. Вычисление целевой ячейки переноса (столбик клиента или свободная)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cleanupExpired()

	var targetCell int

	// 2.1. Проверяем недавнюю ячейку покупателя в памяти
	targetCell = a.getRecentCellForBuyer(buyerID, buyerSID, rng.MinCell, rng.MaxCell)

	// 2.2. Если в памяти нет, проверяем базу goods_in_pick_point строго по непустым ID покупателя
	if targetCell == 0 {
		targetCell = findExistingCellForBuyer(db, buyerID, buyerSID, rng.MinCell, rng.MaxCell)
	}

	// 2.3. Если у покупателя еще нет обувной ячейки в диапазоне — выбираем наименьшую свободную
	if targetCell == 0 {
		occupied := make(map[int]bool)
		rows, err := db.Query(`
			SELECT DISTINCT cell FROM goods_in_pick_point 
			WHERE cell BETWEEN ? AND ? 
			  AND status NOT IN ('delivered', 'issued', 'returned', 'utilization')
		`, rng.MinCell, rng.MaxCell)
		if err == nil {
			defer rows.Close()
			for rows.Next() {
				var c int
				if err := rows.Scan(&c); err == nil && c > 0 {
					occupied[c] = true
				}
			}
		}

		for c := range a.allocatedCells {
			occupied[c] = true
		}

		for c := rng.MinCell; c <= rng.MaxCell; c++ {
			if !occupied[c] {
				targetCell = c
				break
			}
		}
	}

	if targetCell == 0 {
		return nil, ErrRangeFull
	}

	// Формируем search_base64
	searchStr := cleanCode
	if encScanned != "" {
		searchStr = encScanned
	} else if flowerCode != "" {
		searchStr = flowerCode
	}
	searchB64 := base64.StdEncoding.EncodeToString([]byte(searchStr))

	title := label.ExtractItemDescription(info)

	return &AllocationResult{
		ItemUID:      itemUID,
		BuyerID:      buyerID,
		BuyerSID:     buyerSID,
		TargetCell:   targetCell,
		Reaccepted:   true,
		SearchBase64: searchB64,
		Barcode:      barcode,
		ItemTitle:    title,
	}, nil
}

// RecordTransferSuccess фиксирует успешный перенос товара в ячейку в памяти аллокатора
func (a *Allocator) RecordTransferSuccess(buyerID int64, buyerSID string, targetCell int) {
	a.mu.Lock()
	defer a.mu.Unlock()

	now := time.Now()
	if buyerID > 0 {
		a.buyerRecentCells[buyerID] = targetCell
		a.recentExpiry[buyerID] = now.Add(2 * time.Hour)
	}
	if buyerSID != "" {
		a.buyerRecentCellsSID[buyerSID] = targetCell
		a.recentExpirySID[buyerSID] = now.Add(2 * time.Hour)
	}
	a.allocatedCells[targetCell] = now.Add(2 * time.Hour)
}
