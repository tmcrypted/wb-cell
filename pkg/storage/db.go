package storage

import (
	"database/sql"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type ScanRecord struct {
	ID                 int64     `json:"id"`
	RawCode            string    `json:"raw_code"`
	EncodedScannedCode string    `json:"encoded_scanned_code"`
	ScannedCode        string    `json:"scanned_code"`
	Barcode            string    `json:"barcode"`
	ItemUID            string    `json:"item_uid"`
	Cell               string    `json:"cell"`
	ItemTitle          string    `json:"item_title"`
	CreatedAt          time.Time `json:"created_at"`
}

type Storage struct {
	db *sql.DB
	mu sync.Mutex
}

func InitStorage() (*Storage, error) {
	exePath, err := os.Executable()
	dir := "."
	if err == nil {
		dir = filepath.Dir(exePath)
	}

	dbFile := filepath.Join(dir, "scans_history.db")
	db, err := sql.Open("sqlite", dbFile)
	if err != nil {
		return nil, fmt.Errorf("open scans_history.db: %w", err)
	}

	createTableSQL := `
	CREATE TABLE IF NOT EXISTS scans (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		raw_code TEXT,
		encoded_scanned_code TEXT,
		scanned_code TEXT,
		barcode TEXT,
		item_uid TEXT,
		cell TEXT,
		item_title TEXT,
		created_at DATETIME DEFAULT (datetime('now', 'localtime'))
	);
	CREATE INDEX IF NOT EXISTS idx_scans_code ON scans(raw_code, encoded_scanned_code, scanned_code, barcode);
	`

	_, err = db.Exec(createTableSQL)
	if err != nil {
		return nil, fmt.Errorf("create table scans: %w", err)
	}

	log.Printf("[Storage] ✅ Локальная база истории сканирований подключена: %s\n", dbFile)
	return &Storage{db: db}, nil
}

func (s *Storage) SaveScan(rec ScanRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	query := `
		INSERT INTO scans (raw_code, encoded_scanned_code, scanned_code, barcode, item_uid, cell, item_title, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, datetime('now', 'localtime'));
	`
	_, err := s.db.Exec(query, rec.RawCode, rec.EncodedScannedCode, rec.ScannedCode, rec.Barcode, rec.ItemUID, rec.Cell, rec.ItemTitle)
	if err != nil {
		log.Printf("[Storage] ❌ Ошибка сохранения скана: %v\n", err)
		return err
	}

	log.Printf("[Storage] 💾 Записан скан в локальную БД: QR='%s', ШК='%s', Скан='%s', Ячейка='%s'\n",
		rec.EncodedScannedCode, rec.Barcode, rec.ScannedCode, rec.Cell)
	return nil
}

func (s *Storage) GetRecentScans(limit int) ([]ScanRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if limit <= 0 {
		limit = 50
	}

	rows, err := s.db.Query(`
		SELECT id, COALESCE(raw_code,''), COALESCE(encoded_scanned_code,''), COALESCE(scanned_code,''), COALESCE(barcode,''), COALESCE(item_uid,''), COALESCE(cell,''), COALESCE(item_title,''), created_at
		FROM scans
		ORDER BY id DESC
		LIMIT ?;
	`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var list []ScanRecord
	for rows.Next() {
		var r ScanRecord
		var createdAtStr string
		err := rows.Scan(&r.ID, &r.RawCode, &r.EncodedScannedCode, &r.ScannedCode, &r.Barcode, &r.ItemUID, &r.Cell, &r.ItemTitle, &createdAtStr)
		if err == nil {
			r.CreatedAt, _ = time.Parse("2006-01-02 15:04:05", createdAtStr)
			list = append(list, r)
		}
	}
	return list, nil
}
