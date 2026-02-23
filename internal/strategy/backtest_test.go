package strategy

import (
	"strings"
	"testing"
	"time"

	"github.com/dfun_signal/internal/binance"
)

// makeKlines 生成 n 根合成 K 线。seed 影响价格形态，用于产生不同 SuperTrend 状态。
func makeKlines(n int, seed int) []binance.Kline {
	if n < 20 {
		n = 20
	}
	base := 100.0
	baseTime := time.Date(2025, 1, 0, 0, 0, 0, 0, time.UTC).UnixMilli()
	klines := make([]binance.Kline, n)
	for i := 0; i < n; i++ {
		phase := float64(i) / float64(n)
		drift := -0.02 + float64(seed%5)*0.01
		if phase > 0.5 {
			drift += 0.03
		}
		o := base
		noise := float64((i*13+seed*7)%17-8) * 0.001
		c := base * (1 + drift + noise)
		h := o
		l := o
		if c > o {
			h, l = c+0.4, o-0.3
		} else {
			h, l = o+0.3, c-0.4
		}
		if h < l {
			h, l = l, h
		}
		base = c
		klines[i] = binance.Kline{
			OpenTime:  baseTime + int64(i)*3600000,
			Open:      o,
			High:      h,
			Low:       l,
			Close:     c,
			Volume:    1000,
		}
	}
	return klines
}

// TestCase1_NoFalseShortExitWhenPrevDirNotMinus1 验证：prevDir != -1 时不会因 high>stShort 误触发空出场（Case A）
func TestCase1_NoFalseShortExitWhenPrevDirNotMinus1(t *testing.T) {
	var foundBar int = -1
	var klines []binance.Kline
	for seed := 0; seed < 20; seed++ {
		klines = makeKlines(300, seed)
		highs, lows, closes, _ := klineToSlices(klines)
		n := len(closes)
		for idx := 260; idx < n-1; idx++ {
			prevStShort, prevDir := stAndDirAtBar(highs, lows, closes, idx-1, STFactorShort)
			stShort, _ := stAndDirAtBar(highs, lows, closes, idx, STFactorShort)
			highNow := highs[idx]
			if prevDir == 1 && prevStShort > 0 && highNow > stShort {
				_, stDir := stAndDirAtBar(highs, lows, closes, idx, STFactorShort)
				if prevDir == -1 && stDir == 1 {
					continue
				}
				prevPrevST, prevPrevDir := 0.0, -2
				if idx >= 2 {
					prevPrevST, prevPrevDir = stAndDirAtBar(highs, lows, closes, idx-2, STFactorShort)
				}
				prevHigh := highs[idx-1]
				if idx >= 2 && prevPrevDir == -1 && prevPrevST > 0 && prevHigh > prevPrevST {
					continue
				}
				foundBar = idx
				break
			}
		}
		if foundBar >= 0 {
			break
		}
	}
	if foundBar < 0 {
		t.Skip("未找到 prevDir=1 且 high>stShort 的 bar，跳过 Case1 测试（合成数据可能不产生该场景）")
		return
	}

	store := NewPositionStore()
	idx := foundBar
	pos := &Position{
		Symbol:        "TEST",
		Direction:     "short",
		AvgPrice:      95.0,
		MainQty:       1,
		AddQty:        0,
		EntryBarIndex: idx - 10,
		AddBarIndex:   -1,
	}
	store.SetShort("TEST", pos)

	sigs := checkShortAtBar("TEST", klines, idx, store, "1H", ADXLimit, true, false)
	// 不应出现 Case A 的出场（"SuperTrend 止损" 且不含 "flip" 和 "前bar触及"）
	for _, s := range sigs {
		if s.Type != SignalShortExit {
			continue
		}
		extra := s.Extra
		if strings.Contains(extra, "SuperTrend 止损") && !strings.Contains(extra, "flip") && !strings.Contains(extra, "前bar触及") {
			t.Errorf("Case1 修复失败：prevDir=1 时不应触发 Case A 出场，但触发了 Extra=%q", extra)
		}
	}
	t.Logf("Case1 OK: bar %d prevDir=1 时未误触发 Case A", idx)
}

