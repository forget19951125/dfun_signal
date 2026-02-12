package strategy

import (
	"fmt"
	"sort"
	"time"
)

const SimNotionalUSDT = 10000.0 // 每笔下单名义价值 10000 USDT

// RoundPnL 一轮交易（开仓→平仓）的 PnL 结果
type RoundPnL struct {
	Symbol     string
	Direction  string // "long" / "short"
	EntryTime  time.Time
	ExitTime   time.Time
	EntryPrice float64
	ExitPrice  float64
	AvgPrice   float64
	Qty        float64
	PnLUSDT    float64
	Profit     bool
	IsPartial  bool // 空恐慌 50% 为 partial，需与后续 空出场 合并
	Signals    []*Signal
}

// SimulatePnL 按信号顺序模拟交易，返回每轮交易的 PnL
// 多空互斥，10000 USDT 名义/笔，加仓时再加 10000
func SimulatePnL(signals []*Signal) []RoundPnL {
	if len(signals) == 0 {
		return nil
	}
	sorted := make([]*Signal, len(signals))
	copy(sorted, signals)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Time.Before(sorted[j].Time) })

	var rounds []RoundPnL
	var longQty, longAvg, longCost float64
	var longEntryTime time.Time
	var shortQty, shortAvg, shortCost float64
	var shortEntryTime time.Time

	for _, s := range sorted {
		switch s.Type {
		case SignalLongMain:
			if shortQty > 0 {
				pnl := (shortAvg - s.Price) * shortQty
				rounds = append(rounds, RoundPnL{
					Symbol: s.Symbol, Direction: "short",
					EntryTime: shortEntryTime, ExitTime: s.Time,
					ExitPrice: s.Price, AvgPrice: shortAvg, Qty: shortQty,
					PnLUSDT: pnl, Profit: pnl > 0,
				})
				shortQty, shortAvg, shortCost = 0, 0, 0
			}
			qty := SimNotionalUSDT / s.Price
			longQty = qty
			longCost = SimNotionalUSDT
			longAvg = s.Price
			longEntryTime = s.Time
		case SignalLongAdd:
			qty := SimNotionalUSDT / s.Price
			longCost += SimNotionalUSDT
			longQty += qty
			longAvg = longCost / longQty
		case SignalLongExit:
			if longQty <= 0 {
				continue
			}
			pnl := (s.Price - longAvg) * longQty
			rounds = append(rounds, RoundPnL{
				Symbol: s.Symbol, Direction: "long",
				EntryTime: longEntryTime, ExitTime: s.Time,
				EntryPrice: longAvg, ExitPrice: s.Price, AvgPrice: longAvg, Qty: longQty,
				PnLUSDT: pnl, Profit: pnl > 0,
			})
			longQty, longAvg, longCost = 0, 0, 0

		case SignalShortMain:
			if longQty > 0 {
				pnl := (s.Price - longAvg) * longQty
				rounds = append(rounds, RoundPnL{
					Symbol: s.Symbol, Direction: "long",
					EntryTime: longEntryTime, ExitTime: s.Time,
					EntryPrice: longAvg, ExitPrice: s.Price, AvgPrice: longAvg, Qty: longQty,
					PnLUSDT: pnl, Profit: pnl > 0,
				})
				longQty, longAvg, longCost = 0, 0, 0
			}
			qty := SimNotionalUSDT / s.Price
			shortQty = qty
			shortCost = SimNotionalUSDT
			shortAvg = s.Price
			shortEntryTime = s.Time
		case SignalShortAdd:
			qty := SimNotionalUSDT / s.Price
			shortCost += SimNotionalUSDT
			shortQty += qty
			shortAvg = shortCost / shortQty
		case SignalShortPanic:
			if shortQty <= 0 {
				continue
			}
			closeQty := shortQty / 2
			pnl := (shortAvg - s.Price) * closeQty
			shortQty -= closeQty
			shortCost = shortAvg * shortQty
			rounds = append(rounds, RoundPnL{
				Symbol: s.Symbol, Direction: "short",
				EntryTime: shortEntryTime, ExitTime: s.Time,
				EntryPrice: shortAvg, ExitPrice: s.Price, AvgPrice: shortAvg, Qty: closeQty,
				PnLUSDT: pnl, Profit: pnl > 0, IsPartial: true,
			})
		case SignalShortExit:
			if shortQty <= 0 {
				continue
			}
			pnl := (shortAvg - s.Price) * shortQty
			rounds = append(rounds, RoundPnL{
				Symbol: s.Symbol, Direction: "short",
				EntryTime: shortEntryTime, ExitTime: s.Time,
				EntryPrice: shortAvg, ExitPrice: s.Price, AvgPrice: shortAvg, Qty: shortQty,
				PnLUSDT: pnl, Profit: pnl > 0,
			})
			shortQty, shortAvg, shortCost = 0, 0, 0
		}
	}
	return rounds
}

