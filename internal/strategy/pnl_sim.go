package strategy

import (
	"fmt"
	"math"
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
			cur.Profit = isRoundProfit(cur.EntryPrice, cur.ExitPrice, cur.PnLUSDT)
			merged = append(merged, cur)
			cur = r
		}
	}
	cur.Profit = isRoundProfit(cur.EntryPrice, cur.ExitPrice, cur.PnLUSDT)
	merged = append(merged, cur)
	return merged
}

// RoundsWithFullPnL 返回每轮完整 PnL（已合并 panic 部分）
func RoundsWithFullPnL(signals []*Signal) []RoundPnL {
	raw := SimulatePnL(signals)
	return MergeRoundPnLs(raw)
}

// ScratchLossThreshold TV 含 0.05% 手续费，同价进出(scratch)在 TV 为负，Go 无手续费故 PnL<5 计为负以对齐胜率（02-05 18:00 同价 @0.1764 在 TV 为 -0.32）
const ScratchLossThreshold = 5.0

// isRoundProfit scratch(同价进出)时用 ScratchLossThreshold，否则 pnl>0 即胜
func isRoundProfit(entryPrice, exitPrice, pnl float64) bool {
	if entryPrice <= 0 {
		return pnl > 0
	}
	pctChg := math.Abs(exitPrice-entryPrice) / entryPrice
	if pctChg < 0.001 { // scratch：同价进出，TV 含手续费计为负
		return pnl > ScratchLossThreshold
	}
	return pnl > 0
}

