package config

import (
	"encoding/json"
	"os"
	"path/filepath"
)

type Config struct {
	PrinterName  string `json:"printer_name"`
	AutoPrint    bool   `json:"auto_print"`
	WebPort      int    `json:"web_port"`
	PollInterval int    `json:"poll_interval_ms"`
	CustomHeader string `json:"custom_header"`
	CustomDBPath string `json:"custom_db_path"`
	LabelSize    string `json:"label_size"` // "58x40" или "40x30"
}

func DefaultConfig() Config {
	return Config{
		PrinterName:  "Xprinter XP-365B",
		AutoPrint:    true,
		WebPort:      18888,
		PollInterval: 350,
		CustomHeader: "WB Cell",
		CustomDBPath: "",
		LabelSize:    "58x40",
	}
}

// GetDataDir возвращает папку для хранения config.json и scans_history.db.
// В портативном режиме используется папка рядом с .exe; если прав на запись нет (например, Program Files),
// автоматически используется %APPDATA%\WBCell.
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
		dir := filepath.Join(appData, "WBCell")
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