// MergeRoundPnLs 仅合并空恐慌 50% + 空出场 50%（同一笔交易），不合并不同交易
func MergeRoundPnLs(rounds []RoundPnL) []RoundPnL {
	if len(rounds) <= 1 {
		return rounds
	}
	var merged []RoundPnL
	cur := rounds[0]
	for i := 1; i < len(rounds); i++ {
		r := rounds[i]
		if cur.IsPartial && r.Symbol == cur.Symbol && r.Direction == cur.Direction {
			cur.PnLUSDT += r.PnLUSDT
			cur.Qty += r.Qty
			cur.IsPartial = false
		} else {
			cur.Profit = cur.PnLUSDT > 0
			merged = append(merged, cur)
			cur = r
		}
	}
	cur.Profit = cur.PnLUSDT > 0
	merged = append(merged, cur)
	return merged
}

// RoundsWithFullPnL 返回每轮完整 PnL（已合并 panic 部分）
func RoundsWithFullPnL(signals []*Signal) []RoundPnL {
	raw := SimulatePnL(signals)
	return MergeRoundPnLs(raw)
}

// EntryToRoundProfitMap 建立 entry 到 round 盈利的映射
// key: "symbol|direction|entryTimeMs"，value: 该 round 是否盈利
func EntryToRoundProfitMap(rounds []RoundPnL) map[string]bool {
	m := make(map[string]bool)
	for _, r := range rounds {
		key := fmt.Sprintf("%s|%s|%d", r.Symbol, r.Direction, r.EntryTime.UnixMilli())
		m[key] = r.Profit
	}
	return m
}

// TotalPnLBySymbolDirection 按 symbol+direction 汇总 1440 根 K 内所有 round 的总 PnL
// key: "symbol|direction"，value: 总收益（USDT）
func TotalPnLBySymbolDirection(rounds []RoundPnL) map[string]float64 {
	m := make(map[string]float64)
	for _, r := range rounds {
		key := fmt.Sprintf("%s|%s", r.Symbol, r.Direction)
		m[key] += r.PnLUSDT
	}
	return m
}

// pnlKeyForSignal 返回该 signal 在 totalPnLMap 中的 key
func pnlKeyForSignal(s *Signal) string {
	switch s.Type {
	case SignalLongMain, SignalLongAdd, SignalLongExit:
		return fmt.Sprintf("%s|long", s.Symbol)
	case SignalShortMain, SignalShortAdd, SignalShortPanic, SignalShortExit:
		return fmt.Sprintf("%s|short", s.Symbol)
	}
	return ""
}

// TotalPnLAndProfitFactor 返回该 symbol 同方向的总 PnL 和盈利因子
func TotalPnLAndProfitFactor(s *Signal, totalPnLMap map[string]float64, mainNotional float64) (totalPnL float64, profitFactor float64) {
	key := pnlKeyForSignal(s)
	if key == "" {
		return 0, 0
	}
	totalPnL = totalPnLMap[key]
	if mainNotional <= 0 {
		mainNotional = 500
	}
	profitFactor = (totalPnL + mainNotional) / mainNotional
	return totalPnL, profitFactor
}

// RoundProfitForSignal 根据 1440 根 K 内该 symbol 同方向的总收益判断有效/无效
// 盈利因子 = (赚的钱 + 启动本金) / 启动本金；>= 1.2 为有效
func RoundProfitForSignal(s *Signal, rounds []RoundPnL, totalPnLMap map[string]float64, mainNotional float64) *bool {
	p := new(bool)
	key := pnlKeyForSignal(s)
	if key == "" {
		*p = false
		return p
	}
	_, profitFactor := TotalPnLAndProfitFactor(s, totalPnLMap, mainNotional)
	*p = profitFactor >= 1.2
	return p
}