// SimulatePnLSplitByTV 按 TV 口径拆分：底仓与加仓各算 1 笔交易
func SimulatePnLSplitByTV(signals []*Signal) []RoundPnL {
	if len(signals) == 0 {
		return nil
	}
	sorted := make([]*Signal, len(signals))
	copy(sorted, signals)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Time.Before(sorted[j].Time) })

	var rounds []RoundPnL
	// 分开跟踪底仓与加仓
	var longMainQty, longMainPrice float64
	var longMainEntryTime time.Time
	var longAddQty, longAddPrice float64
	var longAddEntryTime time.Time
	var shortMainQty, shortMainPrice float64
	var shortMainEntryTime time.Time
	var shortAddQty, shortAddPrice float64
	var shortAddEntryTime time.Time

	appendLongRounds := func(sym string, exitTime time.Time, exitPrice float64) {
		if longMainQty > 0 {
			pnl := (exitPrice - longMainPrice) * longMainQty
			profit := isRoundProfit(longMainPrice, exitPrice, pnl)
			rounds = append(rounds, RoundPnL{
				Symbol: sym, Direction: "long",
				EntryTime: longMainEntryTime, ExitTime: exitTime,
				EntryPrice: longMainPrice, ExitPrice: exitPrice, AvgPrice: longMainPrice, Qty: longMainQty,
				PnLUSDT: pnl, Profit: profit,
			})
			longMainQty, longMainPrice = 0, 0
		}
		if longAddQty > 0 {
			pnl := (exitPrice - longAddPrice) * longAddQty
			profit := isRoundProfit(longAddPrice, exitPrice, pnl)
			rounds = append(rounds, RoundPnL{
				Symbol: sym, Direction: "long",
				EntryTime: longAddEntryTime, ExitTime: exitTime,
				EntryPrice: longAddPrice, ExitPrice: exitPrice, AvgPrice: longAddPrice, Qty: longAddQty,
				PnLUSDT: pnl, Profit: profit,
			})
			longAddQty, longAddPrice = 0, 0
		}
	}
	appendShortRounds := func(sym string, exitTime time.Time, exitPrice float64) {
		if shortMainQty > 0 {
			pnl := (shortMainPrice - exitPrice) * shortMainQty
			profit := isRoundProfit(shortMainPrice, exitPrice, pnl)
			rounds = append(rounds, RoundPnL{
				Symbol: sym, Direction: "short",
				EntryTime: shortMainEntryTime, ExitTime: exitTime,
				EntryPrice: shortMainPrice, ExitPrice: exitPrice, AvgPrice: shortMainPrice, Qty: shortMainQty,
				PnLUSDT: pnl, Profit: profit,
			})
			shortMainQty, shortMainPrice = 0, 0
		}
		if shortAddQty > 0 {
			pnl := (shortAddPrice - exitPrice) * shortAddQty
			profit := isRoundProfit(shortAddPrice, exitPrice, pnl)
			rounds = append(rounds, RoundPnL{
				Symbol: sym, Direction: "short",
				EntryTime: shortAddEntryTime, ExitTime: exitTime,
				EntryPrice: shortAddPrice, ExitPrice: exitPrice, AvgPrice: shortAddPrice, Qty: shortAddQty,
				PnLUSDT: pnl, Profit: profit,
			})
			shortAddQty, shortAddPrice = 0, 0
		}
	}

	for _, s := range sorted {
		switch s.Type {
		case SignalLongMain:
			if shortMainQty > 0 || shortAddQty > 0 {
				appendShortRounds(s.Symbol, s.Time, s.Price)
			}
			qty := SimNotionalUSDT / s.Price
			longMainQty = qty
			longMainPrice = s.Price
			longMainEntryTime = s.Time
			longAddQty, longAddPrice = 0, 0
		case SignalLongAdd:
			qty := SimNotionalUSDT / s.Price
			longAddQty = qty
			longAddPrice = s.Price
			longAddEntryTime = s.Time
		case SignalLongExit:
			appendLongRounds(s.Symbol, s.Time, s.Price)

		case SignalShortMain:
			if longMainQty > 0 || longAddQty > 0 {
				appendLongRounds(s.Symbol, s.Time, s.Price)
			}
			qty := SimNotionalUSDT / s.Price
			shortMainQty = qty
			shortMainPrice = s.Price
			shortMainEntryTime = s.Time
			shortAddQty, shortAddPrice = 0, 0
		case SignalShortAdd:
			qty := SimNotionalUSDT / s.Price
			shortAddQty = qty
			shortAddPrice = s.Price
			shortAddEntryTime = s.Time
		case SignalShortPanic:
			if shortMainQty > 0 || shortAddQty > 0 {
				closeQty := (shortMainQty + shortAddQty) / 2
				shortTotal := shortMainQty + shortAddQty
				mainPct := shortMainQty / shortTotal
				closeMain := closeQty * mainPct
				closeAdd := closeQty - closeMain
				if closeMain > 0 {
					pnl := (shortMainPrice - s.Price) * closeMain
					rounds = append(rounds, RoundPnL{
						Symbol: s.Symbol, Direction: "short",
						EntryTime: shortMainEntryTime, ExitTime: s.Time,
						EntryPrice: shortMainPrice, ExitPrice: s.Price, AvgPrice: shortMainPrice, Qty: closeMain,
						PnLUSDT: pnl, Profit: pnl > 0, IsPartial: true,
					})
					shortMainQty -= closeMain
				}
				if closeAdd > 0 {
					pnl := (shortAddPrice - s.Price) * closeAdd
					rounds = append(rounds, RoundPnL{
						Symbol: s.Symbol, Direction: "short",
						EntryTime: shortAddEntryTime, ExitTime: s.Time,
						EntryPrice: shortAddPrice, ExitPrice: s.Price, AvgPrice: shortAddPrice, Qty: closeAdd,
						PnLUSDT: pnl, Profit: pnl > 0, IsPartial: true,
					})
					shortAddQty -= closeAdd
				}
			}
		case SignalShortExit:
			appendShortRounds(s.Symbol, s.Time, s.Price)
		}
	}
	merged := MergeRoundPnLs(rounds)
	return merged
}

