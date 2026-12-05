package watcher

import (
	"database/sql"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"wb_stickers/pkg/label"

	_ "modernc.org/sqlite"
)

type AcceptedItem struct {
	UID                string    `json:"uid"`
	Cell               string    `json:"cell"`
	Barcode            string    `json:"barcode"`
	ScannedCode        string    `json:"scanned_code"`
	EncodedScannedCode string    `json:"encoded_scanned_code"`
	RawCode            string    `json:"raw_code"`
	ItemTitle          string    `json:"item_title"`
	AcceptedAt         time.Time `json:"accepted_at"`
	TimestampMS        int64     `json:"timestamp_ms"`
	Printed            bool      `json:"printed"`
}

type Watcher struct {
	dbPath         string
	pollInterval   time.Duration
	lastRowid      int64
	printedUIDs    map[string]time.Time
	mu             sync.RWMutex
	onItemAccepted func(item AcceptedItem)
	stopChan       chan struct{}
	running        bool
	statusMsg      string
}

// FindWBDatabasePath автоматически находит файл базы данных WB ПВЗ на любом компьютере
func FindWBDatabasePath(customPath string) string {
	if customPath != "" {
		if _, err := os.Stat(customPath); err == nil {
			return customPath
		}
	}

	appData := os.Getenv("APPDATA")
	localAppData := os.Getenv("LOCALAPPDATA")
	userProfile := os.Getenv("USERPROFILE")

	candidates := []string{
		filepath.Join(appData, "com.example", "wb_point_desktop", "wb_point_db.sqlite"),
		filepath.Join(localAppData, "com.example", "wb_point_desktop", "wb_point_db.sqlite"),
		filepath.Join(userProfile, "AppData", "Roaming", "com.example", "wb_point_desktop", "wb_point_db.sqlite"),
		filepath.Join(userProfile, "AppData", "Local", "com.example", "wb_point_desktop", "wb_point_db.sqlite"),
	}

	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}

	// Если по стандартным путям не найдено, выполняем быстрый поиск в AppData
	searchRoots := []string{appData, localAppData}
	for _, root := range searchRoots {
		if root == "" {
			continue
		}
		var found string
		filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return fs.SkipDir
			}
			if !d.IsDir() && strings.EqualFold(d.Name(), "wb_point_db.sqlite") {
				found = path
				return fs.SkipAll
			}
			// Ограничиваем глубину поиска 3 уровнями
			rel, _ := filepath.Rel(root, path)
			if strings.Count(rel, string(filepath.Separator)) > 3 {
				return fs.SkipDir
			}
			return nil
		})
		if found != "" {
			log.Printf("[Watcher] 💡 База данных WB ПВЗ найдена в нестандартном месте: %s\n", found)
			return found
		}
	}

	// По умолчанию возвращаем стандартный путь
	return candidates[0]
}

func NewWatcher(customPath string, pollIntervalMs int, onItemAccepted func(item AcceptedItem)) *Watcher {
	if pollIntervalMs <= 0 {
		pollIntervalMs = 250
	}

	path := FindWBDatabasePath(customPath)

	return &Watcher{
		dbPath:         path,
		pollInterval:   time.Duration(pollIntervalMs) * time.Millisecond,
		printedUIDs:    make(map[string]time.Time),
		onItemAccepted: onItemAccepted,
		stopChan:       make(chan struct{}),
		statusMsg:      "Инициализация...",
	}
}

func (w *Watcher) GetStatus() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.statusMsg
}

func (w *Watcher) GetDBPath() string {
	w.mu.RLock()
	defer w.mu.RUnlock()
	return w.dbPath
}

func (w *Watcher) setStatus(msg string) {
	w.mu.Lock()
	w.statusMsg = msg
	w.mu.Unlock()
}

func (w *Watcher) MarkAsPrinted(uid string) {
	if uid == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.printedUIDs[uid] = time.Now()
}

func (w *Watcher) WasPrinted(uid string) bool {
	if uid == "" {
		return false
	}
	w.mu.RLock()
	defer w.mu.RUnlock()
	t, exists := w.printedUIDs[uid]
	if !exists {
		return false
	}
	return time.Since(t) < 4*time.Hour
}

func (w *Watcher) Start() {
	w.mu.Lock()
	if w.running {
		w.mu.Unlock()
		return
	}
	w.running = true
	w.mu.Unlock()

	go w.loop()
}

func (w *Watcher) Stop() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.running {
		return
	}
	w.running = false
	close(w.stopChan)
}

func (w *Watcher) loop() {
	log.Printf("[Watcher] Мониторинг базы данных: %s\n", w.dbPath)

	for {
		select {
		case <-w.stopChan:
			log.Println("[Watcher] Остановлен.")
			return
		default:
		}

		if _, err := os.Stat(w.dbPath); os.IsNotExist(err) {
			w.setStatus("⏳ Ожидание первого запуска программы WB ПВЗ...")
			// Проверяем снова, может база создалась в другом месте
			w.dbPath = FindWBDatabasePath("")
			time.Sleep(2 * time.Second)
			continue
		}

		db, err := sql.Open("sqlite", w.dbPath)
		if err != nil {
			w.setStatus(fmt.Sprintf("Ошибка открытия БД: %v", err))
			time.Sleep(2 * time.Second)
			continue
		}

		w.initInitialState(db)

		w.setStatus("🟢 Активен (отслеживание сканирований в WB ПВЗ)")
		log.Println("[Watcher] Мониторинг базы активен. Ожидание сканирования...")

		ticker := time.NewTicker(w.pollInterval)
		for w.running {
			select {
			case <-w.stopChan:
				ticker.Stop()
				db.Close()
				return
			case <-ticker.C:
				w.checkForChanges(db)
			}
		}

		ticker.Stop()
		db.Close()
	}
}

