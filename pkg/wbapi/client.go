package wbapi

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"regexp"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

var (
	ErrUnauthorized = errors.New("WB auth token expired or invalid (HTTP 401)")
)

type PVZContext struct {
	Shard               string `json:"shard"`                  // e.g. "s51"
	UserID              int64  `json:"user_id"`                // e.g. 167302
	PickpointID         int64  `json:"pickpoint_id"`           // e.g. 164003
	PickpointExternalID int64  `json:"pickpoint_external_id"`  // e.g. 50216868
}

type AcceptRequest struct {
	Cell          int    `json:"cell"`
	ItemUID       string `json:"item_uid"`
	Manual        bool   `json:"manual"`
	Reaccepted    bool   `json:"reaccepted"`
	SearchBase64  string `json:"search_base64"`
	UnixTimestamp int64  `json:"unix_timestamp"`
	IsDBS         bool   `json:"is_dbs"`
}

type AcceptResponse struct {
	ActionCode interface{} `json:"action_code"`
	Data       struct {
		Cell    int    `json:"cell"`
		ItemUID string `json:"item_uid"`
		Buyer   struct {
			ID int64 `json:"id"`
		} `json:"buyer"`
	} `json:"data"`
}

type ChangeCellItem struct {
	ItemUID      string `json:"item_uid"`
	SearchBase64 string `json:"search_base64"`
}

type ChangeCellRequest struct {
	BuyerSID string           `json:"buyer_sid"`
	Cell     int              `json:"cell"`
	Goods    []ChangeCellItem `json:"goods"`
}

type ChangeCellResponse struct {
	GoodsChangedCell []string `json:"goods_changed_cell"`
}

type Client struct {
	httpClient *http.Client
	dbPath     string
}

func NewClient(dbPath string) *Client {
	return &Client{
		httpClient: &http.Client{
			Timeout: 10 * time.Second,
		},
		dbPath: dbPath,
	}
}

func (c *Client) SetDBPath(path string) {
	if path != "" {
		c.dbPath = path
	}
}

// GetPVZContext считывает настройки конкретного ПВЗ (шард, ID ПВЗ, ID сотрудника) из локальной БД
func (c *Client) GetPVZContext() (PVZContext, error) {
	ctx := PVZContext{
		Shard: "s51", // fallback по умолчанию
	}

	db, err := sql.Open("sqlite", c.dbPath)
	if err != nil {
		return ctx, fmt.Errorf("failed to open db: %w", err)
	}
	defer db.Close()

	// 1. Читаем shard
	var shardVal string
	if err := db.QueryRow("SELECT value FROM local_storage_table WHERE key = 'shard' LIMIT 1").Scan(&shardVal); err == nil {
		// "https://s-point.wb.ru/s51/" -> "s51"
		re := regexp.MustCompile(`s\d+`)
		if m := re.FindString(shardVal); m != "" {
			ctx.Shard = m
		}
	}
	if ctx.Shard == "" {
		var newShard string
		if err := db.QueryRow("SELECT value FROM local_storage_table WHERE key = 'new_shard' LIMIT 1").Scan(&newShard); err == nil {
			ctx.Shard = "s" + strings.TrimSpace(newShard)
		}
	}

	// 2. Читаем user_id
	var uidStr string
	if err := db.QueryRow("SELECT value FROM local_storage_table WHERE key = 'user_id' LIMIT 1").Scan(&uidStr); err == nil {
		fmt.Sscanf(strings.Trim(uidStr, `"`), "%d", &ctx.UserID)
	}

	// 3. Читаем pickPoint JSON
	var ppJSON string
	if err := db.QueryRow("SELECT value FROM local_storage_table WHERE key = 'pickPoint' LIMIT 1").Scan(&ppJSON); err == nil {
		ppClean := strings.Trim(ppJSON, `"`)
		ppClean = strings.ReplaceAll(ppClean, `\"`, `"`)
		var ppData struct {
			ID         int64 `json:"id"`
			ExternalID int64 `json:"external_id"`
		}
		if err := json.Unmarshal([]byte(ppClean), &ppData); err == nil {
			ctx.PickpointID = ppData.ID
			ctx.PickpointExternalID = ppData.ExternalID
		}
	}

	return ctx, nil
}

