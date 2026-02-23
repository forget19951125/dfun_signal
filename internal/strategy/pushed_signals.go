package strategy

import (
	"encoding/json"
	"os"
	"strconv"
	"sync"
)

const pushedSignalsFile = "data/pushed_signals.json"

// PushedSignalsStore 记录已推送到 TG 的信号，防 02 分和 32 分重复推送同一 bar
// 键: symbol|type|timeMs，与 executed_store 格式一致
type PushedSignalsStore struct {
	mu   sync.RWMutex
	keys map[string]bool
}

// NewPushedSignalsStore 创建已推送信号存储
func NewPushedSignalsStore() *PushedSignalsStore {
	return &PushedSignalsStore{keys: make(map[string]bool)}
}

// PushedKey 生成去重键
func PushedKey(symbol string, signalType SignalType, timeMs int64) string {
	return symbol + "|" + string(signalType) + "|" + strconv.FormatInt(timeMs, 10)
}

// Has 是否已推送
func (s *PushedSignalsStore) Has(key string) bool {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.keys[key]
}

// Add 记录已推送
func (s *PushedSignalsStore) Add(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.keys[key] = true
}

// FilterNew 过滤出未推送过的信号
func (s *PushedSignalsStore) FilterNew(signals []*Signal) []*Signal {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []*Signal
	for _, sig := range signals {
		key := PushedKey(sig.Symbol, sig.Type, sig.Time.UnixMilli())
		if !s.keys[key] {
			out = append(out, sig)
		}
	}
	return out
}

// AddAll 批量记录已推送
func (s *PushedSignalsStore) AddAll(signals []*Signal) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, sig := range signals {
		key := PushedKey(sig.Symbol, sig.Type, sig.Time.UnixMilli())
		s.keys[key] = true
	}
}

// Load 从文件加载
func (s *PushedSignalsStore) Load() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	body, err := os.ReadFile(pushedSignalsFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var list []string
	if err := json.Unmarshal(body, &list); err != nil {
		return err
	}
	s.keys = make(map[string]bool)
	for _, k := range list {
		s.keys[k] = true
	}
	return nil
}

// Save 保存到文件
func (s *PushedSignalsStore) Save() error {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if err := os.MkdirAll("data", 0755); err != nil {
		return err
	}
	var list []string
	for k := range s.keys {
		list = append(list, k)
	}
	body, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(pushedSignalsFile, body, 0644)
}
