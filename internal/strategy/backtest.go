package strategy

import (
	"fmt"
	"log"
	"math"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/dfun_signal/internal/binance"
	"github.com/dfun_signal/internal/indicator"
)

// BacktestOpts 回测选项
type BacktestOpts struct {
	ADXLimit         int
	ADXRequireRising bool
	Debug            bool
	Timeframe        string    // "1H" 或 "4H"，需与 TV 图表周期一致
	TradingStartTime time.Time // 非零时，在该时刻清空仓位并从头开始（模拟 TV 数据起始范围不同）
}

// signalTime 返回信号时间（UTC），与 TV/Binance 一致。Pine 条件 bar close → fill 下一 bar open
func signalTime(k binance.Kline, typ SignalType) time.Time {
	t := time.UnixMilli(k.OpenTime).UTC()
	if typ == SignalShortPanic {
		return t.Add(time.Hour)
	}
	return t
}

// BacktestSignals 遍历历史 K 线，收集所有信号
func BacktestSignals(symbol string, klines1h []binance.Kline, count int, opts BacktestOpts) []*Signal {
	adxLimit := opts.ADXLimit
	if adxLimit <= 0 {
		adxLimit = ADXLimit
	}
	adxRising := opts.ADXRequireRising
	tfLabel := opts.Timeframe
	if tfLabel == "" {
		tfLabel = "1H"
	}
	var all []*Signal
	store := NewPositionStore()

	minLen := 250
	if len(klines1h) < minLen {
		return nil
	}
	// Pine v36: last_cmd_bar 同一 bar 只发一条指令，多空顺序：先多后空
	lastCmdBar := -1
	tradingStartApplied := false
	// 单 pass、单 store：多空互斥，开反向仓时先平对手仓（与 Pine strategy 一致）
	// 传入完整 klines 以便 Entry/Add 能访问 klines[i+1].Open 作为 fill 价
	for i := minLen; i < len(klines1h); i++ {
		// TradingStartTime：模拟 TV 数据起始，在该时刻清空仓位并重置（TV 回测范围可能晚于 Binance）
		if opts.TradingStartTime.UnixMilli() > 0 && klines1h[i].OpenTime >= opts.TradingStartTime.UnixMilli() && !tradingStartApplied {
			store.Clear()
			lastCmdBar = -1
			tradingStartApplied = true
		}
		canExecute := i > lastCmdBar
		sigs := check1HLongAtBar(symbol, klines1h, i, store, tfLabel, canExecute)
		executed := false
		for _, s := range sigs {
			barIdx := i
			if (s.Type == SignalLongMain || s.Type == SignalLongAdd) && i+1 < len(klines1h) {
				barIdx = i + 1 // Pine: 条件当前 bar close，fill 下一 bar open
				executed = true
			}
			s.Time = signalTime(klines1h[barIdx], s.Type)
			all = append(all, s)
		}
		if executed {
			lastCmdBar = i
		}
		// Pine: 同一 bar 任一 order 执行后 can_execute 即 false，多先于空，故 long 执行后 short 不再执行
		canExecuteShort := canExecute && !executed
		sigs = checkShortAtBar(symbol, klines1h, i, store, tfLabel, adxLimit, adxRising, canExecuteShort)
		for _, s := range sigs {
			barIdx := i
			if (s.Type == SignalShortMain || s.Type == SignalShortAdd) && i+1 < len(klines1h) {
				barIdx = i + 1 // Pine: 条件当前 bar close，fill 下一 bar open
				lastCmdBar = i
			}
			s.Time = signalTime(klines1h[barIdx], s.Type)
			all = append(all, s)
		}
	}

	sort.Slice(all, func(i, j int) bool { return all[i].Time.Before(all[j].Time) })
	if opts.Debug && len(klines1h) >= minLen {
		debugShortBars(symbol, klines1h, minLen, adxLimit, adxRising, 15)
		debugDumpOHLCV(klines1h, 15) // 输出最近 K 线原始数据，便于与 TV 逐根对照
		debugCompareWithTV(symbol, klines1h, adxLimit, adxRising)
		debugPrevOKAroundTarget(klines1h, adxLimit, adxRising) // 02-10 06:00~12:00 每 bar 的 prevOK
		debugTraceShortFlow(klines1h, minLen, adxLimit, adxRising)
		debugTargetBars(symbol, klines1h, adxLimit, adxRising) // 按 TV 目标时间输出 prevOK/加仓条件
		debugMyxConditionBars(symbol, klines1h, adxLimit)      // 输出条件 bar(12:00/19:00) 与成交 bar(13:00/20:00)，便于与 TV 逐项对照
		debugSonLongBars(symbol, klines1h, minLen)             // SONIC 02-10 多底仓/多加仓 条件诊断
		debugSonShortExit(symbol, klines1h, minLen)            // SONIC 02-05 空仓 21:00恐慌 02-06 13:00出场 诊断
		debugSonExitCompare(symbol, klines1h, minLen)          // SONIC 出场校准：01-25多应在19:00出场 02-06空应在13:00出场
		debugTVDataCompare(symbol, klines1h)                   // SONIC 01-25/02-06 与 TV 用户提供数据逐项对照
		debugPippinShort(symbol, klines1h, minLen)             // PIPPIN 01-31 18:00空底仓 21:00加仓 02-01 16:00出场
		debugPippinLong(symbol, klines1h, minLen)              // PIPPIN 02-10 05:00多底仓 10:00多加仓 诊断
		debugPippinOHLCCompare(symbol, klines1h)               // 01-28~02-04 信号 bar 的 OHLC
		debugPippinSignalTrace(symbol, klines1h, minLen)       // 01-28~02-04 各信号触发条件明细，供与 TV 对照
	}
	if opts.Debug && symbol == "PIPPINUSDT" {
		debugPippinFullSignalChain(all)
		debugPippinWarmupDiagnosis(klines1h, all, minLen)
	}
	if opts.Debug && len(all) > 0 {
		debugTraceLongAddExitBars(symbol, klines1h, all, minLen)
	}
	if (opts.Debug || os.Getenv("DEBUG_MOODEN") == "1") && symbol == "MOODENGUSDT" {
		debugMoodenAlign(klines1h, minLen) // TV vs Go 对齐诊断：12-29 多底仓、02-11 空底仓
	}
	if opts.Debug && symbol == "SOMIUSDT" {
		debugSomiAlign(klines1h, minLen)       // TV 空底仓 12-22 20:00、空加仓 12-23 04:00
		debugSomiLongAlign(klines1h, minLen)   // TV 多底仓 12-27 09:00、多加仓 12-29 01:00；Go 为 08:00+10:00
	}
	if os.Getenv("DEBUG_EXPORT_IND") == "1" && symbol == "MOODENGUSDT" {
		debugExportIndicators(klines1h, minLen) // 导出指标供与 TV 逐 bar 对照
	}
	return trimToCount(all, count)
}

// LiveSignalsFromBacktest 用回测引擎计算实盘信号，只返回最近 1 根 bar 的信号（与扫描整点 2 分对齐，保证同一次推送均为同一小时）
// 可传 allSignals 复用 BacktestSignals 结果，避免重复遍历 K 线
func LiveSignalsFromBacktest(symbol string, klines []binance.Kline, opts BacktestOpts, reuseSignals []*Signal) []*Signal {
	minLen := 250
	if len(klines) < minLen {
		return nil
	}
	n := len(klines)
	// 仅最近 1 根 bar（最后一根已收盘），同一小时报表
	cutoff := klines[n-1].OpenTime
	if reuseSignals != nil {
		var recent []*Signal
		for _, s := range reuseSignals {
			if s.Time.UnixMilli() >= cutoff {
				recent = append(recent, s)
			}
		}
		return recent
	}
	adxLimit := opts.ADXLimit
	if adxLimit <= 0 {
		adxLimit = ADXLimit
	}
	adxRising := opts.ADXRequireRising
	tfLabel := opts.Timeframe
	if tfLabel == "" {
		tfLabel = "1H"
	}
	store := NewPositionStore()
	lastCmdBar := -1
	var recent []*Signal
	for i := minLen; i < n; i++ {
		canExecute := i > lastCmdBar
		sigs := check1HLongAtBar(symbol, klines, i, store, tfLabel, canExecute)
		executed := false
		for _, s := range sigs {
			barIdx := i
			if (s.Type == SignalLongMain || s.Type == SignalLongAdd) && i+1 < n {
				barIdx = i + 1
				lastCmdBar = i
				executed = true
			}
			s.Time = signalTime(klines[barIdx], s.Type)
			if i >= n-1 {
				s.Symbol = symbol
				recent = append(recent, s)
			}
		}
		canExecuteShort := i > lastCmdBar && !executed
		sigs = checkShortAtBar(symbol, klines, i, store, tfLabel, adxLimit, adxRising, canExecuteShort)
		for _, s := range sigs {
			barIdx := i
			if (s.Type == SignalShortMain || s.Type == SignalShortAdd) && i+1 < n {
				barIdx = i + 1
				lastCmdBar = i
			}
			s.Time = signalTime(klines[barIdx], s.Type)
			if i >= n-1 {
				s.Symbol = symbol
				recent = append(recent, s)
			}
		}
	}
	return recent
}

