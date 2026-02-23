package strategy

import (
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/dfun_signal/internal/binance"
	"github.com/dfun_signal/internal/indicator"
)

// 策略参数，与 Pine Script 一致
const (
	DonchianLen   = 30
	ADXLimit      = 20
	EMATrendLen   = 200
	STFactorLong  = 3.0
	STFactorShort = 2.2
	PanicRSILimit = 20
	LongTrailPct  = 0.15 // 15% 回撤跟踪止盈，与 Pine 一致
	VolMAPeriod   = 50
	DMIPeriod     = 12 // 与 Pine ta.dmi(12, 12) 一致
	RSIPeriod     = 14
	ATRPeriod     = 14
	STLen         = 10
)

type SignalType string

const (
	SignalLongMain   SignalType = "多底仓"
	SignalLongAdd    SignalType = "多加仓"
	SignalShortMain  SignalType = "空底仓"
	SignalShortAdd   SignalType = "空加仓"
	SignalLongExit   SignalType = "多出场"
	SignalShortPanic SignalType = "空恐慌收割50%"
	SignalShortExit  SignalType = "空出场"
)

type Signal struct {
	Symbol       string
	Type         SignalType
	Price        float64
	Time         time.Time
	Timeframe    string
	Extra        string
	RoundProfit  *bool   // 模拟盈亏：true=盈利 round，false=亏损 round，nil=未平仓无法判断
	TotalPnLUSDT float64 // 该币种多空合并总 PnL（USDT），用于 TG 展示
	ProfitFactor float64 // 盈利因子 grossProfit/grossLoss（多空合并），用于 TG 展示
	TotalRounds  int     // 回测期内总平仓次数（每平仓一次算一次）
	WinRate      float64 // 胜率 0~100，盈利平仓次数/总平仓次数
}

type Position struct {
	Symbol         string
	Direction      string // "long" or "short"
	AvgPrice       float64
	MainQty        float64
	AddQty         float64
	HighSinceEntry float64
	AddedLastBar   bool // Pine: 加仓后 high_marker 重置为当前 bar 的 high
	MainHalfClosed bool
	AddHalfClosed  bool
	EntryTime      time.Time
	Timeframe      string
	EntryBarIndex  int // 回测用：进场 bar 索引，该 bar 不检查出场（exit 单在 bar close 才下）
	AddBarIndex    int // 回测用：加仓 fill bar 索引，该 bar 不检查出场（与 TV 一致，避免加仓后同 bar 出场）
}

type PositionStore struct {
	mu    sync.RWMutex
	long  map[string]*Position
	short map[string]*Position
}

func NewPositionStore() *PositionStore {
	return &PositionStore{
		long:  make(map[string]*Position),
		short: make(map[string]*Position),
	}
}

func (p *PositionStore) GetLong(symbol string) *Position {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.long[symbol]
}

func (p *PositionStore) GetShort(symbol string) *Position {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.short[symbol]
}

func (p *PositionStore) SetLong(symbol string, pos *Position) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pos == nil {
		delete(p.long, symbol)
	} else {
		p.long[symbol] = pos
	}
}

func (p *PositionStore) SetShort(symbol string, pos *Position) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if pos == nil {
		delete(p.short, symbol)
	} else {
		p.short[symbol] = pos
	}
}

func (p *PositionStore) HasLong(symbol string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	_, ok := p.long[symbol]
	return ok
}

func (p *PositionStore) HasShort(symbol string) bool {
	p.mu.RLock()
	defer p.mu.RUnlock()
	_, ok := p.short[symbol]
	return ok
}

// Clear 清空所有仓位，用于 TradingStartTime 模拟 TV 数据起始
func (p *PositionStore) Clear() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.long = make(map[string]*Position)
	p.short = make(map[string]*Position)
}

func klineToSlices(klines []binance.Kline) (highs, lows, closes, volumes []float64) {
	for _, k := range klines {
		highs = append(highs, k.High)
		lows = append(lows, k.Low)
		closes = append(closes, k.Close)
		volumes = append(volumes, k.Volume)
	}
	return
}

