package main

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"
	"wb_stickers/pkg/allocation"
	"wb_stickers/pkg/autostart"
	"wb_stickers/pkg/config"
	"wb_stickers/pkg/desktop"
	"wb_stickers/pkg/logger"
	"wb_stickers/pkg/printer"
	"wb_stickers/pkg/scanner"
	"wb_stickers/pkg/server"
	"wb_stickers/pkg/storage"
	"wb_stickers/pkg/tray"
	"wb_stickers/pkg/voice"
	"wb_stickers/pkg/watcher"
	"wb_stickers/pkg/wbapi"
	"wb_stickers/pkg/wbtoken"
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

	log.Printf("🚀 Запуск WB ПВЗ — Агент автопечати стикеров v%s (Windows 10/11 x64)\n", server.AppVersion)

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

	// 5. Модуль умного распределения спец-диапазонов и клиент WB API
	allocator := allocation.NewAllocator(dbWatcher.GetDBPath())
	wbClient := wbapi.NewClient(dbWatcher.GetDBPath())

	// 6. Перехват аппаратного сканера ШК для спец-диапазонов
	onScan := func(scannedCode string) {
		log.Printf("⚡ [СКАНЕР] Отсканирован код: %s\n", scannedCode)
	}

	scannerHook := scanner.NewScannerListener(onScan)
	scannerHook.SetRangeConfig(cfg.Ranges)

	scannerHook.SetCallbacks(
		func(rng config.CellRange) {
			log.Printf("[RangeMode] 👟 Активирован режим спец-диапазона: %s [%d..%d]\n", rng.Name, rng.MinCell, rng.MaxCell)
			voice.Speak(fmt.Sprintf("Режим %s включен", rng.Name))
		},
		func(reason string) {
			log.Printf("[RangeMode] ⏹️ Режим спец-диапазона отменен (причина: %s)\n", reason)
			if reason == "timeout" {
				voice.Speak("Режим отменен по таймауту")
			} else {
				voice.Speak("Режим отменен")
			}
		},
		func(barcode string, rng config.CellRange) {
			// Актуализируем путь к БД (если WB ПВЗ открылся уже после запуска агента)
			currentDB := dbWatcher.GetDBPath()
			allocator.SetDBPath(currentDB)
			wbClient.SetDBPath(currentDB)

			modeName := "Приемка"
			if rng.IsTransfer {
				modeName = "Перенос"
			}
			log.Printf("[RangeMode] 🔍 Обработка товара (%s) для спец-диапазона %s: ШК=%s\n", modeName, rng.Name, barcode)

			pvzCtx, _ := wbClient.GetPVZContext()
			token := ""
			autoToken, err := wbtoken.ExtractTokenFromMemory(pvzCtx.PickpointID)
			if err == nil && autoToken != "" {
				token = autoToken
				log.Println("[RangeMode] 🔑 Свежий токен получен из памяти WB_PVZ.exe")
			} else {
				token = strings.TrimSpace(cfg.WBAuthToken)
			}

			if token == "" {
				log.Println("⚠️ [RangeMode] Токен авторизации WB не найден в памяти WB_PVZ.exe и не задан в панели управления")
				voice.Speak("Внимание! Откройте приложение ВБ ПВЗ или укажите токен в панели управления")
				return
			}

			if rng.IsTransfer {
				allocResult, err := allocator.FindOrAllocateTransferCell(barcode, rng)
				if err != nil {
					log.Printf("⚠️ [RangeMode:Transfer] Отклонено: %v (ШК: %s)\n", err, barcode)
					voice.Speak(err.Error())
					return
				}

				req := wbapi.ChangeCellRequest{
					BuyerSID: allocResult.BuyerSID,
					Cell:     allocResult.TargetCell,
					Goods: []wbapi.ChangeCellItem{
						{
							ItemUID:      allocResult.ItemUID,
							SearchBase64: allocResult.SearchBase64,
						},
					},
				}

				wbResp, err := wbClient.ChangeCellManually(token, req)
				if err != nil {
					log.Printf("❌ [RangeMode:Transfer] Ошибка сервера WB при переносе: %v\n", err)
					if errors.Is(err, wbapi.ErrUnauthorized) {
						voice.Speak("Ошибка авторизации. Обновите токен в панели управления")
					} else {
						voice.Speak("Ошибка сервера при переносе товара")
					}
					return
				}

				allocator.RecordTransferSuccess(allocResult.BuyerID, allocResult.BuyerSID, allocResult.TargetCell)

				log.Printf("🎉 [RangeMode:Transfer] Товар [%s] перенесен в ячейку %d (товаров: %d)\n",
					allocResult.ItemUID, allocResult.TargetCell, len(wbResp.GoodsChangedCell))

				voice.Speak(fmt.Sprintf("Перенесено, ячейка %d", allocResult.TargetCell))

				item := watcher.AcceptedItem{
					UID:         allocResult.ItemUID,
					Cell:        fmt.Sprintf("%d", allocResult.TargetCell),
					Barcode:     allocResult.Barcode,
					ScannedCode: barcode,
					ItemTitle:   allocResult.ItemTitle,
					AcceptedAt:  time.Now(),
					Printed:     true,
				}
				printItem(item, "ПЕРЕНОС ЯЧЕЙКИ")
			} else {
				allocResult, err := allocator.FindOrAllocateCell(barcode, rng)
				if err != nil {
					log.Printf("⚠️ [RangeMode:Accept] Отклонено: %v (ШК: %s)\n", err, barcode)
					voice.Speak(err.Error())
					return
				}

				req := wbapi.AcceptRequest{
					Cell:          allocResult.TargetCell,
					ItemUID:       allocResult.ItemUID,
					Manual:        false,
					Reaccepted:    allocResult.Reaccepted,
					SearchBase64:  allocResult.SearchBase64,
					UnixTimestamp: time.Now().UnixMilli(),
					IsDBS:         false,
				}

				wbResp, err := wbClient.AcceptGoods(token, req)
				if err != nil {
					log.Printf("❌ [RangeMode:Accept] Ошибка сервера WB: %v\n", err)
					if errors.Is(err, wbapi.ErrUnauthorized) {
						voice.Speak("Ошибка авторизации. Обновите токен в панели управления")
					} else {
						voice.Speak("Ошибка сервера при приемке товара")
					}
					return
				}

				confirmedCell := allocResult.TargetCell
				if wbResp != nil && wbResp.Data.Cell > 0 {
					confirmedCell = wbResp.Data.Cell
				}

				log.Printf("🎉 [RangeMode:Accept] Товар [%s] подтвержден сервером WB в ячейку %d!\n", allocResult.ItemUID, confirmedCell)
				voice.Speak(fmt.Sprintf("Ячейка %d", confirmedCell))

				item := watcher.AcceptedItem{
					UID:         allocResult.ItemUID,
					Cell:        fmt.Sprintf("%d", confirmedCell),
					Barcode:     allocResult.Barcode,
					ScannedCode: barcode,
					ItemTitle:   allocResult.ItemTitle,
					AcceptedAt:  time.Now(),
					Printed:     true,
				}
				printItem(item, "СПЕЦ-ДИАПАЗОН")
			}
		},
	)

	scannerHook.Start()
	defer scannerHook.Stop()

	// 7. Создание веб-сервера интерфейса
	srv = server.NewServer(&cfg, dbWatcher, scannerHook, wbClient)

	var sysTray *tray.Tray
	var shutdownOnce sync.Once
	shutdown := func() {
		shutdownOnce.Do(func() {
			log.Println("Завершение работы агента WB ПВЗ...")
			if sysTray != nil {
				sysTray.Stop()
			}
			dbWatcher.Stop()
			scannerHook.Stop()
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

	// 8. Запуск иконки в системном трее Windows (работает на Windows 10 и Windows 11)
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
			sysTray.ShowBalloon("WB ПВЗ Стикеры", "Автопечать при приемке "+state)
		},
		OnTestPrint: func() {
			if err := srv.PrintTest(); err != nil {
				log.Printf("[Tray] ❌ Ошибка пробной печати: %v\n", err)
				sysTray.ShowBalloon("Ошибка печати", err.Error())
			} else {
				sysTray.ShowBalloon("WB ПВЗ Стикеры", "Тестовая этикетка отправлена на принтер")
			}
		},
		OnToggleStartup: func() {
			next := !autostart.IsEnabled()
			if err := autostart.Set(next); err != nil {
				log.Printf("[Tray] ❌ Ошибка настройки автозагрузки: %v\n", err)
			} else if next {
				sysTray.ShowBalloon("WB ПВЗ Стикеры", "Автозагрузка с Windows включена")
			} else {
				sysTray.ShowBalloon("WB ПВЗ Стикеры", "Автозагрузка с Windows отключена")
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
			sysTray.ShowBalloon("WB ПВЗ Стикеры запущен", "Агент работает в фоновом режиме в трее Windows.")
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
