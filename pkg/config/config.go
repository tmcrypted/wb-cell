package config

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type CellRange struct {
	Name        string `json:"name"`        // "Обувь / Столбик"
	Code        string `json:"code"`        // "600_699"
	MinCell     int    `json:"min_cell"`    // 600
	MaxCell     int    `json:"max_cell"`    // 699
	IsTransfer  bool   `json:"is_transfer"` // true = перенос уже принятого товара, false = приемка нового
	Description string `json:"description"` // "Спец-зона для обувных коробок"
}

type Config struct {
	PrinterName  string      `json:"printer_name"`
	AutoPrint    bool        `json:"auto_print"`
	WebPort      int         `json:"web_port"`
	PollInterval int         `json:"poll_interval_ms"`
	CustomHeader string      `json:"custom_header"`
	CustomDBPath string      `json:"custom_db_path"`
	LabelSize    string      `json:"label_size"`    // "58x40" или "40x30"
	WBAuthToken  string      `json:"wb_auth_token"` // x-token
	Ranges       []CellRange `json:"ranges"`        // Спец-диапазоны ячеек
}

func DefaultConfig() Config {
	return Config{
		PrinterName:  "Xprinter XP-365B",
		AutoPrint:    true,
		WebPort:      18888,
		PollInterval: 350,
		CustomHeader: "WB ПВЗ",
		CustomDBPath: "",
		LabelSize:    "58x40",
		WBAuthToken:  "",
		Ranges: []CellRange{
			{
				Name:        "Обувь (Приемка)",
				Code:        "600_699",
				MinCell:     600,
				MaxCell:     699,
				IsTransfer:  false,
				Description: "Приемка новых коробок обуви из доставки",
			},
			{
				Name:        "Обувь (Перенос)",
				Code:        "600_699_000",
				MinCell:     600,
				MaxCell:     699,
				IsTransfer:  true,
				Description: "Перенос уже принятых товаров в столбик обуви",
			},
		},
	}
}

// GetDataDir возвращает папку для хранения config.json и scans_history.db.
// В портативном режиме используется папка рядом с .exe; если прав на запись нет (например, Program Files),
// автоматически используется %APPDATA%\WBStickers.
func GetDataDir() string {
	exePath, err := os.Executable()
	if err == nil {
		exeDir := filepath.Dir(exePath)
		testFile := filepath.Join(exeDir, ".wb_write_test")
		if f, err := os.Create(testFile); err == nil {
			f.Close()
			_ = os.Remove(testFile)
			return exeDir
		}
	}

	appData := os.Getenv("APPDATA")
	if appData != "" {
		dir := filepath.Join(appData, "WBStickers")
		_ = os.MkdirAll(dir, 0755)
		return dir
	}
	return "."
}

func GetConfigPath() string {
	return filepath.Join(GetDataDir(), "config.json")
}

func LoadConfig() Config {
	cfg := DefaultConfig()
	path := GetConfigPath()

	data, err := os.ReadFile(path)
	if err != nil {
		SaveConfig(cfg)
		return cfg
	}

	if err := json.Unmarshal(data, &cfg); err != nil {
		return DefaultConfig()
	}
	if cfg.LabelSize == "" {
		cfg.LabelSize = "58x40"
	}
	if len(cfg.Ranges) == 0 {
		cfg.Ranges = DefaultConfig().Ranges
	}
	return cfg
}

func SaveConfig(cfg Config) error {
	path := GetConfigPath()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0644)
}
