package server

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"log"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
	"wb_stickers/pkg/autostart"
	"wb_stickers/pkg/config"
	"wb_stickers/pkg/label"
	"wb_stickers/pkg/logger"
	"wb_stickers/pkg/printer"
	"wb_stickers/pkg/tray"
	"wb_stickers/pkg/watcher"
)

//go:embed index.html
var indexHTML []byte

const AppVersion = "2.1.0"

type Server struct {
	cfg        *config.Config
	watcher    *watcher.Watcher
	history    []watcher.AcceptedItem
	historyMu  sync.RWMutex
	printCount int
	countMu    sync.Mutex
	onShutdown func()
	onReady    func(port int)
	iconPNG    []byte
}

func NewServer(cfg *config.Config, w *watcher.Watcher) *Server {
	return &Server{
		cfg:     cfg,
		watcher: w,
		history: make([]watcher.AcceptedItem, 0),
		iconPNG: tray.GenerateIconPNG(),
	}
}

func (s *Server) SetOnShutdown(fn func()) {
	s.onShutdown = fn
}

func (s *Server) SetOnReady(fn func(port int)) {
	s.onReady = fn
}

func (s *Server) PrintTest() error {
	testItem := watcher.AcceptedItem{
		UID:         fmt.Sprintf("test-%d", time.Now().Unix()),
		Cell:        "82",
		Barcode:     "2048661157655",
		ScannedCode: "57391629401",
		ItemTitle:   fmt.Sprintf("Пробная печать (%s мм)", s.cfg.LabelSize),
		AcceptedAt:  time.Now(),
		Printed:     true,
	}
	if err := s.PrintItem(testItem); err != nil {
		return err
	}
	s.AddHistory(testItem)
	return nil
}

func (s *Server) AddHistory(item watcher.AcceptedItem) {
	s.historyMu.Lock()
	defer s.historyMu.Unlock()

	s.history = append([]watcher.AcceptedItem{item}, s.history...)
	if len(s.history) > 100 {
		s.history = s.history[:100]
	}

	s.countMu.Lock()
	s.printCount++
	s.countMu.Unlock()
}

func (s *Server) PrintItem(item watcher.AcceptedItem) error {
	img, err := label.RenderLabel(label.LabelData{
		Cell:               item.Cell,
		Barcode:            item.Barcode,
		ScannedCode:        item.ScannedCode,
		EncodedScannedCode: item.EncodedScannedCode,
		ItemTitle:          item.ItemTitle,
		AcceptedAt:         item.AcceptedAt,
		LabelSize:          s.cfg.LabelSize,
	})
	if err != nil {
		return fmt.Errorf("render error: %w", err)
	}

	tsplData := label.ToTSPLBitmap(img)
	docTitle := fmt.Sprintf("WB_Cell_%s", item.Cell)
	return printer.SendRawBytes(s.cfg.PrinterName, docTitle, tsplData)
}

func (s *Server) Start() error {
	mux := http.NewServeMux()

	mux.HandleFunc("/", s.handleIndex)
	mux.HandleFunc("/favicon.ico", s.handleIcon)
	mux.HandleFunc("/icon.png", s.handleIcon)
	mux.HandleFunc("/api/status", s.handleStatus)
	mux.HandleFunc("/api/history", s.handleHistory)
	mux.HandleFunc("/api/printers", s.handlePrinters)
	mux.HandleFunc("/api/test", s.handleTestPrint)
	mux.HandleFunc("/api/print", s.handleManualPrint)
	mux.HandleFunc("/api/reprint", s.handleReprint)
	mux.HandleFunc("/api/toggle_auto", s.handleToggleAuto)
	mux.HandleFunc("/api/save_printer", s.handleSavePrinter)
	mux.HandleFunc("/api/save_label_size", s.handleSaveLabelSize)
	mux.HandleFunc("/api/preview", s.handlePreview)
	mux.HandleFunc("/api/autostart", s.handleAutostart)
	mux.HandleFunc("/api/logs", s.handleLogs)
	mux.HandleFunc("/api/logs/clear", s.handleClearLogs)
	mux.HandleFunc("/api/shutdown", s.handleShutdown)

	startPort := s.cfg.WebPort
	if startPort <= 0 {
		startPort = 18888
	}

	var listener net.Listener
	var err error
	actualPort := startPort

	for p := startPort; p < startPort+20; p++ {
		addr := fmt.Sprintf("127.0.0.1:%d", p)
		listener, err = net.Listen("tcp", addr)
		if err == nil {
			actualPort = p
			break
		}
	}

	if listener == nil {
		return fmt.Errorf("could not bind to any port from %d to %d: %w", startPort, startPort+20, err)
	}

	s.cfg.WebPort = actualPort
	addr := fmt.Sprintf("http://127.0.0.1:%d", actualPort)
	log.Printf("[Server] 🌐 Интерфейс управления запущен: %s\n", addr)
	if s.onReady != nil {
		go s.onReady(actualPort)
	}
	return http.Serve(listener, mux)
}

func (s *Server) handleIcon(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Write(s.iconPNG)
}

