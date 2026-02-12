package trading

import (
	"encoding/json"
	"log"
	"math"
	"os"
	"sync"
	"time"

	"github.com/dfun_signal/internal/binance"
)

const positionsFile = "data/positions.json"

// TrackedPosition 监控跟踪的持仓（用于 15% 跟踪止盈）
type TrackedPosition struct {
	Symbol      string    `json:"symbol"`
	Direction   string    `json:"direction"` // "long" or "short"
	EntryTime   time.Time `json:"entryTime"`
	EntryPrice  float64   `json:"entryPrice"`
	AccountID   string    `json:"accountId,omitempty"` // 所属账号
}

// positionsFileFormat 文件存储格式：按账号分开
type positionsFileFormat struct {
	Accounts map[string]map[string]*TrackedPosition `json:"accounts"` // accountID -> symbol -> position
}

// PositionStore 托管开仓记录，按账号分开（不同账号点位不同）
type PositionStore struct {
	mu   sync.RWMutex
	data map[string]map[string]*TrackedPosition // accountID -> symbol -> position
}

// NewPositionStore 创建
func NewPositionStore() *PositionStore {
	return &PositionStore{data: make(map[string]map[string]*TrackedPosition)}
}

func (s *PositionStore) accountMap(accountID string) map[string]*TrackedPosition {
	if s.data[accountID] == nil {
		s.data[accountID] = make(map[string]*TrackedPosition)
	}
	return s.data[accountID]
}

// AddLong 记录开多仓（多底仓时调用）
func (s *PositionStore) AddLong(accountID, symbol string, entryPrice float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.accountMap(accountID)
	m[symbol] = &TrackedPosition{
		Symbol:     symbol,
		Direction:  "long",
		EntryTime:  time.Now(),
		EntryPrice: entryPrice,
		AccountID:  accountID,
	}
	log.Printf("[持仓] %s 新增多仓 %s 开仓价=%.4f 开仓时间=%s", accountID, symbol, entryPrice, time.Now().Format("01-02 15:04"))
}

// AddShort 记录开空仓（空底仓时调用）
func (s *PositionStore) AddShort(accountID, symbol string, entryPrice float64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.accountMap(accountID)
	m[symbol] = &TrackedPosition{
		Symbol:     symbol,
		Direction:  "short",
		EntryTime:  time.Now(),
		EntryPrice: entryPrice,
		AccountID:  accountID,
	}
	log.Printf("[持仓] %s 新增空仓 %s 开仓价=%.4f 开仓时间=%s", accountID, symbol, entryPrice, time.Now().Format("01-02 15:04"))
}

// Remove 移除（平仓时调用）
func (s *PositionStore) Remove(accountID, symbol string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if m := s.data[accountID]; m != nil {
		delete(m, symbol)
		log.Printf("[持仓] %s 移除 %s", accountID, symbol)
	}
}

// GetLongSymbols 返回指定账号下所有跟踪中的多仓 symbol
func (s *PositionStore) GetLongSymbols(accountID string) []string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []string
	for sym, p := range s.accountMap(accountID) {
		if p != nil && p.Direction == "long" {
			out = append(out, sym)
		}
	}
	return out
}

// Get 获取指定账号、symbol 的跟踪记录
func (s *PositionStore) Get(accountID, symbol string) *TrackedPosition {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if m := s.data[accountID]; m != nil {
		return m[symbol]
	}
	return nil
}

