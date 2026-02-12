package storage

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"github.com/dfun_signal/internal/binance"
)

const (
	DefaultKlineStoreDir = "data/klines"
	DefaultKlineMaxBars  = 2000
	KlineSimBars         = 1440
)

type KlineFetcher interface {
	GetKlines(symbol, interval string, limit int) ([]binance.Kline, error)
	GetKlinesWithStartTime(symbol, interval string, startTime int64, limit int) ([]binance.Kline, error)
}

type KlineStore struct {
	dir      string
	maxBars  int
	symbolMu sync.Map // key: "symbol_tf" -> *sync.Mutex，按币种+周期加锁，不同币种可并发
}

func NewKlineStore(dir string, maxBars int) *KlineStore {
	if dir == "" {
		dir = DefaultKlineStoreDir
	}
	if maxBars <= 0 {
		maxBars = DefaultKlineMaxBars
	}
	return &KlineStore{dir: dir, maxBars: maxBars}
}

func (s *KlineStore) filePath(symbol, tf string) string {
	return filepath.Join(s.dir, symbol+"_"+tf+".json")
}

func (s *KlineStore) load(symbol, tf string) ([]binance.Kline, error) {
	data, err := os.ReadFile(s.filePath(symbol, tf))
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var klines []binance.Kline
	if err := json.Unmarshal(data, &klines); err != nil {
		return nil, err
	}
	return klines, nil
}

func (s *KlineStore) save(symbol, tf string, klines []binance.Kline) error {
	if err := os.MkdirAll(s.dir, 0755); err != nil {
		return err
	}
	data, err := json.Marshal(klines)
	if err != nil {
		return err
	}
	return os.WriteFile(s.filePath(symbol, tf), data, 0644)
}

// LoadOrFetchKlines 优先从本地加载，不足时全量拉取，有数据时增量拉取，保证至少 minBars 根
// 按 symbol_tf 加锁，不同币种可并发拉取
func (s *KlineStore) LoadOrFetchKlines(symbol, tf string, minBars int, client KlineFetcher) ([]binance.Kline, error) {
	key := symbol + "_" + tf
	v, _ := s.symbolMu.LoadOrStore(key, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()

	stored, err := s.load(symbol, tf)
	if err != nil {
		return nil, err
	}

	if len(stored) < minBars {
		// 全量拉取
		log.Printf("  [API] %s 全量拉取 %d 根...", symbol, minBars)
		fetched, err := client.GetKlines(symbol, tf, minBars)
		if err != nil {
			return nil, err
		}
		if len(fetched) < minBars {
			return fetched, nil
		}
		_ = s.save(symbol, tf, fetched)
		return fetched, nil
	}

	// 增量：若最后 bar 距现在不足 2 小时，认为数据较新，直接返回（省 184 次 API）
	last := stored[len(stored)-1]
	if time.Since(time.UnixMilli(last.CloseTime)) < 2*time.Hour {
		return stored, nil
	}
	startTime := last.CloseTime + 1
	log.Printf("  [API] %s 增量拉取...", symbol)
	fetched, err := client.GetKlinesWithStartTime(symbol, tf, startTime, 100)
	if err != nil {
		return stored, nil
	}
	if len(fetched) == 0 {
		return stored, nil
	}

	// 合并去重（按 OpenTime）
	byOpen := make(map[int64]binance.Kline)
	for _, k := range stored {
		byOpen[k.OpenTime] = k
	}
	for _, k := range fetched {
		byOpen[k.OpenTime] = k
	}
	merged := make([]binance.Kline, 0, len(byOpen))
	for _, k := range byOpen {
		merged = append(merged, k)
	}
	sort.Slice(merged, func(i, j int) bool { return merged[i].OpenTime < merged[j].OpenTime })

	if len(merged) > s.maxBars {
		merged = merged[len(merged)-s.maxBars:]
	}

	_ = s.save(symbol, tf, merged)
	return merged, nil
}