// Check1HLong 检查 1H 做多信号（与 backtest 逻辑完全一致，live 用 closeNow 作为 fill 价）
func Check1HLong(symbol string, klines []binance.Kline, store *PositionStore) []*Signal {
	if len(klines) < 250 {
		return nil
	}
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	idx := n - 1
	closeNow := closes[idx]
	highNow := highs[idx]
	lowNow := lows[idx]

	upperBand := indicator.Highest(highs, DonchianLen, 1)
	_, _, adx := indicator.DMI(highs, lows, closes, DMIPeriod, DMIPeriod, 0)
	_, _, adxPrev := indicator.DMI(highs, lows, closes, DMIPeriod, DMIPeriod, 1)
	volMA := indicator.SMA(volumes, VolMAPeriod, 0)
	emaTrend := indicator.EMA(closes, EMATrendLen, 0)
	atr := indicator.ATR(highs, lows, closes, ATRPeriod, 0)
	stLong, _ := indicator.SuperTrend(highs, lows, closes, STFactorLong, STLen, 0)
	baseFilters := adx > float64(ADXLimit) && adx > adxPrev && volMA > 0

	var signals []*Signal
	pos := store.GetLong(symbol)

	if pos == nil {
		if closeNow > upperBand && closeNow > emaTrend && baseFilters {
			if store.HasShort(symbol) {
				shortPos := store.GetShort(symbol)
				if shortPos != nil {
					pnlPct := (shortPos.AvgPrice - closeNow) / shortPos.AvgPrice * 100
					signals = append(signals, &Signal{Symbol: symbol, Type: SignalShortExit, Price: closeNow, Time: time.Now(), Timeframe: "1H", Extra: "开多平空 " + formatPct(pnlPct)})
					store.SetShort(symbol, nil)
				}
			}
			signals = append(signals, &Signal{Symbol: symbol, Type: SignalLongMain, Price: closeNow, Time: time.Now(), Timeframe: "1H", Extra: "突破 Donchian 上轨"})
			store.SetLong(symbol, &Position{Symbol: symbol, Direction: "long", AvgPrice: closeNow, MainQty: 1, AddQty: 0, HighSinceEntry: highNow, EntryTime: time.Now(), Timeframe: "1H"})
		}
	} else {
		if highNow > pos.HighSinceEntry {
			pos.HighSinceEntry = highNow
		}
		// Pine: l_stop = math.max(st_long, high_marker*(1-long_trail_percent)) 无条件取 max
		trailStop := pos.HighSinceEntry * (1 - LongTrailPct)
		if stLong > 0 {
			trailStop = math.Max(stLong, trailStop)
		}
		// Pine: bar 内 low 触及 stop 即触发
		if lowNow < trailStop {
			pnlPct := (trailStop - pos.AvgPrice) / pos.AvgPrice * 100
			signals = append(signals, &Signal{Symbol: symbol, Type: SignalLongExit, Price: trailStop, Time: time.Now(), Timeframe: "1H", Extra: "跟踪止盈 " + formatPct(pnlPct)})
			store.SetLong(symbol, nil)
			return signals
		}
		opentrades := 1
		if pos.AddQty > 0 {
			opentrades = 2
		}
		if opentrades < 2 && closeNow > pos.AvgPrice+atr {
			signals = append(signals, &Signal{Symbol: symbol, Type: SignalLongAdd, Price: closeNow, Time: time.Now(), Timeframe: "1H", Extra: "加仓"})
			totalQty := pos.MainQty + pos.AddQty + 1
			pos.AvgPrice = (pos.AvgPrice*(pos.MainQty+pos.AddQty) + closeNow) / totalQty
			pos.AddQty++
			store.SetLong(symbol, pos)
		} else {
			store.SetLong(symbol, pos)
		}
	}
	return signals
}

// ShortOpts 空单策略选项
type ShortOpts struct {
	ADXLimit         int
	ADXRequireRising bool
}

