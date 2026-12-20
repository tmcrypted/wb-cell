package autostart

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows/registry"
)

const (
	runKeyPath = `Software\Microsoft\Windows\CurrentVersion\Run`
	valueName  = "WBStickersAgent"
)

// IsEnabled проверяет, добавлен ли агент в автозагрузку текущего пользователя Windows (Win 10 / Win 11).
func IsEnabled() bool {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()

	val, _, err := k.GetStringValue(valueName)
	if err != nil || strings.TrimSpace(val) == "" {
		return false
	}
	return true
}

// Enable добавляет текущий exe в автозагрузку Windows с флагом --minimized (тихий запуск в трей).
func Enable() error {
	exePath, err := os.Executable()
	if err != nil {
		return fmt.Errorf("не удалось определить путь к программе: %w", err)
	}
	absPath, err := filepath.Abs(exePath)
	if err == nil {
		exePath = absPath
	}

	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return fmt.Errorf("не удалось открыть раздел реестра автозагрузки: %w", err)
	}
	defer k.Close()

	cmdLine := fmt.Sprintf(`"%s" --minimized`, exePath)
	if err := k.SetStringValue(valueName, cmdLine); err != nil {
		return fmt.Errorf("не удалось записать автозагрузку: %w", err)
	}
	return nil
}

// Disable удаляет агента из автозагрузки Windows.
func Disable() error {
	k, err := registry.OpenKey(registry.CURRENT_USER, runKeyPath, registry.SET_VALUE)
	if err != nil {
		return nil
	}
	defer k.Close()

	err = k.DeleteValue(valueName)
	if err == registry.ErrNotExist {
		return nil
	}
	return err
}

// Set включает или отключает автозагрузку.
func Set(enabled bool) error {
	if enabled {
		return Enable()
	}
	return Disable()
}