// AcceptGoods отправляет запрос на приемку / переприемку товара на сервер Wildberries
func (c *Client) AcceptGoods(token string, req AcceptRequest) (*AcceptResponse, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("токен авторизации WB пуст (укажите x-token в настройках)")
	}

	pvzCtx, err := c.GetPVZContext()
	if err != nil {
		log.Printf("[WB API] Предупреждение: не удалось получить параметры ПВЗ из БД: %v (используем значения по умолчанию)\n", err)
	}

	url := fmt.Sprintf("https://core-point.wb.ru/acceptance/%s/api/deprecated/goods/accept/new", pvzCtx.Shard)

	reqBytes, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("json marshal error: %w", err)
	}

	httpReq, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(reqBytes))
	if err != nil {
		return nil, fmt.Errorf("create request error: %w", err)
	}

	nowMs := time.Now().UnixMilli()
	httpReq.Header.Set("Accept", "application/json, text/plain, */*")
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "flutter desktop Windows 10 Home Single Language 10.0 (Build 22631) Dart")
	httpReq.Header.Set("x-app-type", "flutter_desktop")
	httpReq.Header.Set("x-app-version", "v1.10.0")
	httpReq.Header.Set("x-language", "ru")
	httpReq.Header.Set("timestamp", fmt.Sprintf("%d", nowMs))
	httpReq.Header.Set("x-token", token)

	if pvzCtx.PickpointID > 0 {
		httpReq.Header.Set("x-pickpoint-id", fmt.Sprintf("%d", pvzCtx.PickpointID))
	}
	if pvzCtx.PickpointExternalID > 0 {
		httpReq.Header.Set("x-pickpoint-external-id", fmt.Sprintf("%d", pvzCtx.PickpointExternalID))
	}
	if pvzCtx.UserID > 0 {
		httpReq.Header.Set("x-userid", fmt.Sprintf("%d", pvzCtx.UserID))
	}

	log.Printf("[WB API] 🚀 Отправка приемки: URL=%s | Шард=%s | Ячейка=%d | UID=%s | Reaccepted=%v\n",
		url, pvzCtx.Shard, req.Cell, req.ItemUID, req.Reaccepted)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("сетевая ошибка при отправке в WB: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, ErrUnauthorized
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("сервер WB вернул ошибку HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	var respData AcceptResponse
	if err := json.Unmarshal(respBody, &respData); err != nil {
		log.Printf("[WB API] Предупреждение: ошибка парсинга ответа: %v\n", err)
	}

	log.Printf("[WB API] ✅ Успешно принято сервером WB (HTTP 200 OK)! Подтвержденная ячейка: %d\n", respData.Data.Cell)
	return &respData, nil
}

// ChangeCellManually переносит уже принятый товар в новую ячейку (POST /acceptance/{shard}/api/v4/cell/set-manually)
func (c *Client) ChangeCellManually(token string, req ChangeCellRequest) (*ChangeCellResponse, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, fmt.Errorf("токен авторизации WB пуст (укажите x-token в настройках)")
	}

	pvzCtx, err := c.GetPVZContext()
	if err != nil {
		log.Printf("[WB API] Предупреждение: не удалось получить параметры ПВЗ из БД: %v\n", err)
	}

	url := fmt.Sprintf("https://core-point.wb.ru/acceptance/%s/api/v4/cell/set-manually", pvzCtx.Shard)

	reqBytes, err := json.Marshal(req)
	if err != nil {
		return nil, fmt.Errorf("json marshal error: %w", err)
	}

	httpReq, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(reqBytes))
	if err != nil {
		return nil, fmt.Errorf("create request error: %w", err)
	}

	nowMs := time.Now().UnixMilli()
	httpReq.Header.Set("Accept", "application/json, text/plain, */*")
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("User-Agent", "flutter desktop Windows 10 Home Single Language 10.0 (Build 22631) Dart")
	httpReq.Header.Set("x-app-type", "flutter_desktop")
	httpReq.Header.Set("x-app-version", "v1.10.0")
	httpReq.Header.Set("x-language", "ru")
	httpReq.Header.Set("timestamp", fmt.Sprintf("%d", nowMs))
	httpReq.Header.Set("x-token", token)

	if pvzCtx.PickpointID > 0 {
		httpReq.Header.Set("x-pickpoint-id", fmt.Sprintf("%d", pvzCtx.PickpointID))
	}
	if pvzCtx.PickpointExternalID > 0 {
		httpReq.Header.Set("x-pickpoint-external-id", fmt.Sprintf("%d", pvzCtx.PickpointExternalID))
	}
	if pvzCtx.UserID > 0 {
		httpReq.Header.Set("x-userid", fmt.Sprintf("%d", pvzCtx.UserID))
	}

	itemUIDs := make([]string, len(req.Goods))
	for i, g := range req.Goods {
		itemUIDs[i] = g.ItemUID
	}
	log.Printf("[WB API] 📦 Отправка переноса ячейки: URL=%s | Шард=%s | Целевая ячейка=%d | BuyerSID=%s | Товаров=%d (%v)\n",
		url, pvzCtx.Shard, req.Cell, req.BuyerSID, len(req.Goods), itemUIDs)

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("сетевая ошибка при переносе ячейки: %w", err)
	}
	defer resp.Body.Close()

	respBody, _ := io.ReadAll(resp.Body)

	if resp.StatusCode == http.StatusUnauthorized {
		return nil, ErrUnauthorized
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("сервер WB вернул ошибку HTTP %d: %s", resp.StatusCode, string(respBody))
	}

	var respData ChangeCellResponse
	if err := json.Unmarshal(respBody, &respData); err != nil {
		return nil, fmt.Errorf("ошибка разбора ответа сервера WB: %w (ответ: %s)", err, string(respBody))
	}

	if len(respData.GoodsChangedCell) == 0 {
		return nil, fmt.Errorf("сервер WB не подтвердил смену ячейки (список goods_changed_cell пуст)")
	}

	log.Printf("[WB API] ✅ Успешно перенесено сервером WB (HTTP 200 OK)! Перенесено товаров: %d в ячейку %d\n",
		len(respData.GoodsChangedCell), req.Cell)
	return &respData, nil
}
