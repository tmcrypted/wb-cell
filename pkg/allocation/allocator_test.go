package allocation

import (
	"database/sql"
	"fmt"
	"os"
	"strings"
	"testing"
	"wb_stickers/pkg/config"

	_ "modernc.org/sqlite"
)

func TestDecodeFlowerQR(t *testing.T) {
	tests := []struct {
		input       string
		expectedSHK int64
		wantOK      bool
	}{
		{
			input:       "*DZ67New3",
			expectedSHK: 58497644012,
			wantOK:      true,
		},
		{
			input:       "*CdC8qaon",
			expectedSHK: 42156730794,
			wantOK:      true,
		},
		{
			input:       "8DZ67New3", // Shift dropped on leading *
			expectedSHK: 58497644012,
			wantOK:      true,
		},
		{
			input:       "8CdC8qaon",
			expectedSHK: 42156730794,
			wantOK:      true,
		},
		{
			input:       "123",
			expectedSHK: 0,
			wantOK:      false,
		},
	}

	for _, tt := range tests {
		shk, flowerStr, ok := DecodeFlowerQR(tt.input)
		if ok != tt.wantOK {
			t.Errorf("DecodeFlowerQR(%q) ok = %v, wantOK = %v", tt.input, ok, tt.wantOK)
			continue
		}
		if ok && shk != tt.expectedSHK {
			t.Errorf("DecodeFlowerQR(%q) shk = %d, expectedSHK = %d (flower: %s)", tt.input, shk, tt.expectedSHK, flowerStr)
		}
	}
}

func TestFindOrAllocateTransferCell(t *testing.T) {
	tmpFile, err := os.CreateTemp("", "test_pvz_*.sqlite")
	if err != nil {
		t.Fatalf("Failed to create temp db: %v", err)
	}
	defer os.Remove(tmpFile.Name())

	db, err := sql.Open("sqlite", tmpFile.Name())
	if err != nil {
		t.Fatalf("Failed to open temp db: %v", err)
	}

	_, err = db.Exec(`
		CREATE TABLE goods_in_pick_point (
			item_uid TEXT PRIMARY KEY,
			barcode TEXT,
			buyer_id INTEGER,
			buyer_sid TEXT,
			scanned_code TEXT,
			encoded_scanned_code TEXT,
			info TEXT,
			cell INTEGER,
			status TEXT,
			shk_code INTEGER,
			sticker_code INTEGER
		);
		INSERT INTO goods_in_pick_point (item_uid, barcode, buyer_id, buyer_sid, scanned_code, encoded_scanned_code, info, cell, status, shk_code, sticker_code)
		VALUES ('uid_shoe_1', '4681072091705', 15926143, '15926143', '42156730794', '*CdC8qaon', '{"name":"Кроссовки"}', 67, 'accepted', 42156730794, 42156730794);
	`)
	if err != nil {
		t.Fatalf("Failed to init table: %v", err)
	}
	db.Close()

	alloc := NewAllocator(tmpFile.Name())
	rng := config.CellRange{
		Name:       "Обувь (Перенос)",
		Code:       "600_699_000",
		MinCell:    600,
		MaxCell:    699,
		IsTransfer: true,
	}

	res, err := alloc.FindOrAllocateTransferCell("*CdC8qaon", rng)
	if err != nil {
		t.Fatalf("FindOrAllocateTransferCell failed: %v", err)
	}

	if res.ItemUID != "uid_shoe_1" {
		t.Errorf("Expected ItemUID 'uid_shoe_1', got %q", res.ItemUID)
	}
	if res.TargetCell != 600 {
		t.Errorf("Expected TargetCell 600, got %d", res.TargetCell)
	}
	if res.BuyerSID != "15926143" {
		t.Errorf("Expected BuyerSID '15926143', got %q", res.BuyerSID)
	}
}

func TestLiveDB(t *testing.T) {
	liveDB := os.Getenv("WB_LIVE_DB")
	if liveDB == "" {
		t.Skip("WB_LIVE_DB not set, skipping live DB test")
	}
	if _, err := os.Stat(liveDB); err != nil {
		t.Skip("Live DB not present, skipping")
	}
	alloc := NewAllocator(liveDB)
	rng := config.CellRange{
		Name:       "Обувь (Перенос)",
		Code:       "600_699_000",
		MinCell:    600,
		MaxCell:    699,
		IsTransfer: true,
	}

	res, err := alloc.FindOrAllocateTransferCell("*DLPE3LBh", rng)
	if err != nil {
		t.Fatalf("FindOrAllocateTransferCell error: %v", err)
	}
	t.Logf("Result: ItemUID=%s, BuyerSID=%s, TargetCell=%d, SearchBase64=%s",
		res.ItemUID, res.BuyerSID, res.TargetCell, res.SearchBase64)
	if res.TargetCell != 601 {
		t.Errorf("Expected cell 601 (since 600 is occupied), got %d", res.TargetCell)
	}
}

func TestLiveDOX50FUX(t *testing.T) {
	liveDB := os.Getenv("WB_LIVE_DB")
	if liveDB == "" {
		t.Skip("WB_LIVE_DB not set, skipping live DB test")
	}
	if _, err := os.Stat(liveDB); err != nil {
		t.Skip("Live DB not present, skipping")
	}
	db, err := sql.Open("sqlite", liveDB)
	if err != nil {
		t.Fatalf("Failed to open live db: %v", err)
	}
	defer db.Close()

	// Check table info for goods_in_pick_point and goods_on_way
	for _, tbl := range []string{"goods_in_pick_point", "goods_on_way"} {
		rows, err := db.Query("PRAGMA table_info(" + tbl + ")")
		if err != nil {
			t.Logf("table_info error %s: %v", tbl, err)
			continue
		}
		var cols []string
		for rows.Next() {
			var cid int
			var name, ctype string
			var notnull, pk int
			var dflt sql.NullString
			rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk)
			cols = append(cols, name)
		}
		rows.Close()
		t.Logf("Table %s columns: %v", tbl, cols)
	}
}

