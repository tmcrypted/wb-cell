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
	"wb_stickers/pkg/config"
	"wb_stickers/pkg/printer"
	"wb_stickers/pkg/scanner"
	"wb_stickers/pkg/server"
	"wb_stickers/pkg/storage"
	"wb_stickers/pkg/voice"
	"wb_stickers/pkg/watcher"
	"wb_stickers/pkg/wbapi"
	"wb_stickers/pkg/wbtoken"
)

func main() {
	fmt.Println("==============================================================")
	fmt.Println("  📦 WB ПВЗ — Агент автопечати этикеток и спец-диапазонов ячеек")
	fmt.Println("  Принтер: Xprinter XP-365B (TSPL RAW Spooler)")
	fmt.Println("  Размеры: 58х40 мм / 40х30 мм (термолента)")
	fmt.Println("  Спец-диапазоны: Умное размещение обуви (600–699 столбиком)")
	fmt.Println("  Голосовое оповещение: Windows SAPI (оффлайн)")
	fmt.Println("  База истории: scans_history.db (сохранение QR и ШК)")
	fmt.Println("  Разработано на Go (Windows x64)")
	fmt.Println("==============================================================")

	// 1. Загрузка конфигурации
	cfg := config.LoadConfig()

	// Автоматический поиск лучшего термопринтера среди установленных в Windows
	bestPrinter, availablePrinters := printer.DetectBestPrinter(cfg.PrinterName)
	if bestPrinter != "" && bestPrinter != cfg.PrinterName {
		log.Printf("[Printer] 🔄 Обнаружен термопринтер: '%s' (в конфиге был '%s'). Сохраняем...\n", bestPrinter, cfg.PrinterName)
		cfg.PrinterName = bestPrinter
		_ = config.SaveConfig(cfg)
	}
	log.Printf("[Printer] 🖨️ Активный принтер для этикеток: '%s' (всего в системе: %d)\n", cfg.PrinterName, len(availablePrinters))
	log.Printf("[Config] Размер этикетки: %s мм, Автопечать: %v, Начальный порт: %d\n", cfg.LabelSize, cfg.AutoPrint, cfg.WebPort)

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
		// Сохраняем в локальную базу scans_history.db связку: скрытый QR, ШК, скан-код, ячейка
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
			log.Printf("✅ [%s] Стикер ячейки [%s] успешно напечатан на %s! (QR: %s, ШК: %s)\n",
				source, item.Cell, cfg.PrinterName, item.EncodedScannedCode, item.Barcode)
		}

		srv.AddHistory(item)
	}

	// 3. Функция обратного вызова от Watcher (при обычной приемке через родное приложение WB)
	onItemAccepted := func(item watcher.AcceptedItem) {
		printItem(item, "БАЗА WB")
	}

	// 4. Создание модуля слежения за базой данных WB ПВЗ
	dbWatcher := watcher.NewWatcher(cfg.CustomDBPath, cfg.PollInterval, onItemAccepted)
	dbWatcher.Start()
	defer dbWatcher.Stop()

	// 5. Инициализация модуля умного распределения спец-диапазонов и клиента WB API
	allocator := allocation.NewAllocator(dbWatcher.GetDBPath())
	wbClient := wbapi.NewClient(dbWatcher.GetDBPath())

	// 6. Обработчик аппаратного сканера ШК (клавиатурный перехват в обычном режиме)
	// Обычная приемка обслуживается dbWatcher (при вставке новой строки в БД WB).
	// На выдаче клиенту товары НЕ печатаются!
	onScan := func(scannedCode string) {
		log.Printf("⚡ [СКАНЕР] Отсканирован код: %s\n", scannedCode)
	}

	scannerHook := scanner.NewScannerListener(onScan)
	scannerHook.SetRangeConfig(cfg.Ranges)

	// Настройка коллбеков спец-диапазонов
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
			modeName := "Приемка"
			if rng.IsTransfer {
				modeName = "Перенос"
			}
			log.Printf("[RangeMode] 🔍 Обработка товара (%s) для спец-диапазона %s: ШК=%s\n", modeName, rng.Name, barcode)

			// 1. Получаем свежий токен авторизации (авто-извлечение из памяти WB_PVZ или ручной ввод)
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
				log.Println("⚠️ [RangeMode] Ошибка: токен авторизации WB не найден в памяти WB_PVZ.exe и не задан в веб-панели!")
				voice.Speak("Внимание! Откройте приложение ВБ ПВЗ или укажите токен в панели управления")
				return
			}

			if rng.IsTransfer {
				// ==========================================
				// РЕЖИМ ПЕРЕНОСА (СМЕНА ЯЧЕЙКИ УЖЕ ПРИНЯТОГО ТОВАРА)
				// ==========================================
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
						voice.Speak("Ошибка авторизации. Обновите токен в веб-панели")
					} else {
						voice.Speak("Ошибка сервера при переносе товара")
					}
					// СТРОГО: При ошибке сервера НЕ печатаем наклейку!
					return
				}

				// Фиксируем перенос в аллокаторе (запоминаем ячейку за покупателем)
				allocator.RecordTransferSuccess(allocResult.BuyerID, allocResult.BuyerSID, allocResult.TargetCell)

				log.Printf("🎉 [RangeMode:Transfer] Товар [%s] успешно перенесен сервером WB в ячейку %d! (Перенесено товаров: %d)\n",
					allocResult.ItemUID, allocResult.TargetCell, len(wbResp.GoodsChangedCell))

				// Голосовое подтверждение ячейки оператору
				voice.Speak(fmt.Sprintf("Перенесено, ячейка %d", allocResult.TargetCell))

				// Печать стикера с новым подтвержденным номером ячейки на Xprinter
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
				// ==========================================
				// РЕЖИМ ПЕРВИЧНОЙ ПРИЕМКИ ИЗ ДОСТАВКИ
				// ==========================================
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
						voice.Speak("Ошибка авторизации. Обновите токен в веб-панели")
					} else {
						voice.Speak("Ошибка сервера при приемке товара")
					}
					// СТРОГО: При ошибке сервера НЕ печатаем наклейку!
					return
				}

				confirmedCell := allocResult.TargetCell
				if wbResp != nil && wbResp.Data.Cell > 0 {
					confirmedCell = wbResp.Data.Cell
				}

				log.Printf("🎉 [RangeMode:Accept] Товар [%s] подтвержден сервером WB в ячейку %d!\n", allocResult.ItemUID, confirmedCell)

				// Голосовое подтверждение ячейки оператору
				voice.Speak(fmt.Sprintf("Ячейка %d", confirmedCell))

				// Печать стикера с номером ячейки на Xprinter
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

	// 7. Создание и запуск веб-сервера управления
	srv = server.NewServer(&cfg, dbWatcher, scannerHook, wbClient)

	// Перехват сигналов завершения (Ctrl+C)
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigChan
		log.Println("\nЗавершение работы агента WB ПВЗ...")
		dbWatcher.Stop()
		scannerHook.Stop()
		os.Exit(0)
	}()

	// Запуск веб-сервера
	if err := srv.Start(); err != nil {
		log.Fatalf("Ошибка веб-сервера: %v", err)
	}
}