// TestCase2_CaseC_UsesPrevPrevST_AsExitPrice 验证：Case C 触发时，出场价应为 prevPrevST（stop 价）而非 open
func TestCase2_CaseC_UsesPrevPrevST_AsExitPrice(t *testing.T) {
	var foundBar int = -1
	var expectedStop float64
	var klines []binance.Kline
	for seed := 0; seed < 50; seed++ {
		klines = makeKlines(300, seed)
		highs, lows, closes, _ := klineToSlices(klines)
		n := len(closes)
		for idx := 20; idx < n; idx++ {
			if idx < 2 {
				continue
			}
			prevStShort, prevDir := stAndDirAtBar(highs, lows, closes, idx-1, STFactorShort)
			stShort, stDir := stAndDirAtBar(highs, lows, closes, idx, STFactorShort)
			prevPrevST, prevPrevDir := stAndDirAtBar(highs, lows, closes, idx-2, STFactorShort)
			prevHigh := highs[idx-1]
			highNow := highs[idx]

			caseCOk := prevPrevDir == -1 && prevPrevST > 0 && prevHigh > prevPrevST
			if !caseCOk {
				continue
			}
			if prevDir == -1 {
				effStop := prevStShort
				if effStop <= 0 {
					effStop = stShort
				}
				if highNow > effStop {
					continue
				}
			}
			if prevDir == -1 && stDir == 1 {
				continue
			}
			foundBar = idx
			expectedStop = prevPrevST
			break
		}
		if foundBar >= 0 {
			break
		}
	}
	if foundBar < 0 {
		t.Skip("未找到 Case C 可触发的 bar，跳过 Case2 测试")
		return
	}

	store := NewPositionStore()
	idx := foundBar
	pos := &Position{
		Symbol:        "TEST",
		Direction:     "short",
		AvgPrice:      100.0,
		MainQty:       1,
		AddQty:        0,
		EntryBarIndex: 0,
		AddBarIndex:   -1,
	}
	store.SetShort("TEST", pos)

	sigs := checkShortAtBar("TEST", klines, idx, store, "1H", ADXLimit, true, false)
	var exitSig *Signal
	for _, s := range sigs {
		if s.Type == SignalShortExit && strings.Contains(s.Extra, "前bar触及") {
			exitSig = s
			break
		}
	}
	if exitSig == nil {
		t.Fatalf("Case2: 期望 Case C 触发，但未产生 前bar触及 出场信号")
	}
	eps := 1e-6
	if exitSig.Price < expectedStop-eps || exitSig.Price > expectedStop+eps {
		t.Errorf("Case2 修复失败：Case C 出场价应为 prevPrevST=%.6f，实际=%.6f (应为 stop 价而非 open)", expectedStop, exitSig.Price)
	}
	openPrice := klines[idx].Open
	if exitSig.Price == openPrice {
		t.Errorf("Case2 修复失败：出场价不应为 open=%.6f，应使用 prevPrevST", openPrice)
	}
	t.Logf("Case2 OK: Case C 出场价=%.6f (prevPrevST), 非 open=%.6f", exitSig.Price, openPrice)
}

// TestCase1_DoesExitWhenPrevDirMinus1 回归：prevDir=-1 且 high>effectiveStop 时，应正常触发 Case A
func TestCase1_DoesExitWhenPrevDirMinus1(t *testing.T) {
	var foundBar int = -1
	var klines []binance.Kline
	for seed := 0; seed < 50; seed++ {
		klines = makeKlines(300, seed)
		highs, lows, closes, _ := klineToSlices(klines)
		n := len(closes)
		for idx := 20; idx < n; idx++ {
			if idx < 1 {
				continue
			}
			prevStShort, prevDir := stAndDirAtBar(highs, lows, closes, idx-1, STFactorShort)
			highNow := highs[idx]
			if prevDir == -1 && prevStShort > 0 && highNow > prevStShort {
				foundBar = idx
				break
			}
		}
		if foundBar >= 0 {
			break
		}
	}
	if foundBar < 0 {
		t.Skip("未找到 prevDir=-1 且 high>prevStShort 的 bar")
		return
	}

	store := NewPositionStore()
	idx := foundBar
	pos := &Position{
		Symbol:        "TEST",
		Direction:     "short",
		AvgPrice:      100.0,
		MainQty:       1,
		AddQty:        0,
		EntryBarIndex: idx - 5,
		AddBarIndex:   -1,
	}
	store.SetShort("TEST", pos)

	sigs := checkShortAtBar("TEST", klines, idx, store, "1H", ADXLimit, true, false)
	var caseAExit *Signal
	for _, s := range sigs {
		if s.Type == SignalShortExit && strings.Contains(s.Extra, "SuperTrend 止损") && !strings.Contains(s.Extra, "flip") && !strings.Contains(s.Extra, "前bar触及") {
			caseAExit = s
			break
		}
	}
	if caseAExit == nil {
		t.Errorf("Case1 回归：prevDir=-1 且 high>effectiveStop 时应触发 Case A，但未触发")
		return
	}
	highs, lows, closes, _ := klineToSlices(klines)
	prevStShort, _ := stAndDirAtBar(highs, lows, closes, idx-1, STFactorShort)
	eps := 1e-6
	if caseAExit.Price < prevStShort-eps || caseAExit.Price > prevStShort+eps {
		t.Errorf("Case1 回归：Case A 出场价应为 effectiveStop=%.6f，实际=%.6f", prevStShort, caseAExit.Price)
	}
	t.Logf("Case1 回归 OK: prevDir=-1 时正确触发 Case A，Price=%.6f", caseAExit.Price)
}