func TestDKPlusA7pNF(t *testing.T) {
	code := "*DK+a7pNF"
	shk, flowerStr, ok := DecodeFlowerQR(code)
	if !ok {
		t.Fatalf("DecodeFlowerQR(%s) failed", code)
	}
	t.Logf("DecodeFlowerQR(%s): shk=%d, flowerStr=%s", code, shk, flowerStr)
	if shk != 54485773971 {
		t.Errorf("Expected SHK 54485773971, got %d", shk)
	}

	liveDB := os.Getenv("WB_LIVE_DB")
	if liveDB == "" {
		t.Skip("WB_LIVE_DB not set, skipping live DB test")
	}
	if _, err := os.Stat(liveDB); err != nil {
		t.Skip("Live DB not present, skipping")
	}

	alloc := NewAllocator(liveDB)
	rngTransfer := config.CellRange{
		Name:       "Обувь (Перенос)",
		Code:       "600_699_000",
		MinCell:    600,
		MaxCell:    699,
		IsTransfer: true,
	}

	res, err := alloc.FindOrAllocateTransferCell(code, rngTransfer)
	if err != nil {
		t.Fatalf("FindOrAllocateTransferCell failed: %v", err)
	}

	t.Logf("Transfer result: UID=%s, BuyerSID=%s, TargetCell=%d, SearchB64=%s, Title=%s",
		res.ItemUID, res.BuyerSID, res.TargetCell, res.SearchBase64, res.ItemTitle)

	if res.TargetCell < 600 || res.TargetCell > 699 {
		t.Errorf("Expected TargetCell in [600..699], got %d", res.TargetCell)
	}
	if !strings.Contains(res.ItemTitle, "Obba") && !strings.Contains(res.ItemTitle, "Сапоги") {
		t.Errorf("Expected item title to mention Obba or Сапоги, got %q", res.ItemTitle)
	}
}

func TestMaxRowID(t *testing.T) {
	liveDB := os.Getenv("WB_LIVE_DB")
	if liveDB == "" {
		t.Skip("WB_LIVE_DB not set, skipping live DB test")
	}
	db, err := sql.Open("sqlite", liveDB)
	if err != nil {
		t.Fatalf("Open db err: %v", err)
	}
	defer db.Close()

	var maxRowid int64
	db.QueryRow("SELECT max(rowid) FROM goods_in_pick_point").Scan(&maxRowid)
	t.Logf("Current MAX rowid in goods_in_pick_point = %d", maxRowid)

	t.Log("Searching for shoes in goods_in_pick_point:")
	rowsShoes, err := db.Query(`
		SELECT rowid, cell, st, sc, bc, shk, sticker, bsid, inf FROM (
			SELECT rowid, cell, status as st, scanned_code as sc, barcode as bc, shk_code as shk, sticker_code as sticker, buyer_sid as bsid, info as inf 
			FROM goods_in_pick_point 
			WHERE status NOT IN ('delivered', 'issued', 'returned', 'utilization')
		)
		WHERE inf LIKE '%обувь%' 
		   OR inf LIKE '%туфли%' 
		   OR inf LIKE '%ботин%' 
		   OR inf LIKE '%кроссов%' 
		   OR inf LIKE '%кеды%' 
		   OR inf LIKE '%сапог%' 
		   OR inf LIKE '%тапочк%' 
		   OR inf LIKE '%лофер%'
		   OR inf LIKE '%сандал%'
		ORDER BY rowid DESC LIMIT 20
	`)
	if err == nil {
		defer rowsShoes.Close()
		for rowsShoes.Next() {
			var rowid, cell, shk, sticker int64
			var st, sc, bc, bsid, inf string
			rowsShoes.Scan(&rowid, &cell, &st, &sc, &bc, &shk, &sticker, &bsid, &inf)
			t.Logf("Shoe Row %d: cell=%d, sc=%s, shk=%d, sticker=%d, bsid=%s, inf=%s",
				rowid, cell, sc, shk, sticker, bsid, inf)
		}
	}

}

func TestCheckScansHistory(t *testing.T) {
	scansDB := os.Getenv("WB_SCANS_DB")
	if scansDB == "" {
		t.Skip("WB_SCANS_DB not set, skipping local scans history test")
	}
	db, err := sql.Open("sqlite", scansDB)
	if err != nil {
		t.Fatalf("Open scans_history.db err: %v", err)
	}
	defer db.Close()

	// Show table names
	rows, err := db.Query("SELECT name FROM sqlite_master WHERE type='table'")
	if err == nil {
		defer rows.Close()
		for rows.Next() {
			var name string
			rows.Scan(&name)
			t.Logf("Table in scans_history: %s", name)
		}
	}

	// Show recent 20 records
	rows2, err := db.Query("SELECT * FROM scans ORDER BY rowid DESC LIMIT 20")
	if err == nil {
		defer rows2.Close()
		cols, _ := rows2.Columns()
		t.Logf("Columns: %v", cols)
		for rows2.Next() {
			values := make([]interface{}, len(cols))
			scanArgs := make([]interface{}, len(cols))
			for i := range values {
				scanArgs[i] = &values[i]
			}
			rows2.Scan(scanArgs...)
			var s string
			for i, v := range values {
				s += cols[i] + "=" + fmt.Sprintf("%v", v) + " "
			}
			t.Log(s)
		}
	}
}