// CheckShort 检查做空信号
func CheckShort(symbol string, klines []binance.Kline, store *PositionStore, tf string, opts ShortOpts) []*Signal {
	adxLimit := opts.ADXLimit
	if adxLimit <= 0 {
		adxLimit = ADXLimit
	}
	if len(klines) < 250 {
		return nil
	}
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	idx := n - 1

	// ta.lowest(low,30)[1] = 前一 bar 的 lowest，Pine 含当前 bar → low[i-30]..low[i-1]
	lowerBand := indicator.Lowest(lows, DonchianLen, 1)
	_, _, adx := indicator.DMI(highs, lows, closes, DMIPeriod, DMIPeriod, 0)
	_, _, adxPrev := indicator.DMI(highs, lows, closes, DMIPeriod, DMIPeriod, 1)
	volMA := indicator.SMA(volumes, VolMAPeriod, 0)
	emaTrend := indicator.EMA(closes, EMATrendLen, 0)
	_ = indicator.ATR(highs, lows, closes, ATRPeriod, 0) // 空加仓用 prevAtr

	closeNow := closes[idx]
	baseFilters := adx > float64(ADXLimit) && adx > adxPrev && volMA > 0
	_ = lowerBand
	_ = emaTrend
	_ = baseFilters

	var signals []*Signal
	pos := store.GetShort(symbol)

	if pos == nil {
		// Pine 默认 strategy.entry 在下一 bar open 成交，标签显示在成交 bar
		// 仅在前 bar 满足时触发：订单在本 bar open 成交
		if idx > 0 {
			prevLows := lows[:idx]
			prevLB := indicator.Lowest(prevLows, DonchianLen, 1)
			_, _, prevADX := indicator.DMI(highs[:idx], lows[:idx], closes[:idx], DMIPeriod, DMIPeriod, 0)
			_, _, prevADXPrev := indicator.DMI(highs[:idx], lows[:idx], closes[:idx], DMIPeriod, DMIPeriod, 1)
			prevVolMA := indicator.SMA(volumes[:idx], VolMAPeriod, 0)
			prevEMA := indicator.EMA(closes[:idx], EMATrendLen, 0)
			prevRSI := indicator.RSI(closes[:idx], RSIPeriod, 0)
			prevC := closes[idx-1]
			prevBase := prevADX > float64(ADXLimit) && prevADX > prevADXPrev && prevVolMA > 0
			prevOK := prevC < prevLB && prevC < prevEMA && prevRSI < 45 && prevBase
			if prevOK {
				// 与 TV v36 一致：持有多仓时不开空，无阴线要求
				if store.HasLong(symbol) {
					return signals
				}
				fillPrice := klines[idx].Open
				signals = append(signals, &Signal{
					Symbol: symbol, Type: SignalShortMain, Price: fillPrice, Time: time.Now(), Timeframe: tf,
					Extra: fmt.Sprintf("跌破 Donchian 下轨 下轨=%.4f | RSI<45", prevLB),
				})
				store.SetShort(symbol, &Position{Symbol: symbol, Direction: "short", AvgPrice: fillPrice, MainQty: 1, AddQty: 0, EntryTime: time.Now(), Timeframe: tf})
				return signals
			}
		}
	} else {
		// Pine v36 无空恐慌收割，仅 SuperTrend 出场
		// 空出场：Pine strategy.exit("Exit_Short", stop=st_short)
		stShort, stDir := indicator.SuperTrend(highs, lows, closes, STFactorShort, STLen, 0)
		prevDir := -2
		if idx > 0 {
			_, prevDir = indicator.SuperTrend(highs[:idx], lows[:idx], closes[:idx], STFactorShort, STLen, 0)
		}
		if stDir == -1 && closeNow > stShort {
			pnlPct := (pos.AvgPrice - closeNow) / pos.AvgPrice * 100
			signals = append(signals, &Signal{Symbol: symbol, Type: SignalShortExit, Price: closeNow, Time: time.Now(), Timeframe: tf, Extra: "SuperTrend 止损 " + formatPct(pnlPct)})
			store.SetShort(symbol, nil)
			return signals
		}
		if prevDir == -1 && stDir == 1 {
			pnlPct := (pos.AvgPrice - closeNow) / pos.AvgPrice * 100
			signals = append(signals, &Signal{Symbol: symbol, Type: SignalShortExit, Price: closeNow, Time: time.Now(), Timeframe: tf, Extra: "SuperTrend 止损 " + formatPct(pnlPct)})
			store.SetShort(symbol, nil)
			return signals
		}

		// 检查加仓：Pine strategy.entry 在下一 bar open 成交
		opentrades := 1
		if pos.AddQty > 0 {
			opentrades = 2
		}
		if opentrades < 2 && idx > 0 {
			prevClose := closes[idx-1]
			prevAtr := indicator.ATR(highs[:idx], lows[:idx], closes[:idx], ATRPeriod, 0)
			if prevClose < pos.AvgPrice-prevAtr {
				addPrice := klines[idx].Open
				totalQty := pos.MainQty + pos.AddQty + 1
				pos.AvgPrice = (pos.AvgPrice*(pos.MainQty+pos.AddQty) + addPrice) / totalQty
				pos.AddQty++
				signals = append(signals, &Signal{Symbol: symbol, Type: SignalShortAdd, Price: addPrice, Time: time.Now(), Timeframe: tf, Extra: "价格跌破均仓价-ATR"})
				store.SetShort(symbol, pos)
				return signals
			}
		}
		store.SetShort(symbol, pos)
	}
	return signals
}

func formatPct(p float64) string {
	if p >= 0 {
		return "+" + fmt.Sprintf("%.2f", p) + "%"
	}
	return fmt.Sprintf("%.2f", p) + "%"
}