// debugPrevOKAroundTarget 输出 02-10 06:00~12:00 每 bar 的 prevOK（前 bar 满足则本 bar open 成交）
func debugPrevOKAroundTarget(klines []binance.Kline, adxLim int, adxRising bool) {
	highs, lows, closes, volumes := klineToSlices(klines)
	usEast, _ := time.LoadLocation("America/New_York")
	// 找 02-10 05:00 到 02-10 13:00 的 bar 索引
	var targetIdxs []int
	for i, k := range klines {
		t := time.UnixMilli(k.OpenTime).UTC()
		if t.Month() == 2 && t.Day() == 10 && t.Hour() >= 5 && t.Hour() <= 13 {
			targetIdxs = append(targetIdxs, i)
		}
	}
	if len(targetIdxs) == 0 {
		return
	}
	log.Printf("\n=== 02-10 附近空底仓 prevOK（前bar满足→本bar open成交）===")
	for _, i := range targetIdxs {
		if i <= 0 {
			continue
		}
		prevLB := indicatorAtBar(lows, len(closes), i-1, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
		prevADX, prevADXPrev := dmiAtBar(highs, lows, closes, i-1)
		prevVolMA := indicatorAtBar(volumes, len(closes), i-1, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
		prevEMA := indicatorAtBar(closes, len(closes), i-1, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
		prevRSI := indicatorAtBar(closes, len(closes), i-1, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
		prevC, prevO := closes[i-1], klines[i-1].Open
		prevBase := prevADX > float64(ADXLimit) && prevADX > prevADXPrev && prevVolMA > 0
		prevOK := prevC < prevLB && prevC < prevEMA && prevRSI < 45 && prevC < prevO && prevBase
		tCur := time.UnixMilli(klines[i].OpenTime).UTC()
		tPrev := time.UnixMilli(klines[i-1].OpenTime).UTC()
		tPrevUS := time.UnixMilli(klines[i-1].OpenTime).In(usEast)
		log.Printf("  [%d] 本bar %s UTC | 前bar %s UTC (%s 美东) C=%.4f LB=%.4f C<LB=%v EMA=%.4f C<E=%v RSI=%.1f<45=%v C<O=%v 基滤=%v => prevOK=%v",
			i, tCur.Format("01-02 15:04"), tPrev.Format("01-02 15:04"), tPrevUS.Format("15:04"), prevC, prevLB, prevC < prevLB, prevEMA, prevC < prevEMA, prevRSI, prevRSI < 45, prevC < prevO, prevBase, prevOK)
	}
	log.Println("=== prevOK 结束（TV 目标：02-10 11:00 前bar=10:00 应满足）===")
}

// debugTargetBars 按 TV 目标时间输出 prevOK 与加仓条件，便于对齐
func debugTargetBars(symbol string, klines []binance.Kline, adxLim int, adxRising bool) {
	// MYX TV: 02-10 13:00 空底仓, 02-10 20:00 空加仓 (UTC)
	targets := map[string][]struct{ shortHour, addHour, longHour int }{
		"MYXUSDT": {{12, 19, 9}}, // 空底仓前bar=12→fill13, 加仓前bar=19→fill20, 多底仓前bar=9→fill10
	}
	hrs, ok := targets[symbol]
	if !ok {
		return
	}
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	for _, h := range hrs {
		log.Printf("\n=== %s TV 目标：空底仓 02-10 13:00 / 空加仓 02-10 20:00 (UTC) ===", symbol)
		for i, k := range klines {
			t := time.UnixMilli(k.OpenTime).UTC()
			if t.Month() != 2 || t.Day() != 10 {
				continue
			}
			if t.Hour() < 10 || t.Hour() > 21 {
				continue
			}
			if i <= 0 || i >= n {
				continue
			}
			prevUB := indicatorAtBar(highs, n, i-1, func(h []float64) float64 { return indicator.Highest(h, DonchianLen, 1) })
			prevLB := indicatorAtBar(lows, n, i-1, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
			prevADX, prevADXPrev := dmiAtBar(highs, lows, closes, i-1)
			prevVolMA := indicatorAtBar(volumes, n, i-1, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
			prevEMA := indicatorAtBar(closes, n, i-1, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
			prevRSI := indicatorAtBar(closes, n, i-1, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
			prevC, prevO := closes[i-1], klines[i-1].Open
			prevBase := prevADX > float64(ADXLimit) && prevADX > prevADXPrev && prevVolMA > 0
			prevOK := prevC < prevLB && prevC < prevEMA && prevRSI < 45 && prevC < prevO && prevBase
			prevLongOK := prevC > prevUB && prevC > prevEMA && prevBase
			tCur := time.UnixMilli(klines[i].OpenTime).UTC()
			tPrev := time.UnixMilli(klines[i-1].OpenTime).UTC()
			mark := ""
			if tCur.Hour() == h.shortHour+1 {
				mark = " <-- 空底仓fill"
			} else if tCur.Hour() == h.addHour+1 {
				mark = " <-- 空加仓fill"
			} else if tCur.Hour() == h.longHour+1 {
				mark = " <-- 多底仓fill"
			}
			log.Printf("  [%d] 本bar %s | 前bar %s prevShortOK=%v prevLongOK=%v (C=%.4f UB=%.4f LB=%.4f)%s",
				i, tCur.Format("15:04"), tPrev.Format("15:04"), prevOK, prevLongOK, prevC, prevUB, prevLB, mark)
			if tCur.Hour() == h.addHour+1 && h.addHour > 0 {
				prevAtr := atrAtBar(highs, lows, closes, i-1)
				log.Printf("       加仓: prevClose=%.4f prevAtr=%.4f 需 prevC < avg-prevAtr 本bar O=%.4f", prevC, prevAtr, klines[i].Open)
			}
		}
	}
}

// debugMyxConditionBars 输出条件 bar 与成交 bar 的完整数据，便于与 TV 逐项对照
// 逻辑：上一柱子满足条件 → 下一柱子 open 成交。故 空底仓 13:00 成交 = 12:00 满足条件；空加仓 20:00 成交 = 19:00 满足条件
func debugMyxConditionBars(symbol string, klines []binance.Kline, adxLim int) {
	if symbol != "MYXUSDT" {
		return
	}
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	type barInfo struct {
		idx int
		t   string
	}
	// 找 02-10 12:00 13:00 19:00 20:00 的 bar 索引
	var bars map[string]barInfo
	for i, k := range klines {
		t := time.UnixMilli(k.OpenTime).UTC()
		if t.Month() != 2 || t.Day() != 10 {
			continue
		}
		if bars == nil {
			bars = make(map[string]barInfo)
		}
		switch t.Hour() {
		case 12:
			bars["cond_short"] = barInfo{i, "12:00"}
		case 13:
			bars["fill_short"] = barInfo{i, "13:00"}
		case 19:
			bars["cond_add"] = barInfo{i, "19:00"}
		case 20:
			bars["fill_add"] = barInfo{i, "20:00"}
		}
	}
	if bars == nil {
		return
	}
	log.Printf("\n=== MYX 条件 bar vs 成交 bar（与 TV 对照）===")
	log.Printf("规则：上一 bar 满足条件 → 本 bar open 成交")
	// 关键：为何我们在 10:00 开空而 TV 在 13:00？需检查 09:00 是否开多（开多会阻挡开空）
	for i, k := range klines {
		t := time.UnixMilli(k.OpenTime).UTC()
		if t.Month() == 2 && t.Day() == 10 && t.Hour() == 9 {
			prevUB := indicatorAtBar(highs, n, i, func(h []float64) float64 { return indicator.Highest(h, DonchianLen, 1) })
			prevLB := indicatorAtBar(lows, n, i, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
			prevEMA := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
			prevRSI := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
			prevADX, prevADXPrev := dmiAtBar(highs, lows, closes, i)
			prevVolMA := indicatorAtBar(volumes, n, i, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
			prevC, prevO := closes[i], klines[i].Open
			prevBase := prevADX > float64(ADXLimit) && prevADX > prevADXPrev && prevVolMA > 0
			prevLongOK := prevC > prevUB && prevC > prevEMA && prevBase
			prevShortOK := prevC < prevLB && prevC < prevEMA && prevRSI < 45 && prevC < prevO && prevBase
			log.Printf("\n【关键】条件 bar [idx=%d] %s UTC（prevOK→下一 bar open 成交）", i, t.Format("01-02 15:04"))
			log.Printf("  O=%.3f H=%.3f L=%.3f C=%.3f | LB上=%.3f LB下=%.3f EMA=%.3f RSI=%.3f ADX=%.3f 基滤=%v",
				prevO, highs[i], lows[i], prevC, prevUB, prevLB, prevEMA, prevRSI, prevADX, prevBase)
			log.Printf("  prevLongOK=%v (C>UB=%v C>EMA=%v) | prevShortOK=%v (C<LB=%v C<EMA=%v RSI<45=%v 阴线=%v)",
				prevLongOK, prevC > prevUB, prevC > prevEMA, prevShortOK, prevC < prevLB, prevC < prevEMA, prevRSI < 45, prevC < prevO)
			log.Printf("  => 若 prevShortOK 则 10:00 开空；若 prevLongOK 则 10:00 开多(阻挡开空)")
			break
		}
	}
	// 空底仓：条件 bar=12:00, 成交 bar=13:00
	if c, ok := bars["cond_short"]; ok {
		i := c.idx
		if i > 0 && i < n {
			// 条件 bar 12:00 的指标。Pine 空底仓: close < lower_band and close < ema and rsi<45 and close<open and base_filters
			// lower_band at 12:00 = ta.lowest(low,30)[1] at 12:00 = ta.lowest at 11:00
			prevLB := indicatorAtBar(lows, n, i, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
			emaAt12 := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
			rsiAt12 := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
			adxAt12, adxPrev12 := dmiAtBar(highs, lows, closes, i)
			volMA12 := indicatorAtBar(volumes, n, i, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
			base12 := adxAt12 > float64(ADXLimit) && adxAt12 > adxPrev12 && volMA12 > 0
			oC, oH, oL, oO := closes[i], highs[i], lows[i], klines[i].Open
			prevOK := oC < prevLB && oC < emaAt12 && rsiAt12 < 45 && oC < oO && base12
			log.Printf("\n【空底仓】条件 bar 12:00 (前bar满足→13:00 open成交)")
			log.Printf("  12:00 O=%.3f H=%.3f L=%.3f C=%.3f", oO, oH, oL, oC)
			log.Printf("  LB下轨=%.3f (ta.lowest@11:00) EMA200=%.3f RSI=%.3f ADX=%.3f 基滤=%v", prevLB, emaAt12, rsiAt12, adxAt12, base12)
			log.Printf("  C<LB=%v C<EMA=%v RSI<45=%v 阴线=%v => prevShortOK=%v", oC < prevLB, oC < emaAt12, rsiAt12 < 45, oC < oO, prevOK)
		}
	}
	if f, ok := bars["fill_short"]; ok {
		i := f.idx
		if i < n {
			k := klines[i]
			ubAt13 := indicatorAtBar(highs, n, i, func(h []float64) float64 { return indicator.Highest(h, DonchianLen, 1) })
			lbAt13 := indicatorAtBar(lows, n, i, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
			_, _, adx13 := indicator.DMI(highs[:i+1], lows[:i+1], closes[:i+1], DMIPeriod, DMIPeriod, 0)
			ema13 := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
			rsi13 := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
			log.Printf("\n【空底仓】成交 bar 13:00 当前K")
			log.Printf("  程序: O=%.3f H=%.3f L=%.3f C=%.3f | LB上=%.3f LB下=%.3f RSI=%.3f EMA200=%.3f ADX=%.3f",
				k.Open, k.High, k.Low, k.Close, ubAt13, lbAt13, rsi13, ema13, adx13)
			log.Printf("  TV:   O=5.632 H=5.717 L=5.547 C=5.555 | LB上=6.508 LB下=5.629 RSI=26.777 EMA=6.119 ADX=23.441")
		}
	}
	// 空加仓：条件 bar=19:00, 成交 bar=20:00. 条件: prevClose < avg - prevAtr
	if c, ok := bars["cond_add"]; ok {
		i := c.idx
		if i > 0 && i < n {
			prevC := closes[i]
			prevAtr := atrAtBar(highs, lows, closes, i)
			prevLB := indicatorAtBar(lows, n, i, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
			log.Printf("\n【空加仓】条件 bar 19:00 (前bar满足→20:00 open成交)")
			log.Printf("  19:00 O=%.3f H=%.3f L=%.3f C=%.3f", klines[i].Open, highs[i], lows[i], prevC)
			log.Printf("  LB下轨=%.3f prevAtr=%.3f 需 prevC<avg-prevAtr (avg=空底仓均价)", prevLB, prevAtr)
		}
	}
	if f, ok := bars["fill_add"]; ok {
		i := f.idx
		if i < n {
			k := klines[i]
			ubAt20 := indicatorAtBar(highs, n, i, func(h []float64) float64 { return indicator.Highest(h, DonchianLen, 1) })
			lbAt20 := indicatorAtBar(lows, n, i, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
			_, _, adx20 := indicator.DMI(highs[:i+1], lows[:i+1], closes[:i+1], DMIPeriod, DMIPeriod, 0)
			ema20 := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
			rsi20 := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
			log.Printf("\n【空加仓】成交 bar 20:00 当前K")
			log.Printf("  程序: O=%.3f H=%.3f L=%.3f C=%.3f | LB上=%.3f LB下=%.3f RSI=%.3f EMA=%.3f ADX=%.3f",
				k.Open, k.High, k.Low, k.Close, ubAt20, lbAt20, rsi20, ema20, adx20)
			log.Printf("  TV:   O=5.418 H=5.472 L=5.356 C=5.434 | LB上=6.274 LB下=5.386 RSI=30.364 EMA=6.081 ADX=27.253")
		}
	}
	log.Printf("\n=== 对照结束（若程序与 TV 的 O/H/L/C 或 LB 不一致，可能是数据源差异）===")
}

// debugSonLongBars SONIC 02-10 多底仓06:00/多加仓20:00 条件诊断，与 TV 数据对照
func debugSonLongBars(symbol string, klines []binance.Kline, start int) {
	if symbol != "SONICUSDT" {
		return
	}
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	// 找 02-10 05,06,19,20 的 idx
	var idx05, idx06, idx19, idx20 int = -1, -1, -1, -1
	for i, k := range klines {
		t := time.UnixMilli(k.OpenTime).UTC()
		if t.Year() == 2026 && t.Month() == 2 && t.Day() == 10 {
			switch t.Hour() {
			case 5:
				idx05 = i
			case 6:
				idx06 = i
			case 19:
				idx19 = i
			case 20:
				idx20 = i
			}
		}
	}
	if idx05 < 0 || idx06 < 0 {
		log.Printf("\n=== SONIC 02-10 多底仓：未找到 05:00/06:00 bar ===")
		return
	}
	log.Printf("\n=== SONIC 02-10 多底仓/多加仓 诊断（TV: 06:00多底仓 20:00多加仓）===")
	// 重放至 idx05 前，看 store 状态
	store := NewPositionStore()
	adxLim, adxRising := ADXLimit, true
	for i := start; i < idx06; i++ {
		check1HLongAtBar(symbol, klines[:i+1], i, store, "1H", true)
		checkShortAtBar(symbol, klines[:i+1], i, store, "1H", adxLim, adxRising, true)
	}
	hasShortAt05 := store.HasShort(symbol)
	// 多底仓条件：条件 bar 05:00 满足 C>UB && C>EMA && base，06:00 open 成交
	if idx05 > 0 {
		prevUBat05 := indicatorAtBar(highs, n, idx05, func(h []float64) float64 { return indicator.Highest(h, DonchianLen, 1) })
		prevEMAat05 := indicatorAtBar(closes, n, idx05, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
		adx05, adxPrev05 := dmiAtBar(highs, lows, closes, idx05)
		volMA05 := indicatorAtBar(volumes, n, idx05, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
		c05 := closes[idx05]
		base05 := adx05 > float64(ADXLimit) && adx05 > adxPrev05 && volMA05 > 0
		longOK05 := c05 > prevUBat05 && c05 > prevEMAat05 && base05
		t05 := time.UnixMilli(klines[idx05].OpenTime).UTC().Format("01-02 15:04")
		log.Printf("【条件 bar 05:00】%s O=%.5f H=%.5f L=%.5f C=%.5f", t05, klines[idx05].Open, highs[idx05], lows[idx05], c05)
		log.Printf("  UB=%.5f LB=%.5f EMA=%.5f RSI=%.2f ADX=%.2f 基滤=%v", prevUBat05,
			indicatorAtBar(lows, n, idx05, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) }),
			prevEMAat05, indicatorAtBar(closes, n, idx05, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) }), adx05, base05)
		log.Printf("  prevLongOK(C>UB&&C>EMA&&base)=%v (C>UB=%v C>EMA=%v)", longOK05, c05 > prevUBat05, c05 > prevEMAat05)
		log.Printf("  store.HasShort=%v (若 true 则阻挡开多)", hasShortAt05)
	}
	if idx06 < n {
		k := klines[idx06]
		log.Printf("\n【成交 bar 06:00】O=%.5f H=%.5f L=%.5f C=%.5f", k.Open, k.High, k.Low, k.Close)
		log.Printf("  TV 参考: O=0.04725 H=0.04789 L=0.04469 C=0.04539")
	}
	if idx19 > 0 && idx20 < n {
		// 多加仓：条件 bar 19:00，成交 20:00，条件 prevC > avg + prevAtr
		store2 := NewPositionStore()
		for i := start; i <= idx20; i++ {
			check1HLongAtBar(symbol, klines[:i+1], i, store2, "1H", true)
			checkShortAtBar(symbol, klines[:i+1], i, store2, "1H", adxLim, adxRising, true)
		}
		pos := store2.GetLong(symbol)
		prevC19 := closes[idx19]
		prevAtr19 := atrAtBar(highs, lows, closes, idx19)
		k20 := klines[idx20]
		log.Printf("\n【条件 bar 19:00 / 成交 20:00】pos=%v", pos != nil)
		if pos != nil {
			addCond := prevC19 > pos.AvgPrice+prevAtr19
			log.Printf("  prevC(19)=%.5f avg=%.5f prevAtr=%.5f 需 prevC>avg+atr => addOK=%v", prevC19, pos.AvgPrice, prevAtr19, addCond)
		}
		log.Printf("  20:00 O=%.5f H=%.5f L=%.5f C=%.5f | TV: O=0.05059 H=0.05352 L=0.04990 C=0.05075", k20.Open, k20.High, k20.Low, k20.Close)
	}
	log.Println("=== SONIC 多单诊断结束 ===")
}

// debugSonShortExit SONIC 02-05 空仓：TV 应在 02-05 21:00 恐慌收割、02-06 13:00 Exit_Short
func debugSonShortExit(symbol string, klines []binance.Kline, start int) {
	if symbol != "SONICUSDT" {
		return
	}
	highs, lows, closes, _ := klineToSlices(klines)
	n := len(closes)
	// 找 02-05 20,21 和 02-06 12,13 的 idx
	type bar struct {
		idx int
		t   string
	}
	var bars []bar
	for i, k := range klines {
		t := time.UnixMilli(k.OpenTime).UTC()
		if (t.Month() == 2 && t.Day() == 5 && (t.Hour() == 20 || t.Hour() == 21)) ||
			(t.Month() == 2 && t.Day() == 6 && (t.Hour() == 12 || t.Hour() == 13)) {
			bars = append(bars, bar{i, t.Format("01-02 15:04")})
		}
	}
	if len(bars) < 4 {
		log.Printf("\n=== SONIC 02-05/02-06 空仓诊断：未找到目标 bar ===")
		return
	}
	log.Printf("\n=== SONIC 02-05 空仓 21:00恐慌 / 02-06 13:00 Exit_Short 诊断 ===")
	log.Printf("  恐慌: RSI<%d 时平50%% | 出场: SuperTrend flip(prevDir=-1→stDir=1) 或 dir=-1且C>ST", PanicRSILimit)
	for _, b := range bars {
		rsi := indicatorAtBar(closes, n, b.idx, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
		st, stDir := stAndDirAtBar(highs, lows, closes, b.idx, STFactorShort)
		prevDir := -2
		if b.idx > 0 {
			_, prevDir = stAndDirAtBar(highs, lows, closes, b.idx-1, STFactorShort)
		}
		panicOK := rsi < float64(PanicRSILimit)
		flip := prevDir == -1 && stDir == 1
		exitA := stDir == -1 && closes[b.idx] > st
		log.Printf("  [%d] %s | C=%.4f RSI=%.2f RSI<20=%v | ST=%.4f dir=%d prevDir=%d flip=%v (dir=-1&C>ST)=%v",
			b.idx, b.t, closes[b.idx], rsi, panicOK, st, stDir, prevDir, flip, exitA)
	}
	log.Println("=== SONIC 空仓出场诊断结束 ===")
}

// debugSonExitCompare SONIC 出场校准：TV 多应在 01-25 19:00 出场、空应在 02-06 13:00 出场
func debugSonExitCompare(symbol string, klines []binance.Kline, start int) {
	if symbol != "SONICUSDT" {
		return
	}
	highs, lows, closes, _ := klineToSlices(klines)
	n := len(closes)
	store := NewPositionStore()

	// 1. 多单：01-25 14:00 多底仓，TV 应在 01-25 19:00 出场
	log.Printf("\n=== SONIC 多单出场校准（01-25 14:00 多底仓 → TV 01-25 19:00 出场）===")
	log.Printf("  对比：st_long 用 idx vs idx-1 | L<trailStop 即出场 | 与 TV 逐 bar 核对")
	for i := start; i < n; i++ {
		t := time.UnixMilli(klines[i].OpenTime).UTC()
		if !(t.Month() == 1 && t.Day() == 25 && t.Hour() >= 14 && t.Hour() <= 20) {
			check1HLongAtBar(symbol, klines, i, store, "1H", true)
			checkShortAtBar(symbol, klines, i, store, "1H", ADXLimit, true, true)
			continue
		}
		pos := store.GetLong(symbol)
		if pos == nil {
			check1HLongAtBar(symbol, klines, i, store, "1H", true)
			checkShortAtBar(symbol, klines, i, store, "1H", ADXLimit, true, true)
			continue
		}
		o, h, l, c := klines[i].Open, highs[i], lows[i], closes[i]
		if h > pos.HighSinceEntry {
			pos.HighSinceEntry = h
		}
		stCur := stAtBar(highs, lows, closes, i, STFactorLong)
		stPrev := 0.0
		if i > 0 {
			stPrev = stAtBar(highs, lows, closes, i-1, STFactorLong)
		}
		trail := pos.HighSinceEntry * (1 - LongTrailPct)
		trailCur := trail
		if stCur > 0 && stCur < c && stCur > trail {
			trailCur = stCur
		}
		trailPrev := trail
		if stPrev > 0 && stPrev < c && stPrev > trail {
			trailPrev = stPrev
		}
		exitCur := l < trailCur
		exitPrev := l < trailPrev
		log.Printf("  [%d] %s O=%.4f H=%.4f L=%.4f C=%.4f | stCur=%.4f stPrev=%.4f trail=%.4f trailCur=%.4f trailPrev=%.4f | L<cur=%v L<prev=%v",
			i, t.Format("01-02 15:04"), o, h, l, c, stCur, stPrev, trail, trailCur, trailPrev, exitCur, exitPrev)
		check1HLongAtBar(symbol, klines, i, store, "1H", true)
		checkShortAtBar(symbol, klines, i, store, "1H", ADXLimit, true, true)
	}
	log.Println("=== 多单校准结束 ===")

	// 2. 空单：02-05 11:00 空底仓，TV 应在 02-06 13:00 出场（需继续推进 store 到 02-05）
	log.Printf("\n=== SONIC 空单出场校准（02-05 11:00 空底仓 → TV 02-06 13:00 出场）===")
	log.Printf("  对比：H>stShort 或 flip | 与 TV 逐 bar 核对")
	for i := start; i < n; i++ {
		t := time.UnixMilli(klines[i].OpenTime).UTC()
		inShortRange := (t.Month() == 2 && t.Day() == 5 && t.Hour() >= 11) || (t.Month() == 2 && t.Day() == 6 && t.Hour() <= 14)
		if !inShortRange {
			check1HLongAtBar(symbol, klines, i, store, "1H", true)
			checkShortAtBar(symbol, klines, i, store, "1H", ADXLimit, true, true)
			continue
		}
		pos := store.GetShort(symbol)
		if pos == nil {
			check1HLongAtBar(symbol, klines, i, store, "1H", true)
			checkShortAtBar(symbol, klines, i, store, "1H", ADXLimit, true, true)
			continue
		}
		h := highs[i]
		stShort, stDir := stAndDirAtBar(highs, lows, closes, i, STFactorShort)
		prevDir := -2
		if i > 0 {
			_, prevDir = stAndDirAtBar(highs, lows, closes, i-1, STFactorShort)
		}
		prevST, prevHigh := 0.0, 0.0
		if i > 0 {
			prevST, _ = stAndDirAtBar(highs, lows, closes, i-1, STFactorShort)
			prevHigh = highs[i-1]
		}
		exitA := stDir == -1 && h > stShort
		exitB := prevDir == -1 && stDir == 1
		exitC := i > 0 && prevDir == -1 && prevHigh > prevST
		log.Printf("  [%d] %s H=%.4f | ST=%.4f dir=%d prevDir=%d | exitA(H>ST)=%v exitB(flip)=%v exitC(prevH>prevST)=%v",
			i, t.Format("01-02 15:04"), h, stShort, stDir, prevDir, exitA, exitB, exitC)
		check1HLongAtBar(symbol, klines, i, store, "1H", true)
		checkShortAtBar(symbol, klines, i, store, "1H", ADXLimit, true, true)
	}
	log.Println("=== 空单校准结束 ===")
}

// debugTVDataCompare 输出 01-25 18/19 点、02-06 12/13 点与 TV 用户提供数据的逐项对照
func debugTVDataCompare(symbol string, klines []binance.Kline) {
	if symbol != "SONICUSDT" {
		return
	}
	highs, lows, closes, _ := klineToSlices(klines)
	n := len(closes)
	targets := []struct {
		month, day, hour int
		label            string
	}{
		{1, 25, 18, "01-25 18:00"},
		{1, 25, 19, "01-25 19:00"},
		{2, 6, 12, "02-06 12:00"},
		{2, 6, 13, "02-06 13:00"},
	}
	log.Printf("\n=== SONIC 与 TV 数据对照（用户提供的 TV 值）===")
	log.Printf("  TV 01-25 18:00: UB=0.07229 LB=0.06320 EMA=0.06662 RSI=45.02 ADX=21.37 | O=0.06816 H=0.06816 L=0.06536 C=0.06601")
	log.Printf("  TV 01-25 19:00: UB=0.07229 LB=0.06320 EMA=0.06660 RSI=38.55 ADX=21.09 | O=0.06604 H=0.06613 L=0.06358 C=0.06410")
	log.Printf("  TV 02-06 12:00: UB=0.04449 LB=0.03354 EMA=0.04816 RSI=46.43 ADX=53.04 | O=0.03897 H=0.03920 L=0.03872 C=0.03911")
	log.Printf("  TV 02-06 13:00: UB=0.04449 LB=0.03354 EMA=0.04807 RSI=51.05 ADX=50.59 | O=0.03912 H=0.03989 L=0.03890 C=0.03969")
	for _, tgt := range targets {
		idx := -1
		for i, k := range klines {
			t := time.UnixMilli(k.OpenTime).UTC()
			if t.Month() == time.Month(tgt.month) && t.Day() == tgt.day && t.Hour() == tgt.hour {
				idx = i
				break
			}
		}
		if idx < 0 || idx >= n {
			log.Printf("  [%s] 未找到 bar", tgt.label)
			continue
		}
		ub := indicatorAtBar(highs, n, idx, func(h []float64) float64 { return indicator.Highest(h, DonchianLen, 1) })
		lb := indicatorAtBar(lows, n, idx, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
		ema := indicatorAtBar(closes, n, idx, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
		rsi := indicatorAtBar(closes, n, idx, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
		adx, _ := dmiAtBar(highs, lows, closes, idx)
		stLong, dirLong := stAndDirAtBar(highs, lows, closes, idx, STFactorLong)
		stShort, dirShort := stAndDirAtBar(highs, lows, closes, idx, STFactorShort)
		o, h, l, c := klines[idx].Open, highs[idx], lows[idx], closes[idx]
		log.Printf("  本程 %s: UB=%.5f LB=%.5f EMA=%.5f RSI=%.2f ADX=%.2f | O=%.5f H=%.5f L=%.5f C=%.5f | stLong=%.4f dirLong=%d stShort=%.4f dirShort=%d",
			tgt.label, ub, lb, ema, rsi, adx, o, h, l, c, stLong, dirLong, stShort, dirShort)
	}
	log.Println("=== TV 数据对照结束 ===")
}

// debugPippinShort PIPPIN TV: 01-31 18:00 空底仓, 21:00 空加仓, 02-01 16:00 Exit_Short
func debugPippinShort(symbol string, klines []binance.Kline, start int) {
	if symbol != "PIPPINUSDT" {
		return
	}
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	adxLim, adxRising := ADXLimit, true
	// 找 01-31 17,18,20,21 和 02-01 15,16,17
	type bar struct {
		idx int
		t   string
	}
	var bars []bar
	for i, k := range klines {
		t := time.UnixMilli(k.OpenTime).UTC()
		if (t.Month() == 1 && t.Day() == 31 && t.Hour() >= 20) ||
			(t.Month() == 2 && t.Day() == 1 && t.Hour() <= 17) {
			bars = append(bars, bar{i, t.Format("01-02 15:04")})
		}
	}
	if len(bars) < 4 {
		return
	}
	log.Printf("\n=== PIPPIN TV: 01-31 18:00空底仓 21:00加仓 02-01 16:00 Exit_Short 诊断 ===")
	store := NewPositionStore()
	for i := start; i < len(klines); i++ {
		check1HLongAtBar(symbol, klines[:i+1], i, store, "1H", true)
		checkShortAtBar(symbol, klines[:i+1], i, store, "1H", adxLim, adxRising, true)
	}
	for _, b := range bars {
		if b.idx <= 0 {
			continue
		}
		prevLB := indicatorAtBar(lows, n, b.idx-1, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
		prevEMA := indicatorAtBar(closes, n, b.idx-1, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
		prevADX, prevADXPrev := dmiAtBar(highs, lows, closes, b.idx-1)
		prevVolMA := indicatorAtBar(volumes, n, b.idx-1, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
		prevC, prevO := closes[b.idx-1], klines[b.idx-1].Open
		prevRSI := indicatorAtBar(closes, n, b.idx-1, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
		prevBase := prevADX > float64(ADXLimit) && prevADX > prevADXPrev && prevVolMA > 0
		prevShortOK := prevC < prevLB && prevC < prevEMA && prevRSI < 45 && prevC < prevO && prevBase
		rsi := indicatorAtBar(closes, n, b.idx, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
		_, stDir := stAndDirAtBar(highs, lows, closes, b.idx, STFactorShort)
		log.Printf("  [%d] %s | prevShortOK=%v | RSI=%.2f RSI>45=%v prevRSI=%.2f 恐慌(prevRSI<20)=%v | ST dir=%d",
			b.idx, b.t, prevShortOK, rsi, rsi > 45, prevRSI, prevRSI < float64(PanicRSILimit), stDir)
	}
	log.Println("=== PIPPIN 空仓诊断结束 ===")
}

// debugTraceLongAddExitBars 追踪多单加仓/出场 bar 的逻辑，便于与 TV 对照（同一 bar 同时加仓+出场时）
func debugTraceLongAddExitBars(symbol string, klines []binance.Kline, all []*Signal, start int) {
	highs, lows, closes, _ := klineToSlices(klines)
	n := len(closes)
	store := NewPositionStore()
	log.Printf("\n=== [%s] 多单加仓/出场 bar 追踪（供与 TV 对照）===", symbol)
	for i := start; i < n; i++ {
		posBefore := store.GetLong(symbol)
		if posBefore != nil {
			_ = posBefore
		}
		sigs := check1HLongAtBar(symbol, klines, i, store, "1H", true)
		for _, s := range sigs {
			if s.Type == SignalLongAdd || s.Type == SignalLongExit {
				tStr := time.UnixMilli(klines[i].OpenTime).UTC().Format("01-02 15:04")
				if s.Type == SignalLongExit && posBefore != nil {
					hSince := posBefore.HighSinceEntry
					if highs[i] > hSince {
						hSince = highs[i]
					}
					stLong := stAtBar(highs, lows, closes, i, STFactorLong)
					trailStop := hSince * (1 - LongTrailPct)
					if stLong > 0 {
						trailStop = math.Max(stLong, trailStop)
					}
					log.Printf("  %s 多出场 | O=%.4f H=%.4f L=%.4f C=%.4f | HighSince=%.4f trailStop=%.4f stLong=%.4f | L(%.4f)<trail=%v",
						tStr, klines[i].Open, highs[i], lows[i], closes[i],
						hSince, trailStop, stLong, lows[i], lows[i] < trailStop)
				} else if s.Type == SignalLongAdd && i+1 < n {
					log.Printf("  %s 多加仓(成交下一bar) | 条件bar C=%.4f | 成交价=%.4f",
						tStr, closes[i], klines[i+1].Open)
				}
				break
			}
		}
	}
	log.Println("=== 若 L<trail 为 true 则本地会出场；若 TV 未出场，请对照 O/H/L/C 与 TV 是否一致 ===")
}

// debugPippinLong PIPPIN TV: 02-10 05:00 多底仓, 10:00 多加仓, 还没平。诊断为何回测在 06:00 误出场
func debugPippinLong(symbol string, klines []binance.Kline, start int) {
	if symbol != "PIPPINUSDT" {
		return
	}
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	var targetIdxs []int
	for i, k := range klines {
		t := time.UnixMilli(k.OpenTime).UTC()
		if t.Month() == 2 && t.Day() == 10 && t.Hour() >= 5 && t.Hour() <= 12 && i >= start {
			targetIdxs = append(targetIdxs, i)
		}
	}
	if len(targetIdxs) == 0 {
		return
	}
	log.Printf("\n=== PIPPIN TV: 02-10 05:00多底仓 10:00多加仓 诊断（为何 06:00 误出场）===")
	store := NewPositionStore()
	for _, idx := range targetIdxs {
		if idx >= n {
			continue
		}
		tStr := time.UnixMilli(klines[idx].OpenTime).UTC().Format("01-02 15:04")
		pos := store.GetLong(symbol)
		stLong := stAtBar(highs, lows, closes, idx, STFactorLong)
		o, h, l, c := klines[idx].Open, highs[idx], lows[idx], closes[idx]
		if pos == nil {
			if idx > 0 {
				prevUB := indicatorAtBar(highs, n, idx-1, func(h []float64) float64 { return indicator.Highest(h, DonchianLen, 1) })
				prevC := closes[idx-1]
				prevADX, prevADXPrev := dmiAtBar(highs, lows, closes, idx-1)
				prevVolMA := indicatorAtBar(volumes, n, idx-1, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
				prevEMA := indicatorAtBar(closes, n, idx-1, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
				prevBase := prevADX > float64(ADXLimit) && prevADX > prevADXPrev && prevVolMA > 0
				prevLongOK := prevC > prevUB && prevC > prevEMA && prevBase
				log.Printf("  [%d] %s O=%.4f H=%.4f L=%.4f C=%.4f | stLong=%.4f | prevLongOK=%v",
					idx, tStr, o, h, l, c, stLong, prevLongOK)
			}
		} else {
			hSince := pos.HighSinceEntry
			if h > hSince {
				hSince = h
			}
			trailStop := hSince * (1 - LongTrailPct)
			if stLong > 0 {
				trailStop = math.Max(stLong, trailStop)
			}
			wouldExit := c < trailStop
			log.Printf("  [%d] %s O=%.4f H=%.4f L=%.4f C=%.4f | stLong=%.4f HighSince=%.4f trailStop=%.4f C<trail=%v => %s",
				idx, tStr, o, h, l, c, stLong, hSince, trailStop, wouldExit, map[bool]string{true: "出场!", false: "持有"}[wouldExit])
		}
		_ = check1HLongAtBar(symbol, klines[:idx+1], idx, store, "1H", true)
	}
	log.Println("=== PIPPIN 多单诊断结束 ===")
}

// debugPippinOHLCCompare 输出 01-28~02-04 信号对应 bar 的 OHLC，供用户在 TV 上逐根对照
func debugPippinOHLCCompare(symbol string, klines []binance.Kline) {
	if symbol != "PIPPINUSDT" {
		return
	}
	targets := []struct {
		month, day, hour int
		label            string
	}{
		{1, 28, 11, "多出场"},
		{1, 29, 12, "空底仓"},
		{1, 29, 20, "空加仓"},
		{1, 30, 16, "空恐慌"},
		{2, 4, 22, "空出场"},
	}
	log.Printf("\n=== PIPPIN 信号 bar OHLC 对照（Binance Futures，供与 TV 逐 bar 核对）===")
	for _, tgt := range targets {
		for _, k := range klines {
			t := time.UnixMilli(k.OpenTime).UTC()
			if t.Month() == time.Month(tgt.month) && t.Day() == tgt.day && t.Hour() == tgt.hour {
				log.Printf("  %02d-%02d %02d:00 UTC %s | O=%.4f H=%.4f L=%.4f C=%.4f",
					tgt.month, tgt.day, tgt.hour, tgt.label, k.Open, k.High, k.Low, k.Close)
				break
			}
		}
	}
	log.Println("=== 若 O/H/L/C 与 TV 不同=>数据源不一致；相符但信号不同=>策略逻辑差异 ===")
}

// debugPippinSignalTrace 输出 01-28~02-04 各信号的触发条件明细，便于与 TV 逐项对照定位差异
func debugPippinSignalTrace(symbol string, klines []binance.Kline, start int) {
	if symbol != "PIPPINUSDT" {
		return
	}
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	targets := []struct {
		month, day, hour int
		sigType          string
	}{
		{1, 28, 11, "多出场"},
		{1, 29, 12, "空底仓"},
		{1, 29, 20, "空加仓"},
		{1, 30, 16, "空恐慌"},
		{2, 4, 22, "空出场"},
	}
	log.Printf("\n=== PIPPIN 01-28~02-04 信号触发条件明细（与 TV 逐项对照）===")
	for _, tgt := range targets {
		var idx int = -1
		for i, k := range klines {
			t := time.UnixMilli(k.OpenTime).UTC()
			if t.Month() == time.Month(tgt.month) && t.Day() == tgt.day && t.Hour() == tgt.hour {
				idx = i
				break
			}
		}
		if idx < 0 || idx < start {
			continue
		}
		tStr := fmt.Sprintf("%02d-%02d %02d:00", tgt.month, tgt.day, tgt.hour)
		prevLB := indicatorAtBar(lows, n, idx-1, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
		prevC, prevO := closes[idx-1], klines[idx-1].Open
		prevADX, prevADXPrev := dmiAtBar(highs, lows, closes, idx-1)
		prevVolMA := indicatorAtBar(volumes, n, idx-1, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
		prevEMA := indicatorAtBar(closes, n, idx-1, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
		prevRSI := indicatorAtBar(closes, n, idx-1, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
		prevBase := prevADX > float64(ADXLimit) && prevADX > prevADXPrev && prevVolMA > 0
		rsi := indicatorAtBar(closes, n, idx, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
		stShort, stDir := stAndDirAtBar(highs, lows, closes, idx, STFactorShort)
		prevDir := -2
		if idx > 1 {
			_, prevDir = stAndDirAtBar(highs, lows, closes, idx-1, STFactorShort)
		}
		prevShortOK := prevC < prevLB && prevC < prevEMA && prevRSI < 45 && prevC < prevO && prevBase
		flip := prevDir == -1 && stDir == 1
		switch tgt.sigType {
		case "多出场":
			log.Printf("  [%s] %s | 条件: close<trailStop 触发跟踪止盈（需持多仓）", tStr, tgt.sigType)
		case "空底仓":
			log.Printf("  [%s] %s | 前bar条件: C=%.4f LB=%.4f C<LB=%v RSI=%.1f<45=%v 阴线=%v 基滤=%v => prevShortOK=%v",
				tStr, tgt.sigType, prevC, prevLB, prevC < prevLB, prevRSI, prevRSI < 45, prevC < prevO, prevBase, prevShortOK)
		case "空加仓":
			log.Printf("  [%s] %s | 前bar: prevC<pos.AvgPrice-prevATR 且持空未满2单 => 本bar open成交", tStr, tgt.sigType)
		case "空恐慌":
			log.Printf("  [%s] %s | 条件: RSI=%.2f<20 => 恐慌收割50%%", tStr, tgt.sigType, rsi)
		case "空出场":
			log.Printf("  [%s] %s | 条件: prevDir=%d stDir=%d flip=%v (SuperTrend -1→1) | ST=%.4f C=%.4f",
				tStr, tgt.sigType, prevDir, stDir, flip, stShort, closes[idx])
		}
	}
	log.Println("=== 明细结束（TV 图表需设为 UTC、1H、BINANCE FUTURES:PIPPINUSDT）===")
}

func debugPippinFullSignalChain(all []*Signal) {
	log.Printf("\n=== PIPPIN 完整信号链（01-15~02-15，找 01-28 多出场 的前置多底仓）===")
	for i, s := range all {
		t := s.Time.UTC()
		if (t.Month() == 1 && t.Day() >= 15) || (t.Month() == 2 && t.Day() <= 15) {
			log.Printf("  #%d %s | %s @ %.4f | %s", i+1, t.Format("01-02 15:04"), s.Type, s.Price, s.Extra)
		}
	}
	log.Println("=== 完整链结束 ===")
}

// debugPippinWarmupDiagnosis 诊断 01-22/01-23/01-27 错误信号：bar 索引、可用 K 线数、指标 warmup 是否不足
func debugPippinWarmupDiagnosis(klines []binance.Kline, all []*Signal, minLen int) {
	targets := []struct {
		month, day, hour int
		sigType          string
	}{
		{1, 22, 11, "多加仓"},
		{1, 23, 5, "多出场"},
		{1, 27, 15, "空出场"},
	}
	n := len(klines)
	log.Printf("\n=== PIPPIN 错误信号 warmup 诊断（01-22 多加仓、01-23 多出场、01-27 空出场）===")
	log.Printf("  K线总数=%d  minLen=%d  回测从 bar[%d] 开始", n, minLen, minLen)
	log.Printf("  指标 warmup 需求: EMA(200)需~200+   Donchian(30)需30   DMI/ADX(%d)需~50", DMIPeriod)
	for _, tgt := range targets {
		idx := -1
		for i, k := range klines {
			t := time.UnixMilli(k.OpenTime).UTC()
			if t.Month() == time.Month(tgt.month) && t.Day() == tgt.day && t.Hour() == tgt.hour {
				idx = i
				break
			}
		}
		if idx < 0 {
			log.Printf("  [%02d-%02d %02d:00] %s: 未找到对应 bar", tgt.month, tgt.day, tgt.hour, tgt.sigType)
			continue
		}
		barsAtBar := idx + 1
		distFromStart := idx - minLen
		emaOK := barsAtBar >= 250
		log.Printf("  [%02d-%02d %02d:00] %s: bar_idx=%d  可用K线=%d  距起点=%d  EMA(200)暖机=%v",
			tgt.month, tgt.day, tgt.hour, tgt.sigType, idx, barsAtBar, distFromStart, emaOK)
	}
	log.Printf("  假设: 若 K线数不足，bar 越靠前(距最新越远)指标与 TV 差异越大。可试 KLINE_LOOKBACK=1500 或 2000")
	log.Println("=== warmup 诊断结束 ===")
}

func debugTraceShortFlow(klines []binance.Kline, start, adxLim int, adxRising bool) {
	store := NewPositionStore()
	var shorts []*Signal
	for i := start; i < len(klines); i++ {
		longSigs := check1HLongAtBar("", klines[:i+1], i, store, "1H", true) // 先跑多，可能触发开多平空
		for _, s := range longSigs {
			s.Time = time.UnixMilli(klines[i].OpenTime)
			if s.Type == SignalShortExit {
				shorts = append(shorts, s)
			}
		}
		sigs := checkShortAtBar("", klines[:i+1], i, store, "1H", adxLim, adxRising, true)
		for _, s := range sigs {
			s.Time = time.UnixMilli(klines[i].OpenTime)
			if s.Type == SignalShortMain || s.Type == SignalShortAdd || s.Type == SignalShortExit || s.Type == SignalShortPanic {
				shorts = append(shorts, s)
			}
		}
	}
	log.Printf("\n=== 空单信号链（共 %d 个）===", len(shorts))
	for j, s := range shorts {
		t := s.Time.UTC().Format("01-02 15:04")
		log.Printf("  #%d %s | %s @ %.4f", j+1, t, s.Type, s.Price)
	}
	// 检查最后几个是否含 02-10 11:00 空底仓、02-11 00:00 空加仓
	n := len(shorts)
	if n >= 2 {
		t1 := shorts[n-2].Time.UTC().Format("01-02 15:04")
		t2 := shorts[n-1].Time.UTC().Format("01-02 15:04")
		log.Printf("  最后2: %s %s, %s %s", t1, shorts[n-2].Type, t2, shorts[n-1].Type)
	}
	log.Println("=== 空单链结束 ===")

	// 追踪 01-25 至 02-11 间 SuperTrend dir，定位 flip 是否发生
	debugSTDirFromShortEntry(klines, start, adxLim, shorts)
}

// debugSTDirFromShortEntry 从最近一次空底仓开始，逐 bar 输出 stDir/prevDir，找 flip
func debugSTDirFromShortEntry(klines []binance.Kline, start, adxLim int, shorts []*Signal) {
	if len(shorts) == 0 {
		return
	}
	// 找最后一次空底仓的时间
	var lastMainTime int64
	for i := len(shorts) - 1; i >= 0; i-- {
		if shorts[i].Type == SignalShortMain {
			lastMainTime = shorts[i].Time.UnixMilli()
			break
		}
	}
	if lastMainTime == 0 {
		return
	}
	highs, lows, closes, _ := klineToSlices(klines)
	idxStart := -1
	for i, k := range klines {
		if k.OpenTime == lastMainTime {
			idxStart = i
			break
		}
		if k.OpenTime > lastMainTime && idxStart < 0 {
			idxStart = i - 1
			if idxStart < start {
				idxStart = i
			}
			break
		}
	}
	if idxStart < start {
		idxStart = start
	}
	// 输出到 02-11 05:00 左右（最后几根）
	endIdx := len(klines) - 1
	if endIdx-idxStart > 500 {
		endIdx = idxStart + 500
	}
	log.Printf("\n=== SuperTrend dir 追踪（从空底仓 bar %d 到 %d，找 flip prevDir=-1→stDir=1）===", idxStart, endIdx)
	for i := idxStart; i <= endIdx && i < len(closes); i++ {
		st, stDir := stAndDirAtBar(highs, lows, closes, i, STFactorShort)
		prevDir := -2
		if i > 0 {
			_, prevDir = stAndDirAtBar(highs, lows, closes, i-1, STFactorShort)
		}
		tStr := time.UnixMilli(klines[i].OpenTime).UTC().Format("01-02 15:04")
		flip := prevDir == -1 && stDir == 1
		exitA := stDir == -1 && closes[i] > st
		mark := ""
		if flip {
			mark = " <<<< FLIP 应出场"
		} else if exitA {
			mark = " <<<< C>ST 应出场"
		}
		log.Printf("  [%d] %s UTC prevDir=%d stDir=%d ST=%.4f C=%.4f%s", i, tStr, prevDir, stDir, st, closes[i], mark)
	}
	log.Println("=== dir 追踪结束 ===")
}

// debugMoodenAlign TV vs Go 对齐诊断：逐 bar 输出多/空条件，定位 8h 偏移根因
func debugMoodenAlign(klines []binance.Kline, start int) {
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	targets := []struct {
		label string
		year  int
		month int
		day   int
		hFrom int
		hTo   int
	}{
		{"12-29 多底仓 TV=03:00条件→04:00fill", 2025, 12, 29, 0, 14},
		{"02-11 空底仓 TV=05:00条件→06:00fill", 2026, 2, 11, 4, 16},
	}
	for _, tgt := range targets {
		log.Printf("\n=== MOODENG 对齐诊断: %s ===", tgt.label)
		log.Printf("  bar idx | OpenTime(UTC) | C | UB | EMA | ADX | base | longOK shortOK")
		found := 0
		for i := start; i < n; i++ {
			t := time.UnixMilli(klines[i].OpenTime).UTC()
			if t.Year() != tgt.year || t.Month() != time.Month(tgt.month) || t.Day() != tgt.day {
				continue
			}
			found++
			if t.Hour() < tgt.hFrom || t.Hour() > tgt.hTo {
				continue
			}
			upperBand := indicatorAtBar(highs, n, i, func(h []float64) float64 { return indicator.Highest(h, DonchianLen, 1) })
			ema := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
			adx, adxPrev := dmiAtBar(highs, lows, closes, i)
			volMA := indicatorAtBar(volumes, n, i, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
			base := adx > float64(ADXLimit) && adx > adxPrev && volMA > 0
			longOK := closes[i] > upperBand && closes[i] > ema && base
			lowerBand := indicatorAtBar(lows, n, i, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
			rsi := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
			shortOK := closes[i] < lowerBand && closes[i] < ema && rsi < 45 && base
			mark := ""
			if tgt.month == 12 && t.Hour() == 3 {
				mark = " <-- TV多底仓条件bar"
			} else if tgt.month == 2 && t.Hour() == 5 {
				mark = " <-- TV空底仓条件bar"
			}
			log.Printf("  [%d] %s | C=%.4f UB=%.4f EMA=%.4f ADX=%.1f base=%v | longOK=%v shortOK=%v%s",
				i, t.Format("01-02 15:04"), closes[i], upperBand, ema, adx, base, longOK, shortOK, mark)
		}
		if found == 0 {
			log.Printf("  (未找到 %d-%02d-%02d 的 bar，请检查数据范围)", tgt.year, tgt.month, tgt.day)
		}
		log.Println("=== 若 Go 的 longOK/shortOK 首次 true 比 TV 晚 8 bar，需查指标/索引 ===")
	}
	debugMoodenLongExit(klines, start)
	debugMooden0114LongExit(klines, start) // 01-13/14 多头出场：TV 0.08249 vs Go 0.0871
}

// debugMoodenLongExit TV 12-29 多底仓 04:00 入场、12:00 出场 @0.07108；Go 在 01-01 12:00 才出场
func debugMoodenLongExit(klines []binance.Kline, start int) {
	highs, lows, closes, _ := klineToSlices(klines)
	n := len(closes)
	// 重放至 12-29 03:00（条件 bar）取得多仓，fill 在 04:00；不继续执行以免触发出场
	store := NewPositionStore()
	adxLim, adxRising := ADXLimit, true
	var idxCond int = -1
	for i := start; i < n; i++ {
		t := time.UnixMilli(klines[i].OpenTime).UTC()
		if t.Year() == 2025 && t.Month() == 12 && t.Day() == 29 && t.Hour() == 3 {
			idxCond = i
			break
		}
	}
	if idxCond < 0 {
		log.Printf("debugMoodenLongExit: 未找到 12-29 03:00 bar")
		return
	}
	lastCmdBar := -1
	for i := start; i <= idxCond; i++ {
		canExecute := i > lastCmdBar
		sigs := check1HLongAtBar("MOODENGUSDT", klines, i, store, "1H", canExecute)
		executed := false
		for _, s := range sigs {
			if s.Type == SignalLongMain || s.Type == SignalLongAdd {
				lastCmdBar = i
				executed = true
			}
		}
		canExecuteShort := canExecute && !executed
		_ = checkShortAtBar("MOODENGUSDT", klines, i, store, "1H", adxLim, adxRising, canExecuteShort)
	}
	pos := store.GetLong("MOODENGUSDT")
	if pos == nil {
		log.Printf("debugMoodenLongExit: 12-29 03:00 未触发多底仓，检查 longOK")
		return
	}
	// 从 12-29 05:00 到 12-30 逐 bar 模拟 high_marker、l_stop、low
	log.Printf("\n=== MOODENG 12-29 多头出场追踪（TV 应在 12:00 出场 @0.07108）===")
	log.Printf("  条件 bar idx=%d 03:00, fill bar idx=%d 04:00, avg=%.4f high_marker初值=%.4f", idxCond, idxCond+1, pos.AvgPrice, pos.HighSinceEntry)
	pos2 := &Position{HighSinceEntry: pos.HighSinceEntry, AvgPrice: pos.AvgPrice}
	for i := idxCond + 1; i < n && i <= idxCond+20; i++ {
		t := time.UnixMilli(klines[i].OpenTime).UTC()
		if t.Month() != 12 || t.Day() != 29 {
			if t.Month() == 12 && t.Day() == 30 && t.Hour() > 12 {
				break
			}
		}
		highNow := highs[i]
		lowNow := lows[i]
		if highNow > pos2.HighSinceEntry {
			pos2.HighSinceEntry = highNow
		}
		stLong := stAtBar(highs, lows, closes, i, STFactorLong)
		trailStop := pos2.HighSinceEntry * (1 - LongTrailPct)
		if stLong > 0 {
			trailStop = math.Max(stLong, trailStop)
		}
		hit := lowNow < trailStop
		log.Printf("  [%d] %s | H=%.4f high_marker=%.4f st_long=%.4f l_stop=%.4f L=%.4f hit=%v",
			i, t.Format("01-02 15:04"), highNow, pos2.HighSinceEntry, stLong, trailStop, lowNow, hit)
		if hit {
			log.Printf("  => 应在 %s 出场 @%.4f (TV=12-29 12:00 @0.07108)", t.Format("01-02 15:04"), trailStop)
			break
		}
	}
	log.Println("=== MOODENG 出场追踪结束 ===")
}

// debugMooden0114LongExit 01-13/14 多头：TV 出场 01-14 22:00 @0.08249，Go 0.0871；逐 bar 追踪 high_marker/st_long/l_stop
func debugMooden0114LongExit(klines []binance.Kline, start int) {
	highs, lows, closes, _ := klineToSlices(klines)
	n := len(closes)
	// 找 01-14 22:00 bar（UTC）
	store := NewPositionStore()
	adxLim, adxRising := ADXLimit, true
	lastCmdBar := -1
	var idxExit int = -1
	for i := start; i < n; i++ {
		t := time.UnixMilli(klines[i].OpenTime).UTC()
		if t.Year() == 2026 && t.Month() == 1 && t.Day() == 14 && t.Hour() == 22 {
			idxExit = i
			break
		}
	}
	if idxExit < 0 {
		log.Printf("debugMooden0114LongExit: 未找到 01-14 22:00 bar, n=%d", n)
		return
	}
	// 只重放到 22:00 前一 bar，避免触发 exit 清空仓位
	for i := start; i < idxExit; i++ {
		canExecute := i > lastCmdBar
		sigs := check1HLongAtBar("MOODENGUSDT", klines, i, store, "1H", canExecute)
		executed := false
		for _, s := range sigs {
			if s.Type == SignalLongMain || s.Type == SignalLongAdd {
				lastCmdBar = i
				executed = true
			}
			if s.Type == SignalLongExit {
				// 其他多头出场，继续重放；只关心 01-13/14 的仓
			}
		}
		canExecuteShort := canExecute && !executed
		_ = checkShortAtBar("MOODENGUSDT", klines, i, store, "1H", adxLim, adxRising, canExecuteShort)
	}
	pos := store.GetLong("MOODENGUSDT")
	if pos == nil {
		log.Printf("debugMooden0114LongExit: 重放至 01-14 21:00 后无多头仓（可能已提前出场）")
		return
	}
	log.Printf("\n=== MOODENG 01-14 多头出场追踪（TV 01-14 22:00 @0.08249，Go 当前 @0.0871）===")
	log.Printf("  底仓 01-13 22:00 fill, 加仓 01-13 23:00 fill; avg=%.4f", pos.AvgPrice)
	// 从 01-13 23:00 起逐 bar 模拟（加仓 fill 在 23:00 open，23:00 bar 上 high_marker 重置为该 bar high）
	pos2 := &Position{AvgPrice: pos.AvgPrice, AddedLastBar: true}
	idxStart := idxExit - 24
	if idxStart < start {
		idxStart = start
	}
	for i := start; i < idxExit; i++ {
		t := time.UnixMilli(klines[i].OpenTime).UTC()
		if t.Year() == 2026 && t.Month() == 1 && t.Day() == 13 && t.Hour() == 23 {
			idxStart = i
			break
		}
	}
	for i := idxStart; i <= idxExit; i++ {
		t := time.UnixMilli(klines[i].OpenTime).UTC()
		highNow := highs[i]
		lowNow := lows[i]
		if pos2.AddedLastBar {
			pos2.HighSinceEntry = highNow
			pos2.AddedLastBar = false
		} else if highNow > pos2.HighSinceEntry {
			pos2.HighSinceEntry = highNow
		}
		stLong := stAtBar(highs, lows, closes, i, STFactorLong)
		trailStop := pos2.HighSinceEntry * (1 - LongTrailPct)
		if stLong > 0 {
			trailStop = math.Max(stLong, trailStop)
		}
		hit := lowNow < trailStop
		k := klines[i]
		mark := ""
		if t.Day() == 14 && t.Hour() == 22 {
			mark = fmt.Sprintf(" | (O+C)/2=%.4f TV=0.08249", (k.Open+k.Close)/2)
		}
		log.Printf("  [%d] %s | H=%.4f hm=%.4f st=%.4f l_stop=%.4f L=%.4f hit=%v%s",
			i, t.Format("01-02 15:04"), highNow, pos2.HighSinceEntry, stLong, trailStop, lowNow, hit, mark)
		if hit {
			log.Printf("  => Go 出场 @%.4f | TV 出场 @0.08249 差异=%.4f (可能: st_long/数据不同 或 TV fill 用 bar close/typical price)", trailStop, trailStop-0.08249)
			break
		}
		// 模拟加仓：01-13 22:00 条件 bar 满足，23:00 fill；下一 bar(23:00) 开始时 AddedLastBar=true
		if t.Year() == 2026 && t.Month() == 1 && t.Day() == 13 && t.Hour() == 22 {
			atrVal := atrAtBar(highs, lows, closes, i)
			if closes[i] > pos2.AvgPrice+atrVal {
				pos2.AddedLastBar = true
			}
		}
	}
	log.Println("=== 01-14 出场追踪结束 ===")
}

// debugSomiAlign TV 空底仓 12-22 20:00、空加仓 12-23 04:00；Go 为 07:00+20:00，逐 bar 追查根因
func debugSomiAlign(klines []binance.Kline, start int) {
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	store := NewPositionStore()
	adxLim, adxRising := ADXLimit, true
	lastCmdBar := -1
	// 找到 12-21 00:00 到 12-24 12:00 的 bar 范围
	var idxFrom, idxTo int = -1, -1
	for i := start; i < n; i++ {
		t := time.UnixMilli(klines[i].OpenTime).UTC()
		if t.Year() == 2025 && t.Month() == 12 && t.Day() == 21 && t.Hour() == 0 {
			idxFrom = i
		}
		if t.Year() == 2025 && t.Month() == 12 && t.Day() == 24 && t.Hour() == 12 {
			idxTo = i
			break
		}
	}
	if idxFrom < 0 || idxTo < 0 {
		log.Printf("debugSomiAlign: 未找到 12-21~12-24 bar 范围")
		return
	}
	log.Printf("\n=== SOMI 12-21~12-24 空单条件追踪（TV: 底仓 12-22 20:00 fill=条件 19:00, 加仓 12-23 04:00 fill=条件 03:00）===")
	log.Printf("  bar | time(UTC)     | C      LB      EMA    RSI  base | shortMainOK canExec longExec | 信号")
	log.Printf("  " + strings.Repeat("-", 95))
	for i := start; i <= idxTo; i++ {
		t := time.UnixMilli(klines[i].OpenTime).UTC()
		canExecute := i > lastCmdBar
		sigs := check1HLongAtBar("SOMIUSDT", klines, i, store, "1H", canExecute)
		executed := false
		for _, s := range sigs {
			if s.Type == SignalLongMain || s.Type == SignalLongAdd {
				lastCmdBar = i
				executed = true
			}
		}
		canExecuteShort := canExecute && !executed
		shortSigs := checkShortAtBar("SOMIUSDT", klines, i, store, "1H", adxLim, adxRising, canExecuteShort)
		for _, s := range shortSigs {
			if s.Type == SignalShortMain || s.Type == SignalShortAdd {
				lastCmdBar = i
			}
		}
		// 计算条件（不依赖 store 的 pos，用于显示）
		lowerBand := indicatorAtBar(lows, n, i, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
		ema := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
		adx, adxPrev := dmiAtBar(highs, lows, closes, i)
		volMA := indicatorAtBar(volumes, n, i, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
		base := adx > float64(ADXLimit) && adx > adxPrev && volMA > 0
		rsi := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
		shortMainOK := closes[i] < lowerBand && closes[i] < ema && rsi < 45 && base
		// 加仓条件（若有仓）
		pos := store.GetShort("SOMIUSDT")
		addOK := false
		if pos != nil && pos.AddQty == 0 {
			atrVal := atrAtBar(highs, lows, closes, i)
			addOK = closes[i] < pos.AvgPrice-atrVal
		}
		sigStr := ""
		for _, s := range shortSigs {
			if s.Type == SignalShortMain {
				sigStr = "空底仓"
			} else if s.Type == SignalShortAdd {
				sigStr = "空加仓"
			}
		}
		if i >= idxFrom && i <= idxTo {
			log.Printf("  %4d | %s | %.4f %.4f %.4f %.1f %v | mainOK=%v canExec=%v longExec=%v addOK=%v | %s",
				i, t.Format("01-02 15:04"), closes[i], lowerBand, ema, rsi, base, shortMainOK, canExecuteShort, executed, addOK, sigStr)
		}
	}
	log.Println("  " + strings.Repeat("-", 95))
	log.Println("  若 Go 在 12-22 06:00/07:00 触发空底仓而 TV 在 19:00/20:00，检查: 1)Binance vs TV OHLC 2)指标计算 3)can_execute")
	log.Println("  === SOMI 诊断结束 ===")
}

// debugSomiLongAlign TV 多底仓 12-27 09:00、多加仓 12-29 01:00；Go 为 08:00+10:00，逐 bar 追查
func debugSomiLongAlign(klines []binance.Kline, start int) {
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	store := NewPositionStore()
	adxLim, adxRising := ADXLimit, true
	lastCmdBar := -1
	tradingStartMs := time.Date(2025, 12, 22, 19, 0, 0, 0, time.UTC).UnixMilli()
	var idxFrom, idxTo int = -1, -1
	for i := start; i < n; i++ {
		t := time.UnixMilli(klines[i].OpenTime).UTC()
		if t.Year() == 2025 && t.Month() == 12 && t.Day() == 26 && t.Hour() == 0 {
			idxFrom = i
		}
		if t.Year() == 2025 && t.Month() == 12 && t.Day() == 30 && t.Hour() == 0 {
			idxTo = i
			break
		}
	}
	if idxFrom < 0 {
		idxFrom = start
	}
	if idxTo < 0 {
		idxTo = n - 1
	}
	log.Printf("\n=== SOMI 多头 12-26~12-30 条件追踪（TV: 底仓 12-27 09:00 fill=条件08:00, 加仓 12-29 01:00 fill=条件00:00）===")
	log.Printf("  bar | time(UTC)     | C      UB      EMA    base | longMainOK canExec | 信号")
	log.Printf("  " + strings.Repeat("-", 95))
	tradingStartApplied := false
	for i := start; i <= idxTo; i++ {
		if klines[i].OpenTime >= tradingStartMs && !tradingStartApplied {
			store.Clear()
			lastCmdBar = -1
			tradingStartApplied = true
		}
		canExecute := i > lastCmdBar
		sigs := check1HLongAtBar("SOMIUSDT", klines, i, store, "1H", canExecute)
		executed := false
		for _, s := range sigs {
			if s.Type == SignalLongMain || s.Type == SignalLongAdd {
				lastCmdBar = i
				executed = true
			}
		}
		_ = checkShortAtBar("SOMIUSDT", klines, i, store, "1H", adxLim, adxRising, canExecute && !executed)
		upperBand := indicatorAtBar(highs, n, i, func(h []float64) float64 { return indicator.Highest(h, DonchianLen, 1) })
		ema := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
		adx, adxPrev := dmiAtBar(highs, lows, closes, i)
		volMA := indicatorAtBar(volumes, n, i, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
		base := adx > float64(ADXLimit) && adx > adxPrev && volMA > 0
		longMainOK := closes[i] > upperBand && closes[i] > ema && base
		pos := store.GetLong("SOMIUSDT")
		addOK := false
		if pos != nil && pos.AddQty == 0 {
			atrVal := atrAtBar(highs, lows, closes, i)
			addOK = closes[i] > pos.AvgPrice+atrVal
		}
		sigStr := ""
		for _, s := range sigs {
			if s.Type == SignalLongMain {
				sigStr = "多底仓"
			} else if s.Type == SignalLongAdd {
				sigStr = "多加仓"
			}
		}
		if i >= idxFrom && i <= idxTo {
			t := time.UnixMilli(klines[i].OpenTime).UTC()
			log.Printf("  %4d | %s | %.4f %.4f %.4f %v | mainOK=%v addOK=%v canExec=%v | %s",
				i, t.Format("01-02 15:04"), closes[i], upperBand, ema, base, longMainOK, addOK, canExecute, sigStr)
		}
	}
	log.Println("  " + strings.Repeat("-", 95))
	log.Println("  === SOMI 多头诊断结束 ===")
}

// debugExportIndicators 导出关键 bar 的 O/H/L/C 及指标，供与 TV 逐 bar 对照
// TV 交易时间（UTC）：12-29 03/04/12, 12-31 12/13/16/17, 01-01 05/06/17/18/22/23, ...
func debugExportIndicators(klines []binance.Kline, start int) {
	highs, lows, closes, _ := klineToSlices(klines)
	n := len(closes)
	// TV 交易涉及的关键小时（UTC）
	targets := []struct {
		month time.Month
		day   int
		hours []int
	}{
		{12, 29, []int{2, 3, 4, 11, 12}},
		{12, 31, []int{12, 13, 16, 17}},
		{1, 1, []int{5, 6, 17, 18, 22, 23}},
		{1, 13, []int{21, 22, 23}},
		{1, 14, []int{21, 22}},
		{1, 15, []int{2, 3, 4, 20, 21}},
		{1, 18, []int{12, 13, 22, 23}},
		{1, 19, []int{11, 12}},
		{2, 11, []int{5, 6, 7, 12, 13}},
	}
	hourSet := make(map[string]bool)
	for _, t := range targets {
		y := 2026
		if t.month == 12 {
			y = 2025
		}
		for _, h := range t.hours {
			key := fmt.Sprintf("%d-%02d-%02d %02d:00", y, t.month, t.day, h)
			hourSet[key] = true
		}
	}
	log.Println("\n=== 指标导出（与 TV 逐 bar 对照，时间 UTC）===")
	log.Println("  time(UTC)      | O       H       L       C       | UB      LB      EMA     ADX   RSI  | st_long st_short")
	log.Println("  " + strings.Repeat("-", 95))
	for i := start; i < n; i++ {
		t := time.UnixMilli(klines[i].OpenTime).UTC()
		key := t.Format("2006-01-02 15:04")
		if !hourSet[key] {
			continue
		}
		ub := indicatorAtBar(highs, n, i, func(h []float64) float64 { return indicator.Highest(h, DonchianLen, 1) })
		lb := indicatorAtBar(lows, n, i, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
		ema := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
		_, _, adx := indicator.DMI(highs[:i+1], lows[:i+1], closes[:i+1], DMIPeriod, DMIPeriod, 0)
		rsi := indicatorAtBar(closes, n, i, func(c []float64) float64 { return indicator.RSI(c, RSIPeriod, 0) })
		stLong := stAtBar(highs, lows, closes, i, STFactorLong)
		stShort := stAtBar(highs, lows, closes, i, STFactorShort)
		k := klines[i]
		log.Printf("  %s | %.4f %.4f %.4f %.4f | %.4f %.4f %.4f %.1f %.1f | %.4f %.4f",
			t.Format("01-02 15:04"), k.Open, k.High, k.Low, k.Close,
			ub, lb, ema, adx, rsi, stLong, stShort)
	}
	log.Println("  " + strings.Repeat("-", 95))
	log.Println("  TV 图表添加 plot(ub)、plot(lb)、plot(ema) 可逐 bar 对照 UB/LB/EMA")
	log.Println("  === 导出结束 ===")
}

// debugShortBars 输出最近 cnt 根 K 的空单条件，便于与 TV 对照（时间为 UTC）
func debugShortBars(symbol string, klines []binance.Kline, start, adxLim int, adxRising bool, cnt int) {
	end := len(klines)
	if end-start < cnt {
		cnt = end - start
	}
	if cnt <= 0 {
		return
	}
	_, lows, _, _ := klineToSlices(klines)
	log.Printf("\n=== DEBUG 空单条件（最近 %d 根，UTC 与 TV/Binance 一致）===", cnt)
	log.Printf("  时间 UTC | LB[1]=ta.lowest(low,30)[1] | 若TV触发而程序不触，对照LB看是否一致")
	for i := end - cnt; i < end; i++ {
		c := DebugShortConditions(symbol, klines, i, adxLim, adxRising)
		tUTC := time.UnixMilli(klines[i].OpenTime).UTC()
		priceCond := c.Close < c.LowerBand && c.Close < c.EMATrend && c.RSI < 45 && c.BearishCandle
		baseOK := c.ADX > float64(ADXLimit) && (!adxRising || c.ADX > c.ADXPrev) && c.BaseFiltersOK
		allOK := priceCond && baseOK
		lowBreak := c.Low < c.LowerBand
		lb0 := indicatorAtBar(lows, end, i, func(l []float64) float64 {
			return indicator.Lowest(l, DonchianLen, 0)
		})
		log.Printf("  %s UTC | C=%.4f L=%.4f LB[1]=%.4f LB[0]=%.4f E=%.4f R=%.1f ADX=%.1f↑%v 基滤=%v | 价条=%v low破=%v => %v",
			tUTC.Format("01-02 15:04"), c.Close, c.Low, c.LowerBand, lb0, c.EMATrend, c.RSI, c.ADX, c.ADX > c.ADXPrev, c.BaseFiltersOK,
			priceCond, lowBreak, allOK)
	}
	log.Println("=== DEBUG 结束 ===")
}

// debugDumpOHLCV 输出最近 K 线的 OHLCV 和 OpenTime(UTC)，便于与 TV 逐根对照
func debugDumpOHLCV(klines []binance.Kline, cnt int) {
	if len(klines) < cnt {
		cnt = len(klines)
	}
	usEast, _ := time.LoadLocation("America/New_York")
	log.Printf("\n=== 原始 K 线（最近 %d 根，便于与 TV 对照 O/H/L/C/V）===", cnt)
	for i := len(klines) - cnt; i < len(klines); i++ {
		k := klines[i]
		tUTC := time.UnixMilli(k.OpenTime).UTC()
		tUS := time.UnixMilli(k.OpenTime).In(usEast)
		log.Printf("  [%d] OpenTime=%d %s UTC / %s 美东 | O=%.4f H=%.4f L=%.4f C=%.4f V=%.0f",
			i, k.OpenTime, tUTC.Format("01-02 15:04"), tUS.Format("01-02 15:04"), k.Open, k.High, k.Low, k.Close, k.Volume)
	}
	log.Println("=== 原始 K 线结束（在 TV 上检查对应时间 bar 的 O/H/L/C 是否一致）===")
}

// debugCompareWithTV 按 TV 提供的 O/H/L/C 精确匹配 bar（仅 MYX，含硬编码 TV 参考值）
func debugCompareWithTV(symbol string, klines []binance.Kline, adxLim int, adxRising bool) {
	if symbol != "MYXUSDT" {
		return
	}
	usEast, _ := time.LoadLocation("America/New_York")
	// TV 数据：用户提供的美东时间，对应 UTC：11:00美东=16:00UTC, 00:00美东=05:00UTC
	targets := []struct {
		label      string
		o, h, l, c float64
		tvTimeUS   string // 美东时间
		tvUpper    float64
		tvLower    float64
		tvRSI      float64
		tvADX      float64
		tvATR      float64
		tvEMA      float64
	}{
		{"空底仓", 29.582, 29.902, 29.504, 29.540, "02-10 11:00 美东", 32.849, 29.526, 29.260, 27.437, 0.533, 31.901},
		{"空加仓", 28.843, 29.255, 28.704, 29.196, "02-11 00:00 美东", 32.248, 28.751, 37.463, 29.285, 0.524, 31.623},
	}
	// 按 OHLC 匹配：空底仓 O=29.582→02-10 11:00 UTC，空加仓 O=28.843→02-11 00:00 UTC
	openTimeMap := map[string]string{"空底仓": "2026-02-10 11:00", "空加仓": "2026-02-11 00:00"}
	log.Printf("\n=== 按 TV 的 O/H/L/C 精确匹配 bar（TV 美东时间 -> Binance UTC）===")
	utcLoc := time.UTC
	for _, tgt := range targets {
		var idx int = -1
		if tStr, ok := openTimeMap[tgt.label]; ok {
			if tTarget, err := time.ParseInLocation("2006-01-02 15:04", tStr, utcLoc); err == nil {
				openMs := tTarget.UnixMilli()
				for i, k := range klines {
					if k.OpenTime == openMs {
						idx = i
						break
					}
				}
			}
		}
		if idx < 0 {
			for i, k := range klines {
				if matchOHLC(k.Open, k.High, k.Low, k.Close, tgt.o, tgt.h, tgt.l, tgt.c) {
					idx = i
					break
				}
			}
		}
		if idx < 0 || idx < 250 {
			log.Printf("  [%s] 未找到 O=%.3f H=%.3f L=%.3f C=%.3f 的 bar", tgt.label, tgt.o, tgt.h, tgt.l, tgt.c)
			continue
		}
		c := DebugShortConditions("", klines, idx, adxLim, adxRising)
		highs, lows, closes, _ := klineToSlices(klines)
		upperBand := indicatorAtBar(highs, len(klines), idx, func(h []float64) float64 {
			return indicator.Highest(h, DonchianLen, 1)
		})
		lowerBand := c.LowerBand
		atr := atrAtBar(highs, lows, closes, idx)
		tUTC := time.UnixMilli(klines[idx].OpenTime).UTC()
		tUS := time.UnixMilli(klines[idx].OpenTime).In(usEast)
		log.Printf("  [%s] TV %s | 程序 bar: %s UTC = %s 美东", tgt.label, tgt.tvTimeUS, tUTC.Format("01-02 15:04"), tUS.Format("01-02 15:04"))
		log.Printf("       指标    程序      TV       对齐")
		log.Printf("       上轨    %.3f   %.3f   %v", upperBand, tgt.tvUpper, matchStr(upperBand, tgt.tvUpper))
		log.Printf("       下轨    %.3f   %.3f   %v", lowerBand, tgt.tvLower, matchStr(lowerBand, tgt.tvLower))
		log.Printf("       RSI     %.3f   %.3f   %v", c.RSI, tgt.tvRSI, matchStr(c.RSI, tgt.tvRSI))
		log.Printf("       ADX     %.2f   %.2f   %v", c.ADX, tgt.tvADX, matchStr(c.ADX, tgt.tvADX))
		log.Printf("       ATR     %.3f   %.3f   %v", atr, tgt.tvATR, matchStr(atr, tgt.tvATR))
		log.Printf("       EMA200  %.3f   %.3f   %v", c.EMATrend, tgt.tvEMA, matchStr(c.EMATrend, tgt.tvEMA))
		// 空底仓前 bar 检查
		if tgt.label == "空底仓" && idx > 0 {
			prev := DebugShortConditions("", klines, idx-1, adxLim, adxRising)
			tPrev := time.UnixMilli(klines[idx-1].OpenTime).UTC().Format("01-02 15:04")
			log.Printf("       [前bar %s UTC] C=%.4f LB=%.4f C<LB=%v 全条件=%v", tPrev, prev.Close, prev.LowerBand, prev.Close < prev.LowerBand, prev.ShortMainOK)
		}
		// 空加仓 bar 输出 SuperTrend 与 dir（-1=downtrend 线在上方 才可出场）
		stShort, stDir := stAndDirAtBar(highs, lows, closes, idx, STFactorShort)
		log.Printf("       SuperTrend=%.4f dir=%d  C=%.4f  仅dir=-1且C>ST时出场", stShort, stDir, c.Close)
	}
	log.Println("=== 对比结束 ===")
}

func matchStr(a, b float64) string {
	if a == 0 && b == 0 {
		return "✓"
	}
	diff := a - b
	if diff < 0 {
		diff = -diff
	}
	if diff < 0.002 {
		return "✓"
	}
	return "✗"
}

func matchOHLC(o, h, l, c, to, th, tl, tc float64) bool {
	tol := 0.02
	return within(o, to, tol) && within(h, th, tol) && within(l, tl, tol) && within(c, tc, tol)
}

func within(a, b, tol float64) bool {
	if a < b {
		return b-a <= tol
	}
	return a-b <= tol
}

func trimToCount(all []*Signal, count int) []*Signal {
	if len(all) <= count {
		return all
	}
	return all[len(all)-count:]
}

func check1HLongAtBar(symbol string, klines []binance.Kline, idx int, store *PositionStore, tf string, canExecute bool) []*Signal {
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	if idx >= n {
		return nil
	}

	closeNow := closes[idx]
	highNow := highs[idx]
	lowNow := lows[idx]

	var signals []*Signal
	pos := store.GetLong(symbol)

	// Pine: strategy.exit("Exit_Long", stop=math.max(st_long, high_since_entry*(1-long_trail_percent)))
	// st_long 为 ta.supertrend 本 bar 值，strategy 在 bar close 评估故本 bar 已确认
	stLongForExit := stAtBar(highs, lows, closes, idx, STFactorLong)

	if pos == nil {
		// Pine: if (can_execute and close > upper_band and close > ema_trend and base_filters and strategy.position_size == 0)
		//       strategy.entry(...) — 条件当前 bar close，fill 下一 bar open
		// upper_band = ta.highest(high, donchian_len)[1] 即前一 bar 的 highest
		if canExecute && idx+1 < n {
			upperBand := indicatorAtBar(highs, n, idx, func(h []float64) float64 { return indicator.Highest(h, DonchianLen, 1) })
			adx, adxPrev := dmiAtBar(highs, lows, closes, idx)
			volMA := indicatorAtBar(volumes, n, idx, func(v []float64) float64 { return indicator.SMA(v, VolMAPeriod, 0) })
			ema := indicatorAtBar(closes, n, idx, func(c []float64) float64 { return indicator.EMA(c, EMATrendLen, 0) })
			base := adx > float64(ADXLimit) && adx > adxPrev && volMA > 0
			if closeNow > upperBand && closeNow > ema && base {
				fillPrice := klines[idx+1].Open
				if store.HasShort(symbol) {
					shortPos := store.GetShort(symbol)
					if shortPos != nil {
						pnlPct := (shortPos.AvgPrice - fillPrice) / shortPos.AvgPrice * 100
						signals = append(signals, &Signal{Symbol: symbol, Type: SignalShortExit, Price: fillPrice, Timeframe: tf, Extra: "开多平空 " + formatPct(pnlPct)})
						store.SetShort(symbol, nil)
					}
				}
				signals = append(signals, &Signal{Symbol: symbol, Type: SignalLongMain, Price: fillPrice, Timeframe: tf, Extra: "突破 Donchian 上轨"})
				store.SetLong(symbol, &Position{Symbol: symbol, Direction: "long", AvgPrice: fillPrice, MainQty: 1, HighSinceEntry: highs[idx+1], Timeframe: tf, EntryBarIndex: idx + 1})
			}
		}
	} else {
		// Pine: 在 bar N 结束时下 exit 单，stop=l_stop(N)；bar N+1 内 low 触及即成交于 l_stop(N)
		// 故判断触发时用本 bar 的 low，fill 价用前一 bar 的 l_stop（与 TV 一致）
		prevHighMarker := pos.HighSinceEntry
		prevStLong := 0.0
		if idx > 0 {
			prevStLong = stAtBar(highs, lows, closes, idx-1, STFactorLong)
		}
		prevLStop := prevHighMarker * (1 - LongTrailPct)
		if prevStLong > 0 {
			prevLStop = math.Max(prevStLong, prevLStop)
		}
		// Pine: high_marker := strategy.position_size > strategy.position_size[1] ? high : math.max(nz(high_marker, high), high)
		// 加仓 bar 重置为当前 high，否则取 max
		if pos.AddedLastBar {
			pos.HighSinceEntry = highNow
			pos.AddedLastBar = false
		} else if highNow > pos.HighSinceEntry {
			pos.HighSinceEntry = highNow
		}
		// Pine: l_stop = math.max(st_long, high_marker * (1 - long_trail_percent)) 无条件取 max
		trailStop := pos.HighSinceEntry * (1 - LongTrailPct)
		if stLongForExit > 0 {
			trailStop = math.Max(stLongForExit, trailStop)
		}
		// 触发条件与 fill：本 bar low 触及前一 bar 的 l_stop 时，成交于 prevLStop（与 TV 一致）
		// 首 bar 持仓时用当前 trailStop；进场 bar 不检查出场（exit 单在 bar close 才下）
		triggerStop := trailStop
		if idx > 0 && prevLStop > 0 {
			triggerStop = prevLStop
		}
		if idx != pos.EntryBarIndex && idx != pos.AddBarIndex && lowNow < triggerStop {
			fillPrice := triggerStop
			pnlPct := (fillPrice - pos.AvgPrice) / pos.AvgPrice * 100
			signals = append(signals, &Signal{Symbol: symbol, Type: SignalLongExit, Price: fillPrice, Timeframe: tf, Extra: "跟踪止盈 " + formatPct(pnlPct)})
			store.SetLong(symbol, nil)
			return signals
		}
		opentrades := 1
		if pos.AddQty > 0 {
			opentrades = 2
		}
		// Pine: can_execute and close > avg + atr 条件当前 bar close，fill 下一 bar open
		if canExecute && opentrades < 2 && idx+1 < n {
			atrVal := atrAtBar(highs, lows, closes, idx)
			if closeNow > pos.AvgPrice+atrVal {
				addPrice := klines[idx+1].Open
				signals = append(signals, &Signal{Symbol: symbol, Type: SignalLongAdd, Price: addPrice, Timeframe: tf, Extra: "加仓"})
				totalQty := pos.MainQty + pos.AddQty + 1
				pos.AvgPrice = (pos.AvgPrice*(pos.MainQty+pos.AddQty) + addPrice) / totalQty
				pos.AddQty++
				pos.AddedLastBar = true   // 下一 bar 重置 high_marker
				pos.AddBarIndex = idx + 1 // 加仓 fill bar，该 bar 不检查出场（与 TV 一致）
			}
		}
		store.SetLong(symbol, pos)
	}
	return signals
}

func checkShortAtBar(symbol string, klines []binance.Kline, idx int, store *PositionStore, tf string, adxLim int, adxRising bool, canExecute bool) []*Signal {
	if adxLim <= 0 {
		adxLim = ADXLimit
	}
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	if idx >= n {
		return nil
	}

	adx, adxPrev := dmiAtBar(highs, lows, closes, idx)
	volMA := indicatorAtBar(volumes, n, idx, func(v []float64) float64 {
		return indicator.SMA(v, VolMAPeriod, 0)
	})
	emaTrend := indicatorAtBar(closes, n, idx, func(c []float64) float64 {
		return indicator.EMA(c, EMATrendLen, 0)
	})
	rsi := indicatorAtBar(closes, n, idx, func(c []float64) float64 {
		return indicator.RSI(c, RSIPeriod, 0)
	})
	_ = atrAtBar(highs, lows, closes, idx) // 空加仓用 prevAtr

	closeNow := closes[idx]
	baseFilters := adx > float64(ADXLimit) && adx > adxPrev && volMA > 0

	var signals []*Signal
	pos := store.GetShort(symbol)

	if pos == nil {
		// Pine v36: can_execute and close < lower_band and close < ema_trend and rsi < 45 and base_filters（无阴线）
		// strategy.entry(...) — 条件当前 bar close，fill 下一 bar open
		if canExecute && idx+1 < n {
			lowerBand := indicatorAtBar(lows, n, idx, func(l []float64) float64 { return indicator.Lowest(l, DonchianLen, 1) })
			shortOK := closeNow < lowerBand && closeNow < emaTrend && rsi < 45 && baseFilters
			if shortOK {
				if store.HasLong(symbol) {
					return signals
				}
				fillPrice := klines[idx+1].Open
				signals = append(signals, &Signal{Symbol: symbol, Type: SignalShortMain, Price: fillPrice, Timeframe: tf, Extra: fmt.Sprintf("跌破 Donchian 下轨 下轨=%.4f", lowerBand)})
				store.SetShort(symbol, &Position{Symbol: symbol, Direction: "short", AvgPrice: fillPrice, MainQty: 1, Timeframe: tf, EntryBarIndex: idx + 1})
				return signals
			}
		}
	} else {
		// 进场 bar、加仓 bar 不检查出场：Pine 在 bar N close 下 exit 单，订单在 bar N+1 内才生效；开仓/加仓 fill 在 idx+1 open，故该 bar 无新 exit 单
		if idx != pos.EntryBarIndex && idx != pos.AddBarIndex {
			// Pine v36 无空恐慌收割（RSI<20 平 50%），仅 SuperTrend 出场
			// 空出场：与多头一致，strategy.exit 在 bar N 结束下单 stop=st_short(N)，bar N+1 内 high 触及即成交于 st_short(N)
			// 故触发用本 bar high，fill 价用前一 bar 的 st_short
			stShort, stDir := stAndDirAtBar(highs, lows, closes, idx, STFactorShort)
			prevStShort := 0.0
			prevDir := -2
			if idx > 0 {
				prevStShort, prevDir = stAndDirAtBar(highs, lows, closes, idx-1, STFactorShort)
			}
			highNow := highs[idx]
			// 情况 A: 本 bar high 触及前一 bar 的 st_short。仅当 prevDir==-1 时 st_short 为上轨才有意义；prevDir!=1 时 st_short 为下轨，high>下轨几乎恒成立会误平空。
			if prevDir == -1 {
				effectiveStop := prevStShort
				if effectiveStop <= 0 {
					effectiveStop = stShort
				}
				if highNow > effectiveStop {
					pnlPct := (pos.AvgPrice - effectiveStop) / pos.AvgPrice * 100
					signals = append(signals, &Signal{Symbol: symbol, Type: SignalShortExit, Price: effectiveStop, Timeframe: tf, Extra: "SuperTrend 止损 " + formatPct(pnlPct)})
					store.SetShort(symbol, nil)
					return signals
				}
			}
			// 情况 B: 本 bar 发生 flip (dir -1→1)，说明 close 突破了上轨，应出场
			if prevDir == -1 && stDir == 1 {
				pnlPct := (pos.AvgPrice - closeNow) / pos.AvgPrice * 100
				signals = append(signals, &Signal{Symbol: symbol, Type: SignalShortExit, Price: closeNow, Timeframe: tf, Extra: "SuperTrend 止损(flip) " + formatPct(pnlPct)})
				store.SetShort(symbol, nil)
				return signals
			}
			// 情况 C: 前 bar 触发，本 bar 成交。订单在 idx-2 结束时下 stop=st_short(idx-2)，idx-1 内 high 触及即成交。TV 通常用 stop 价作为 fill，故用 prevPrevST 而非 open。
			// 须 idx-2 >= EntryBarIndex 才有该订单（idx-2 close 时已持仓）
			if idx >= 2 && idx-2 >= pos.EntryBarIndex {
				prevPrevST, prevPrevDir := stAndDirAtBar(highs, lows, closes, idx-2, STFactorShort)
				prevHigh := highs[idx-1]
				if prevPrevDir == -1 && prevPrevST > 0 && prevHigh > prevPrevST {
					exitPrice := prevPrevST
					pnlPct := (pos.AvgPrice - exitPrice) / pos.AvgPrice * 100
					signals = append(signals, &Signal{Symbol: symbol, Type: SignalShortExit, Price: exitPrice, Timeframe: tf, Extra: "SuperTrend 止损(前bar触及) " + formatPct(pnlPct)})
					store.SetShort(symbol, nil)
					return signals
				}
			}
		}
		// 空加仓：Pine can_execute and close < avg - atr 条件当前 bar close，fill 下一 bar open
		opentrades := 1
		if pos.AddQty > 0 {
			opentrades = 2
		}
			if canExecute && opentrades < 2 && idx+1 < n {
			atrVal := atrAtBar(highs, lows, closes, idx)
			if closeNow < pos.AvgPrice-atrVal {
				addPrice := klines[idx+1].Open
				totalQty := pos.MainQty + pos.AddQty + 1
				newAvg := (pos.AvgPrice*(pos.MainQty+pos.AddQty) + addPrice) / totalQty
				pos.AvgPrice = newAvg
				pos.AddQty++
				pos.AddBarIndex = idx + 1 // 加仓 fill bar，该 bar 不检查出场（与 TV 一致）
				signals = append(signals, &Signal{Symbol: symbol, Type: SignalShortAdd, Price: addPrice, Timeframe: tf, Extra: "加仓"})
				store.SetShort(symbol, pos)
				return signals
			}
		}
		store.SetShort(symbol, pos)
	}
	return signals
}

func indicatorAtBar(src []float64, n, idx int, fn func([]float64) float64) float64 {
	slice := src[:idx+1]
	return fn(slice)
}

func dmiAtBar(highs, lows, closes []float64, idx int) (adx, adxPrev float64) {
	p, m, a := indicator.DMI(highs[:idx+1], lows[:idx+1], closes[:idx+1], DMIPeriod, DMIPeriod, 0)
	_ = p
	_ = m
	adx = a
	if idx > 0 {
		_, _, a1 := indicator.DMI(highs[:idx], lows[:idx], closes[:idx], DMIPeriod, DMIPeriod, 0)
		adxPrev = a1
	}
	return
}

func atrAtBar(highs, lows, closes []float64, idx int) float64 {
	return indicator.ATR(highs[:idx+1], lows[:idx+1], closes[:idx+1], ATRPeriod, 0)
}

func stAtBar(highs, lows, closes []float64, idx int, factor float64) float64 {
	st, _ := indicator.SuperTrend(highs[:idx+1], lows[:idx+1], closes[:idx+1], factor, STLen, 0)
	return st
}

func stAndDirAtBar(highs, lows, closes []float64, idx int, factor float64) (st float64, dir int) {
	return indicator.SuperTrend(highs[:idx+1], lows[:idx+1], closes[:idx+1], factor, STLen, 0)
}

// DebugShortConditions 输出指定 bar 的空单相关指标，用于调试
// 与 Pine 完全一致：base_filters = (adx>limit) and (adx>adx[1]) and (ta.sma(volume,50)>0)
type DebugCond struct {
	LowerBand, Low, Close, EMATrend, RSI, ADX, ADXPrev float64
	BaseFiltersOK, BearishCandle                       bool // BaseFiltersOK = adx>limit && adx>adx[1] && volMA>0
	ShortMainOK, ShortAddOK                            bool
}

func DebugShortConditions(symbol string, klines []binance.Kline, idx int, adxLimit int, adxRising bool) DebugCond {
	if adxLimit <= 0 {
		adxLimit = ADXLimit
	}
	highs, lows, closes, volumes := klineToSlices(klines)
	n := len(closes)
	if idx >= n {
		return DebugCond{}
	}
	lowerBand := indicatorAtBar(lows, n, idx, func(l []float64) float64 {
		return indicator.Lowest(l, DonchianLen, 1)
	})
	adx, adxPrev := dmiAtBar(highs, lows, closes, idx)
	volMA := indicatorAtBar(volumes, n, idx, func(v []float64) float64 {
		return indicator.SMA(v, VolMAPeriod, 0)
	})
	emaTrend := indicatorAtBar(closes, n, idx, func(c []float64) float64 {
		return indicator.EMA(c, EMATrendLen, 0)
	})
	rsi := indicatorAtBar(closes, n, idx, func(c []float64) float64 {
		return indicator.RSI(c, RSIPeriod, 0)
	})
	atr := atrAtBar(highs, lows, closes, idx)

	closeNow := closes[idx]
	openNow := klines[idx].Open
	// Pine: base_filters = (adx>limit) and (adx>adx[1]) and (ta.sma(volume,50)>0)
	baseFilters := adx > float64(adxLimit) && adx > adxPrev && volMA > 0

	shortMainOK := closeNow < lowerBand && closeNow < emaTrend && rsi < 45 && closeNow < openNow && baseFilters

	store := NewPositionStore()
	// 模拟：假设该 bar 有底仓，检查加仓条件
	store.SetShort(symbol, &Position{AvgPrice: closeNow + atr, MainQty: 1, AddQty: 0})
	pos := store.GetShort(symbol)
	shortAddOK := pos != nil && pos.AddQty == 0 && closeNow < pos.AvgPrice-atr

	return DebugCond{
		LowerBand:     lowerBand,
		Low:           lows[idx],
		Close:         closeNow,
		EMATrend:      emaTrend,
		RSI:           rsi,
		ADX:           adx,
		ADXPrev:       adxPrev,
		BaseFiltersOK: baseFilters,
		BearishCandle: closeNow < openNow,
		ShortMainOK:   shortMainOK,
		ShortAddOK:    shortAddOK,
	}
}