func (w *Watcher) initInitialState(db *sql.DB) {
	w.mu.Lock()
	defer w.mu.Unlock()

	var maxRowid sql.NullInt64
	db.QueryRow("SELECT max(rowid) FROM goods_in_pick_point;").Scan(&maxRowid)
	if maxRowid.Valid {
		w.lastRowid = maxRowid.Int64
	}

	log.Printf("[Watcher] База подключена. LastRowID=%d (новые товары печатаются ровно 1 раз)\n", w.lastRowid)
}

func (w *Watcher) checkForChanges(db *sql.DB) {
	w.mu.RLock()
	lastRowid := w.lastRowid
	w.mu.RUnlock()

	newRowsQuery := `
		SELECT 
			rowid,
			item_uid,
			COALESCE(cell, 0),
			COALESCE(scanned_code, ''),
			COALESCE(barcode, ''),
			COALESCE(encoded_scanned_code, ''),
			COALESCE(info, ''),
			COALESCE(status_updated, ''),
			COALESCE(acceptance_unix_timestamp, 0)
		FROM goods_in_pick_point
		WHERE rowid > ?
		ORDER BY rowid ASC;
	`

	rows, err := db.Query(newRowsQuery, lastRowid)
	if err != nil {
		return
	}
	defer rows.Close()

	for rows.Next() {
		var rowid int64
		var uid, scanned, barcode, encScanned, info, updated string
		var cell int
		var ts int64

		if err := rows.Scan(&rowid, &uid, &cell, &scanned, &barcode, &encScanned, &info, &updated, &ts); err != nil {
			continue
		}

		w.mu.Lock()
		if rowid > w.lastRowid {
			w.lastRowid = rowid
		}
		w.mu.Unlock()

		if w.WasPrinted(uid) {
			log.Printf("[Watcher] ⚠️ Пропуск дубликата: товар %s уже был напечатан.\n", uid)
			continue
		}

		w.MarkAsPrinted(uid)
		w.notifyItem(uid, cell, barcode, scanned, encScanned, "", info, updated, ts)
	}
}

func (w *Watcher) notifyItem(uid string, cell int, barcode, scanned, encScanned, rawCode, info, updated string, ts int64) {
	cellStr := fmt.Sprintf("%d", cell)
	if cell <= 0 {
		cellStr = "БЕЗ ЯЧЕЙКИ"
	}

	itemDesc := label.ExtractItemDescription(info)

	accTime := time.Now()
	if ts > 0 {
		accTime = time.Unix(0, ts*int64(time.Millisecond))
	}

	item := AcceptedItem{
		UID:                uid,
		Cell:               cellStr,
		Barcode:            barcode,
		ScannedCode:        scanned,
		EncodedScannedCode: encScanned,
		RawCode:            rawCode,
		ItemTitle:          itemDesc,
		AcceptedAt:         accTime,
		TimestampMS:        ts,
		Printed:            false,
	}

	log.Printf(">>> [НОВЫЙ ТОВАР] Ячейка: %s | QR: %s | ШК: %s | Скан: %s <<<\n",
		item.Cell, item.EncodedScannedCode, item.Barcode, item.ScannedCode)

	if w.onItemAccepted != nil {
		w.onItemAccepted(item)
	}
}

func (w *Watcher) LookupItem(code string) (*AcceptedItem, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, fmt.Errorf("empty code")
	}

	db, err := sql.Open("sqlite", w.dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	cleanCode := code
	subCode := ""
	if len(code) > 2 {
		subCode = code[1:]
	}

	query := `
		SELECT 
			g.item_uid,
			COALESCE(g.cell, 0),
			COALESCE(g.scanned_code, ''),
			COALESCE(g.barcode, ''),
			COALESCE(g.encoded_scanned_code, ''),
			COALESCE(g.info, ''),
			COALESCE(g.acceptance_unix_timestamp, 0)
		FROM goods_in_pick_point g
		WHERE g.scanned_code = ? 
		   OR g.barcode = ? 
		   OR g.shk_code = ? 
		   OR g.encoded_scanned_code = ? 
		   OR (length(?) > 3 AND g.encoded_scanned_code LIKE '%' || ? || '%')
		   OR g.item_uid = ?
		ORDER BY g.rowid DESC
		LIMIT 1;
	`

	var uid, scanned, barcode, encScanned, info string
	var cell int
	var ts int64

	err = db.QueryRow(query, cleanCode, cleanCode, cleanCode, cleanCode, subCode, subCode, cleanCode).Scan(&uid, &cell, &scanned, &barcode, &encScanned, &info, &ts)
	if err != nil {
		return nil, err
	}

	cellStr := fmt.Sprintf("%d", cell)
	if cell <= 0 {
		cellStr = "БЕЗ ЯЧЕЙКИ"
	}

	itemDesc := label.ExtractItemDescription(info)

	accTime := time.Now()
	if ts > 0 {
		accTime = time.Unix(0, ts*int64(time.Millisecond))
	}

	return &AcceptedItem{
		UID:                uid,
		Cell:               cellStr,
		Barcode:            barcode,
		ScannedCode:        scanned,
		EncodedScannedCode: encScanned,
		RawCode:            code,
		ItemTitle:          itemDesc,
		AcceptedAt:         accTime,
		TimestampMS:        ts,
		Printed:            true,
	}, nil
}
