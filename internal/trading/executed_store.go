package trading

import (
	"encoding/json"
	"os"
	"strconv"
	"sync"
)

const executedSignalsFile = "data/executed_signals.json"

// ExecutedStore 已执行信号去重存储（防重复开仓）
type ExecutedStore struct {
	mu   sync.RWMutex
	data map[string][]string // accountID -> []key
}

// NewExecutedStore 创建已执行信号存储
func NewExecutedStore() *ExecutedStore {
	return &ExecutedStore{data: make(map[string][]string)}
}

// Key 去重键：symbol|type|timeMs
func Key(symbol, signalType string, timeMs int64) string {
	return symbol + "|" + signalType + "|" + strconv.FormatInt(timeMs, 10)
}

// Has 是否已执行
func (s *ExecutedStore) Has(accountID, key string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, k := range s.data[accountID] {
		if k == key {
			return true
		}
	}
	return false
}

// Add 记录已执行
func (s *ExecutedStore) Add(accountID, key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	list := s.data[accountID]
	for _, k := range list {
		if k == key {
			s.mu.Unlock()
			return
		}
	}
	s.data[accountID] = append(list, key)
}

// Load 从文件加载
func (s *ExecutedStore) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, err := os.ReadFile(executedSignalsFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	return json.Unmarshal(body, &s.data)
}

// Save 保存到文件
func (s *ExecutedStore) Save() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := os.MkdirAll("data", 0755); err != nil {
		return err
	}
	body, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(executedSignalsFile, body, 0644)
}
