package strategy

import (
	"encoding/json"
	"os"
	"sync"
	"time"
)

const (
	positionsFile      = "positions.json"
	pushedEntriesFile  = "data/pushed_entries.json"
	lastSignalTimeFile = "data/last_signal_time.json"
)

type positionsSnapshot struct {
	Long  map[string]*Position `json:"long"`
	Short map[string]*Position `json:"short"`
}

func (p *PositionStore) Save() error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	data, err := json.MarshalIndent(positionsSnapshot{
		Long:  p.long,
		Short: p.short,
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(positionsFile, data, 0644)
}

func (p *PositionStore) Load() error {
	data, err := os.ReadFile(positionsFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var snap positionsSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if snap.Long != nil {
		p.long = snap.Long
	} else {
		p.long = make(map[string]*Position)
	}
	if snap.Short != nil {
		p.short = snap.Short
	} else {
		p.short = make(map[string]*Position)
	}
	return nil
}

// PushedEntries 记录已推送的开仓，用于平仓必推逻辑
type PushedEntries struct {
	mu    sync.RWMutex
	Long  map[string]bool `json:"long"`
	Short map[string]bool `json:"short"`
}

func NewPushedEntries() *PushedEntries {
	return &PushedEntries{
		Long:  make(map[string]bool),
		Short: make(map[string]bool),
	}
}

type pushedEntriesSnapshot struct {
	Long  map[string]bool `json:"long"`
	Short map[string]bool `json:"short"`
}

func (p *PushedEntries) Load() error {
	data, err := os.ReadFile(pushedEntriesFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var snap pushedEntriesSnapshot
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if snap.Long != nil {
		p.Long = snap.Long
	} else {
		p.Long = make(map[string]bool)
	}
	if snap.Short != nil {
		p.Short = snap.Short
	} else {
		p.Short = make(map[string]bool)
	}
	return nil
}

func (p *PushedEntries) Save() error {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if err := os.MkdirAll("data", 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(pushedEntriesSnapshot{
		Long:  p.Long,
		Short: p.Short,
	}, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(pushedEntriesFile, data, 0644)
}

func (p *PushedEntries) GetLong(symbol string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.Long[symbol]
}

func (p *PushedEntries) GetShort(symbol string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.Short[symbol]
}

func (p *PushedEntries) SetLong(symbol string, pushed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pushed {
		p.Long[symbol] = true
	} else {
		delete(p.Long, symbol)
	}
}

func (p *PushedEntries) SetShort(symbol string, pushed bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pushed {
		p.Short[symbol] = true
	} else {
		delete(p.Short, symbol)
	}
}

// LastSignalState 记录最后一次出信号对应的 K 线时间（有信号才推送、才更新；新信号对应新 bar，时间会变）
type LastSignalState struct {
	mu       sync.Mutex
	At       time.Time
	lastFile string
}

func NewLastSignalState() *LastSignalState {
	return &LastSignalState{lastFile: lastSignalTimeFile}
}

func (s *LastSignalState) Load() (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	data, err := os.ReadFile(s.lastFile)
	if err != nil {
		if os.IsNotExist(err) {
			return time.Time{}, nil
		}
		return time.Time{}, err
	}
	var v struct {
		At string `json:"at"`
	}
	if err := json.Unmarshal(data, &v); err != nil {
		return time.Time{}, nil
	}
	if v.At != "" {
		if t, err := time.Parse(time.RFC3339, v.At); err == nil {
			s.At = t
			return t, nil
		}
	}
	return time.Time{}, nil
}

func (s *LastSignalState) Save(t time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.At = t
	if err := os.MkdirAll("data", 0755); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(struct{ At string }{t.Format(time.RFC3339)}, "", "  ")
	return os.WriteFile(s.lastFile, data, 0644)
}
