package main

import (
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	"wb_stickers/pkg/autostart"
	"wb_stickers/pkg/config"
	"wb_stickers/pkg/desktop"
	"wb_stickers/pkg/logger"
	"wb_stickers/pkg/printer"
	"wb_stickers/pkg/server"
	"wb_stickers/pkg/storage"
	"wb_stickers/pkg/tray"
	"wb_stickers/pkg/watcher"
)

func main() {
	// Подключаем встроенный буфер логов (отображается в интерфейсе вместо черной консоли)
	logger.Init(os.Stdout)

	// Проверяем аргумент --minimized (тихий запуск в трей при старте Windows)
	startMinimized := false
	for _, arg := range os.Args[1:] {
		if strings.EqualFold(arg, "--minimized") || strings.EqualFold(arg, "-minimized") {
			startMinimized = true
		}
	}

	// Защита от повторного запуска: если агент уже работает, просто открываем его окно и выходим
	instanceLock, acquired := desktop.AcquireSingleInstance()
	if !acquired {
		port := desktop.ReadActivePort()
		desktop.OpenAppWindow(fmt.Sprintf("http://127.0.0.1:%d", port))
		return
	}
	defer instanceLock.Release()

	log.Printf("🚀 Запуск WB Cell v%s (Windows 10/11 x64)\n", server.AppVersion)

	// 1. Загрузка конфигурации
	cfg := config.LoadConfig()

	// Автоматический поиск лучшего термопринтера среди установленных в Windows
	bestPrinter, availablePrinters := printer.DetectBestPrinter(cfg.PrinterName)
	if bestPrinter != "" && bestPrinter != cfg.PrinterName {
		log.Printf("[Printer] 🔄 Обнаружен термопринтер: '%s' (в конфиге был '%s'). Сохраняем...\n", bestPrinter, cfg.PrinterName)
		cfg.PrinterName = bestPrinter
		_ = config.SaveConfig(cfg)
	}
	log.Printf("[Printer] 🖨️ Активный принтер: '%s' (всего в системе: %d)\n", cfg.PrinterName, len(availablePrinters))
	log.Printf("[Config] Размер этикетки: %s мм | Автопечать: %v | Папка данных: %s\n", cfg.LabelSize, cfg.AutoPrint, config.GetDataDir())

	// 2. Инициализация локальной базы истории сканирований scans_history.db
	dbStore, err := storage.InitStorage()
	if err != nil {
		log.Printf("⚠️ Ошибка инициализации локальной базы scans_history.db: %v\n", err)
	}

	var srv *server.Server

	// Кэш для защиты от повторной печати одного и того же товара в течение 15 секунд
	var printedMu sync.Mutex
	recentlyPrinted := make(map[string]time.Time)

	shouldPrint := func(code string) bool {
		if code == "" {
			return true
		}
		printedMu.Lock()
		defer printedMu.Unlock()

		now := time.Now()
		for k, t := range recentlyPrinted {
			if now.Sub(t) > 30*time.Second {
				delete(recentlyPrinted, k)
			}
		}

		if last, ok := recentlyPrinted[code]; ok && now.Sub(last) < 15*time.Second {
			return false
		}
		recentlyPrinted[code] = now
		return true
	}

	// Функция печати найденного товара
	printItem := func(item watcher.AcceptedItem, source string) {
		if dbStore != nil {
			go dbStore.SaveScan(storage.ScanRecord{
				RawCode:            item.RawCode,
				EncodedScannedCode: item.EncodedScannedCode,
				ScannedCode:        item.ScannedCode,
				Barcode:            item.Barcode,
				ItemUID:            item.UID,
				Cell:               item.Cell,
				ItemTitle:          item.ItemTitle,
			})
		}

		if !cfg.AutoPrint {
			log.Printf("ℹ️ [%s] Товар найден (Ячейка %s), но автопечать отключена.\n", source, item.Cell)
			srv.AddHistory(item)
			return
		}

		dedupKey := item.UID
		if dedupKey == "" {
			dedupKey = item.ScannedCode
		}
		if !shouldPrint(dedupKey) {
			log.Printf("ℹ️ [%s] Пропуск повторной печати для ячейки %s (защита от дубликатов)\n", source, item.Cell)
			return
		}

		if err := srv.PrintItem(item); err != nil {
			log.Printf("❌ Ошибка отправки на принтер: %v\n", err)
		} else {
			item.Printed = true
			log.Printf("✅ [%s] Стикер ячейки [%s] напечатан на %s (ШК: %s)\n",
				source, item.Cell, cfg.PrinterName, item.Barcode)
		}

		srv.AddHistory(item)
	}

	// 3. Обратный вызов от Watcher (при обычной приемке через приложение WB ПВЗ)
	onItemAccepted := func(item watcher.AcceptedItem) {
		printItem(item, "БАЗА WB")
	}

	// 4. Модуль слежения за базой данных WB ПВЗ
	dbWatcher := watcher.NewWatcher(cfg.CustomDBPath, cfg.PollInterval, onItemAccepted)
	dbWatcher.Start()
	defer dbWatcher.Stop()

	// 5. Создание веб-сервера интерфейса
	srv = server.NewServer(&cfg, dbWatcher)

	var sysTray *tray.Tray
	var shutdownOnce sync.Once
	shutdown := func() {
		shutdownOnce.Do(func() {
			log.Println("Завершение работы WB Cell...")
			if sysTray != nil {
				sysTray.Stop()
			}
			dbWatcher.Stop()
			instanceLock.Release()
			os.Exit(0)
		})
	}

	srv.SetOnShutdown(shutdown)

	openUI := func() {
		port := cfg.WebPort
		if port <= 0 {
			port = 18888
		}
		desktop.OpenAppWindow(fmt.Sprintf("http://127.0.0.1:%d", port))
	}

	// 6. Запуск иконки в системном трее Windows (работает на Windows 10 и Windows 11)
	sysTray = tray.Start(tray.Callbacks{
		OnOpenUI: openUI,
		OnToggleAuto: func() {
			cfg.AutoPrint = !cfg.AutoPrint
			_ = config.SaveConfig(cfg)
			state := "выключена"
			if cfg.AutoPrint {
				state = "включена"
			}
			log.Printf("[Tray] Автопечать %s\n", state)
			sysTray.ShowBalloon("WB Cell", "Автопечать при приемке "+state)
		},
		OnTestPrint: func() {
			if err := srv.PrintTest(); err != nil {
				log.Printf("[Tray] ❌ Ошибка пробной печати: %v\n", err)
				sysTray.ShowBalloon("Ошибка печати", err.Error())
			} else {
				sysTray.ShowBalloon("WB Cell", "Тестовая этикетка отправлена на принтер")
			}
		},
		OnToggleStartup: func() {
			next := !autostart.IsEnabled()
			if err := autostart.Set(next); err != nil {
				log.Printf("[Tray] ❌ Ошибка настройки автозагрузки: %v\n", err)
			} else if next {
				sysTray.ShowBalloon("WB Cell", "Автозагрузка с Windows включена")
			} else {
				sysTray.ShowBalloon("WB Cell", "Автозагрузка с Windows отключена")
			}
		},
		OnExit:      shutdown,
		IsAutoPrint: func() bool { return cfg.AutoPrint },
		IsStartup:   autostart.IsEnabled,
	})

	// Когда сервер поднялся — сохраняем порт и открываем красивое окно приложения (если не --minimized)
	srv.SetOnReady(func(port int) {
		desktop.SaveActivePort(port)
		if !startMinimized {
			time.Sleep(150 * time.Millisecond)
			desktop.OpenAppWindow(fmt.Sprintf("http://127.0.0.1:%d", port))
		} else {
			time.Sleep(500 * time.Millisecond)
			sysTray.ShowBalloon("WB Cell запущен", "Агент работает в фоновом режиме в трее Windows.")
		}
	})

	// Перехват сигналов ОС
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigChan
		shutdown()
	}()

	// Запуск локального сервера UI
	if err := srv.Start(); err != nil {
		log.Fatalf("Ошибка запуска интерфейса: %v", err)
	}
}