// SyncFromBinance 从币安同步已有持仓到 store，仅追加本账号当前没有的持仓
// 用于启动时：合约账户已有持仓但 store 无记录时，纳入监控
func (s *PositionStore) SyncFromBinance(accountID string, tc *binance.TradingClient) error {
	risks, err := tc.GetPositionRisk()
	if err != nil {
		return err
	}
	// 统计币安有仓位的数量
	var withSize int
	for _, r := range risks {
		if math.Abs(r.Size) > 0.0001 {
			withSize++
		}
	}
	log.Printf("[同步] 币安返回 %d 个持仓 (有仓位 %d 个)", len(risks), withSize)

	s.mu.Lock()
	defer s.mu.Unlock()
	added := 0
	skipped := 0
	for _, r := range risks {
		if math.Abs(r.Size) < 0.0001 {
			continue
		}
		dir := "long"
		if r.PositionSide == "SHORT" || (r.PositionSide == "" && r.Size < 0) || (r.PositionSide == "BOTH" && r.Size < 0) {
			dir = "short"
		}
		m := s.accountMap(accountID)
		if m[r.Symbol] != nil {
			skipped++
			log.Printf("[同步] %s %s %s 已在 store 中，跳过 (store开仓价=%.4f)", accountID, r.Symbol, dir, m[r.Symbol].EntryPrice)
			continue
		}
		entryTime := time.Now().Add(-24 * time.Hour)
		if r.UpdateTime > 0 {
			entryTime = time.UnixMilli(r.UpdateTime)
		}
		entryPrice := r.EntryPrice
		if entryPrice <= 0 {
			entryPrice, _ = tc.GetPrice(r.Symbol)
		}
		m[r.Symbol] = &TrackedPosition{
			Symbol:     r.Symbol,
			Direction:  dir,
			EntryTime:  entryTime,
			EntryPrice: entryPrice,
			AccountID:  accountID,
		}
		added++
		log.Printf("[同步] %s 新增 %s %s | 币安开仓价=%.4f updateTime=%d 开仓时间=%s",
			accountID, r.Symbol, dir, entryPrice, r.UpdateTime, entryTime.Format("2006-01-02 15:04"))
	}
	log.Printf("[同步] 完成: 新增 %d 个纳入监控, 已存在跳过 %d 个", added, skipped)
	return nil
}

// Load 从文件加载（兼容旧格式 list 自动迁移为 accountID=default）
func (s *PositionStore) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, err := os.ReadFile(positionsFile)
	if err != nil {
		if os.IsNotExist(err) {
			log.Printf("[持仓] positions.json 不存在，跳过加载")
			return nil
		}
		return err
	}
	s.data = make(map[string]map[string]*TrackedPosition)
	// 尝试新格式
	var file positionsFileFormat
	if err := json.Unmarshal(body, &file); err == nil && file.Accounts != nil {
		for acc, m := range file.Accounts {
			s.data[acc] = make(map[string]*TrackedPosition)
			for sym, p := range m {
				if p != nil && p.Symbol != "" {
					s.data[acc][sym] = p
				}
			}
		}
		s.logSummaryLocked()
		return nil
	}
	// 兼容旧格式 [{"symbol":"X",...}]
	var list []*TrackedPosition
	if err := json.Unmarshal(body, &list); err == nil {
		m := s.accountMap("default")
		for _, p := range list {
			if p != nil && p.Symbol != "" {
				m[p.Symbol] = p
			}
		}
		log.Printf("[持仓] 已从旧格式迁移，default 账号 %d 个持仓", len(m))
	}
	s.logSummaryLocked()
	return nil
}

// logSummaryLocked 打印持仓摘要（调用方需已持锁）
func (s *PositionStore) logSummaryLocked() {
	total := 0
	for acc, m := range s.data {
		for sym, p := range m {
			if p != nil {
				total++
				log.Printf("[持仓] %s | %s %s | 开仓价=%.4f 开仓时间=%s", acc, sym, p.Direction, p.EntryPrice, p.EntryTime.Format("2006-01-02 15:04"))
			}
		}
	}
	log.Printf("[持仓] 加载完成: %d 个账号 共 %d 个持仓", len(s.data), total)
}

// LogSummary 打印当前持仓摘要（供启动后、同步后调用）
func (s *PositionStore) LogSummary(accountID string) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	m := s.data[accountID]
	if m == nil {
		log.Printf("[持仓] %s 账号暂无持仓", accountID)
		return
	}
	longs := 0
	for sym, p := range m {
		if p != nil {
			if p.Direction == "long" {
				longs++
			}
			log.Printf("[持仓] %s %s %s 开仓=%.4f 时间=%s", accountID, sym, p.Direction, p.EntryPrice, p.EntryTime.Format("01-02 15:04"))
		}
	}
	log.Printf("[持仓] %s 共 %d 个 (多仓 %d 个参与止盈监控)", accountID, len(m), longs)
}

// Save 保存到文件
func (s *PositionStore) Save() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	total := 0
	for _, m := range s.data {
		total += len(m)
	}
	if err := os.MkdirAll("data", 0755); err != nil {
		return err
	}
	file := positionsFileFormat{Accounts: s.data}
	body, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return err
	}
	err = os.WriteFile(positionsFile, body, 0644)
	if err == nil && total > 0 {
		log.Printf("[持仓] 已保存 %d 个账号 共 %d 个持仓到 %s", len(s.data), total, positionsFile)
	}
	return err
}