// RoundsWithFullPnLSplitByTV 返回按 TV 口径拆分的交易（底仓+加仓各 1 笔）
func RoundsWithFullPnLSplitByTV(signals []*Signal) []RoundPnL {
	return SimulatePnLSplitByTV(signals)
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

// GrossProfitLoss 按 symbol+direction 汇总的 grossProfit / grossLoss（用于经典盈利因子）
type GrossProfitLoss struct {
	GrossProfit float64
	GrossLoss   float64
}

// GrossProfitLossBySymbolDirection 按 symbol+direction 汇总 1440 根 K 内所有 round 的 grossProfit、grossLoss
func GrossProfitLossBySymbolDirection(rounds []RoundPnL) map[string]GrossProfitLoss {
	m := make(map[string]GrossProfitLoss)
	for _, r := range rounds {
		key := fmt.Sprintf("%s|%s", r.Symbol, r.Direction)
		cur := m[key]
		if r.Profit {
			cur.GrossProfit += r.PnLUSDT
		} else {
			cur.GrossLoss += math.Abs(r.PnLUSDT)
		}
		m[key] = cur
	}
	return m
}

// GrossProfitLossBySymbol 按 symbol 汇总（多空合并）1440 根 K 内所有 round 的 grossProfit、grossLoss
// 用于有效信号判定：盈利因子 = grossProfit / grossLoss，多空合并计算
func GrossProfitLossBySymbol(rounds []RoundPnL) map[string]GrossProfitLoss {
	m := make(map[string]GrossProfitLoss)
	for _, r := range rounds {
		cur := m[r.Symbol]
		if r.Profit {
			cur.GrossProfit += r.PnLUSDT
		} else {
			cur.GrossLoss += math.Abs(r.PnLUSDT)
		}
		m[r.Symbol] = cur
	}
	return m
}

// TotalRoundsAndWinRate 返回总平仓次数和胜率（0~100）。rounds 通常为单 symbol 回测结果。
func TotalRoundsAndWinRate(rounds []RoundPnL) (total int, winRate float64) {
	total = len(rounds)
	if total == 0 {
		return 0, 0
	}
	wins := 0
	for _, r := range rounds {
		if r.Profit {
			wins++
		}
	}
	winRate = float64(wins) / float64(total) * 100
	return total, winRate
}

// TotalPnLBySymbol 按 symbol 汇总（多空合并）1440 根 K 内所有 round 的总 PnL
func TotalPnLBySymbol(rounds []RoundPnL) map[string]float64 {
	m := make(map[string]float64)
	for _, r := range rounds {
		m[r.Symbol] += r.PnLUSDT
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

// TotalPnLAndProfitFactor 返回该 symbol 同方向的总 PnL 和盈利因子（兼容旧调用，现用于 totalPnLMap 场景）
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

// TotalPnLAndClassicProfitFactor 返回该 symbol 多空合并的总 PnL 和经典盈利因子（grossProfit/grossLoss）
// 用于 TG 展示
func TotalPnLAndClassicProfitFactor(s *Signal, totalPnLMapBySymbol map[string]float64, grossMapBySymbol map[string]GrossProfitLoss) (totalPnL float64, profitFactor float64) {
	if s.Symbol == "" {
		return 0, 0
	}
	totalPnL = totalPnLMapBySymbol[s.Symbol]
	gl := grossMapBySymbol[s.Symbol]
	if gl.GrossLoss > 0 {
		profitFactor = gl.GrossProfit / gl.GrossLoss
	} else if gl.GrossProfit > 0 {
		profitFactor = 999.99
	} else {
		profitFactor = 0
	}
	return totalPnL, profitFactor
}

// RoundProfitForSignal 根据 1440 根 K 内该 symbol 多空合并的经典盈利因子判断有效/无效
// 盈利因子 = grossProfit / grossLoss（多空合并）；>= minProfitFactor 且存在 round 为有效
// 出场类信号不受 PF 约束，返回 true
func RoundProfitForSignal(s *Signal, grossMapBySymbol map[string]GrossProfitLoss, minProfitFactor float64) *bool {
	p := new(bool)
	if s.Symbol == "" {
		*p = false
		return p
	}
	// 出场类：不校验 PF，统一视为有效（有仓就平）
	if s.Type == SignalLongExit || s.Type == SignalShortExit || s.Type == SignalShortPanic {
		*p = true
		return p
	}
	gl := grossMapBySymbol[s.Symbol]
	if gl.GrossProfit == 0 && gl.GrossLoss == 0 {
		// 无历史 round，视为无效（新币或长期无成交）
		*p = false
		return p
	}
	pf := 0.0
	if gl.GrossLoss > 0 {
		pf = gl.GrossProfit / gl.GrossLoss
	} else {
		pf = 999.99
	}
	*p = pf >= minProfitFactor
	return p
}