func (s *Server) handleAutostart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", 405)
		return
	}
	var req struct {
		Enabled bool `json:"enabled"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if err := autostart.Set(req.Enabled); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	state := autostart.IsEnabled()
	log.Printf("[System] 🚀 Автозагрузка с Windows: %v\n", state)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"success":   true,
		"autostart": state,
	})
}

func (s *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"lines": logger.Global.Lines(),
	})
}

func (s *Server) handleClearLogs(w http.ResponseWriter, r *http.Request) {
	logger.Global.Clear()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

func (s *Server) handleShutdown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", 405)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
	if s.onShutdown != nil {
		go func() {
			time.Sleep(150 * time.Millisecond)
			s.onShutdown()
		}()
	}
}

func (s *Server) handleIndex(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Write(indexHTML)
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	s.countMu.Lock()
	cnt := s.printCount
	s.countMu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"watcher_status": s.watcher.GetStatus(),
		"db_path":        s.watcher.GetDBPath(),
		"printer_name":   s.cfg.PrinterName,
		"label_size":     s.cfg.LabelSize,
		"auto_print":     s.cfg.AutoPrint,
		"printed_count":  cnt,
		"web_port":       s.cfg.WebPort,
		"autostart":      autostart.IsEnabled(),
		"data_dir":       config.GetDataDir(),
		"version":        AppVersion,
	})
}

func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	s.historyMu.RLock()
	defer s.historyMu.RUnlock()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s.history)
}

func (s *Server) handlePrinters(w http.ResponseWriter, r *http.Request) {
	printers := printer.ListInstalledPrinters()
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(printers)
}

func (s *Server) handleTestPrint(w http.ResponseWriter, r *http.Request) {
	testItem := watcher.AcceptedItem{
		UID:         fmt.Sprintf("test-%d", time.Now().Unix()),
		Cell:        "82",
		Barcode:     "2048661157655",
		ScannedCode: "57391629401",
		ItemTitle:   fmt.Sprintf("Пробная печать (%s мм)", s.cfg.LabelSize),
		AcceptedAt:  time.Now(),
		Printed:     true,
	}

	err := s.PrintItem(testItem)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	s.AddHistory(testItem)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

func (s *Server) handleManualPrint(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", 405)
		return
	}

	var req struct {
		Cell        string `json:"cell"`
		Barcode     string `json:"barcode"`
		ScannedCode string `json:"scanned_code"`
		ItemTitle   string `json:"item_title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	if req.Cell == "" {
		req.Cell = "БЕЗ МЕСТА"
	}

	item := watcher.AcceptedItem{
		UID:         fmt.Sprintf("manual-%d", time.Now().UnixNano()),
		Cell:        req.Cell,
		Barcode:     req.Barcode,
		ScannedCode: req.ScannedCode,
		ItemTitle:   req.ItemTitle,
		AcceptedAt:  time.Now(),
		Printed:     true,
	}

	if err := s.PrintItem(item); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	s.AddHistory(item)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

func (s *Server) handleReprint(w http.ResponseWriter, r *http.Request) {
	var req struct {
		UID string `json:"uid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	s.historyMu.RLock()
	var found *watcher.AcceptedItem
	for _, it := range s.history {
		if it.UID == req.UID {
			itemCopy := it
			found = &itemCopy
			break
		}
	}
	s.historyMu.RUnlock()

	if found == nil {
		http.Error(w, "Item not found", 404)
		return
	}

	found.AcceptedAt = time.Now()
	if err := s.PrintItem(*found); err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	s.countMu.Lock()
	s.printCount++
	s.countMu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{"success": true})
}

func (s *Server) handleToggleAuto(w http.ResponseWriter, r *http.Request) {
	s.cfg.AutoPrint = !s.cfg.AutoPrint
	config.SaveConfig(*s.cfg)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"auto_print": s.cfg.AutoPrint,
	})
}

func (s *Server) handleSavePrinter(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PrinterName string `json:"printer_name"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	s.cfg.PrinterName = req.PrinterName
	config.SaveConfig(*s.cfg)

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"printer_name": s.cfg.PrinterName,
	})
}

func (s *Server) handleSaveLabelSize(w http.ResponseWriter, r *http.Request) {
	var req struct {
		LabelSize string `json:"label_size"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), 400)
		return
	}

	size := strings.TrimSpace(req.LabelSize)
	if size == "40x30" || size == "58x40" {
		s.cfg.LabelSize = size
		config.SaveConfig(*s.cfg)
		log.Printf("[Config] 📐 Размер этикетки установлен: %s мм\n", size)
	}

	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]interface{}{
		"label_size": s.cfg.LabelSize,
	})
}

func (s *Server) handlePreview(w http.ResponseWriter, r *http.Request) {
	cell := r.URL.Query().Get("cell")
	if cell == "" {
		cell = "82"
	}
	size := r.URL.Query().Get("size")
	if size == "" {
		size = s.cfg.LabelSize
	}

	img, err := label.RenderLabel(label.LabelData{
		Cell:       cell,
		AcceptedAt: time.Now(),
		LabelSize:  size,
	})
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	pngBytes, err := label.ToPNG(img)
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}

	w.Header().Set("Content-Type", "image/png")
	w.Write(pngBytes)
}
