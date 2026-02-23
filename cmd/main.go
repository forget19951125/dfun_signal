package main

import (
	"log"
	"math"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/joho/godotenv"

	"github.com/dfun_signal/config"
	"github.com/dfun_signal/internal/binance"
	"github.com/dfun_signal/internal/storage"
	"github.com/dfun_signal/internal/strategy"
	"github.com/dfun_signal/internal/telegram"
	"github.com/dfun_signal/internal/trading"
)

// symbols4H 使用 4 小时 K 线的币种（BTC ETH BNB SOL SUI）
var symbols4H = map[string]bool{
	"BTCUSDT": true, "ETHUSDT": true, "BNBUSDT": true, "SOLUSDT": true, "SUIUSDT": true,
}

func main() {
	_ = godotenv.Load()
	cfg := config.Load()

	// PnL 模拟测试：PNL_SIM_TEST=1 SYMBOL=PIPPINUSDT 模拟 1 个月
	if os.Getenv("PNL_SIM_TEST") == "1" {
		runPnLSimTest(cfg)
		return
	}

	// 指定日期区间回测统计：BACKTEST_STATS=1 SYMBOL=MOODENGUSDT START_DATE=2025-12-14 END_DATE=2026-02-11
	if os.Getenv("BACKTEST_STATS") == "1" {
		runBacktestStats(cfg)
		return
	}

	// 模拟实盘扫描：LIVE_SIM=1 SYMBOL=ATOMUSDT 用 1440 根 K 计算 PF，与 scanSymbol 逻辑一致
	if os.Getenv("LIVE_SIM") == "1" {
		runLiveSim(cfg)
		return
	}

	if cfg.TelegramBotToken == "" || cfg.TelegramChatID == "" {
		log.Fatal("请设置环境变量 TELEGRAM_BOT_TOKEN 和 TELEGRAM_CHAT_ID")
	}

	bc := binance.NewClient(cfg.BinanceBaseURL, cfg.ProxyURL)
	tg := telegram.NewBot(cfg.TelegramBotToken, cfg.TelegramChatID, cfg.ProxyURL)

	// 支持 SYMBOL 环境变量指定回测标的，默认 HYPEUSDT（仅影响回测；实盘扫描用 getFilteredSymbols）
	symbol := os.Getenv("SYMBOL")
	if symbol == "" {
		symbol = "HYPEUSDT"
	}
	tf := cfg.KlineInterval
	if tf == "" {
		tf = "1h"
	}
	lookback := 1000
	if cfg.KlineLookback > lookback {
		lookback = cfg.KlineLookback
	}
	count := 10
	if c := os.Getenv("BACKTEST_COUNT"); c != "" {
		if n, err := strconv.Atoi(c); err == nil && n > 0 {
			count = n
		}
	}
	log.Printf("回测 %s 最近 %d 个信号（%s=%d根；周期需与 TV 一致）...", symbol, count, tf, lookback)
	klines, err1 := bc.GetKlinesChunked(symbol, tf, lookback)
	if err1 != nil {
		log.Fatalf("获取 K 线失败: %v", err1)
	}
	tfLabel := "1H"
	if tf == "4h" {
		tfLabel = "4H"
	}
	signals := strategy.BacktestSignals(symbol, klines, count, strategy.BacktestOpts{
		ADXLimit:         cfg.ADXLimit,
		ADXRequireRising: cfg.ADXRequireRising,
		Debug:            os.Getenv("DEBUG") == "1",
		Timeframe:        tfLabel,
	})
	log.Printf("%s 共 %d 根（周期需与 TV 图表一致）", tfLabel, len(klines))
	for i, s := range signals {
		tUTC := s.Time.UTC()
		log.Printf("最近信号 #%d: %s UTC | %s %s @ %.4f | %s",
			len(signals)-i, tUTC.Format("01-02 15:04"), s.Timeframe, s.Type, s.Price, s.Extra)
	}
	if len(signals) > 0 && os.Getenv("BACKTEST_ONLY") == "1" {
		log.Println("--- 信号 bar 的 O/H/L/C（与 TV BINANCE FUTURES 逐 bar 核对）---")
		for _, sig := range signals {
			ts := sig.Time.UnixMilli()
			for _, k := range klines {
				if k.OpenTime == ts || k.CloseTime == ts {
					log.Printf("  %s %s | O=%.4f H=%.4f L=%.4f C=%.4f",
						sig.Time.UTC().Format("01-02 15:04"), sig.Type, k.Open, k.High, k.Low, k.Close)
					break
				}
			}
		}
	}
	if len(signals) == 0 {
		log.Println("无历史信号（策略条件未触发）")
	}

	if os.Getenv("BACKTEST_ONLY") == "1" {
		log.Println("BACKTEST_ONLY=1，仅回测模式，退出")
		return
	}

	// 实盘扫描：回测引擎计算，日交易量>=1000万，BTC/ETH/BNB/SOL/SUI 用 4H
	// 每整点 2 分、32 分各执行一次；有信号才推送，并记录 K 线时间
	pushedEntries := strategy.NewPushedEntries()
	lastSignal := strategy.NewLastSignalState()
	pushedSignals := strategy.NewPushedSignalsStore()
	posStore := trading.NewPositionStore()
	if err := posStore.Load(); err != nil {
		log.Printf("加载 positions 失败: %v", err)
	}
	accountID := "default"
	if cfg.TradingEnabled && cfg.BinanceAPIKey != "" && cfg.BinanceAPISecret != "" {
		tc := binance.NewTradingClient(cfg.BinanceBaseURL, cfg.BinanceAPIKey, cfg.BinanceAPISecret, cfg.ProxyURL)
		log.Printf("[启动] 开始同步币安已有持仓...")
		if err := posStore.SyncFromBinance(accountID, tc); err != nil {
			log.Printf("[启动] 同步币安已有持仓失败: %v", err)
		} else if err := posStore.Save(); err != nil {
			log.Printf("[启动] 保存同步后的 positions 失败: %v", err)
		}
		posStore.LogSummary(accountID)
		go trading.RunPositionMonitor(bc, tc, posStore, cfg, tg, accountID)
	}
	log.Println("启动时先执行一次分析，之后每整点 2 分、32 分各执行...")
	runScan(bc, tg, cfg, pushedEntries, lastSignal, pushedSignals, posStore)

	for {
		now := time.Now()
		next02 := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 2, 0, 0, now.Location())
		next32 := time.Date(now.Year(), now.Month(), now.Day(), now.Hour(), 32, 0, 0, now.Location())
		var next time.Time
		if now.Before(next02) {
			next = next02
		} else if now.Before(next32) {
			next = next32
		} else {
			next = next02.Add(time.Hour)
		}
		d := next.Sub(now)
		log.Printf("下次分析: %s (%.0f 分钟后)", next.Format("15:04:05"), d.Minutes())
		time.Sleep(d)
		runScan(bc, tg, cfg, pushedEntries, lastSignal, pushedSignals, posStore)
	}
}

func runBacktestStats(cfg *config.Config) {
	symbol := os.Getenv("SYMBOL")
	if symbol == "" {
		symbol = "MOODENGUSDT"
	}
	startStr := os.Getenv("START_DATE")
	if startStr == "" {
		startStr = "2025-12-14"
	}
	endStr := os.Getenv("END_DATE")
	if endStr == "" {
		endStr = "2026-02-11"
	}
	startTime, err1 := time.ParseInLocation("2006-01-02", startStr, time.UTC)
	if err1 != nil {
		log.Fatalf("START_DATE 格式错误，需 YYYY-MM-DD: %v", err1)
	}
	endTime, err2 := time.ParseInLocation("2006-01-02", endStr, time.UTC)
	if err2 != nil {
		log.Fatalf("END_DATE 格式错误，需 YYYY-MM-DD: %v", err2)
	}
	endTime = endTime.Add(24*time.Hour - time.Second) // 含当日 23:59:59

	// 拉取 K 线：需 250 根 warmup，故 startTime 往前推
	warmupStart := startTime.Add(-250 * time.Hour)
	klines, err := binance.NewClient(cfg.BinanceBaseURL, cfg.ProxyURL).GetKlinesInRange(symbol, "1h", warmupStart.UnixMilli(), endTime.UnixMilli())
	if err != nil {
		log.Fatalf("获取 K 线失败: %v", err)
	}
	if len(klines) < 250 {
		log.Fatalf("K 线不足 250 根（warmup），仅 %d 根", len(klines))
	}

	opts := strategy.BacktestOpts{
		ADXLimit: cfg.ADXLimit, ADXRequireRising: cfg.ADXRequireRising, Timeframe: "1H",
		Debug: os.Getenv("DEBUG") == "1",
	}
	if os.Getenv("TV_ALIGN") == "1" && symbol == "SOMIUSDT" {
		t, _ := time.ParseInLocation("2006-01-02 15:04", "2025-12-22 19:00", time.UTC)
		opts.TradingStartTime = t // TV 数据从 12-22 起，该时刻清空使首笔=20:00 底仓、加仓=12-23 04:00
	}
	signals := strategy.BacktestSignals(symbol, klines, 99999, opts)
	rounds := strategy.RoundsWithFullPnLSplitByTV(signals) // TV 口径：底仓+加仓各 1 笔

	// 只统计该 symbol 且在日期范围内的 round（按 ExitTime）
	// TV_ALIGN=1 时，仅统计 EntryTime >= TV 首笔交易日期的 round，便于与 TV 逐笔对照
	startMs := startTime.UnixMilli()
	endMs := endTime.UnixMilli()
	tvMinEntryMs := int64(0)
	if os.Getenv("TV_ALIGN") == "1" {
		switch symbol {
		case "MOODENGUSDT":
			t, _ := time.ParseInLocation("2006-01-02 15:04", "2025-12-29 04:00", time.UTC)
			tvMinEntryMs = t.UnixMilli()
		case "SOMIUSDT":
			// TV 首笔 12-22 20:00；TradingStartTime 已使底仓/加仓与 TV 一致，此过滤为兜底
			t, _ := time.ParseInLocation("2006-01-02 15:04", "2025-12-22 20:00", time.UTC)
			tvMinEntryMs = t.UnixMilli()
		}
	}
	var inRange []strategy.RoundPnL
	for _, r := range rounds {
		if r.Symbol != symbol {
			continue
		}
		exMs := r.ExitTime.UnixMilli()
		if exMs < startMs || exMs > endMs {
			continue
		}
		if tvMinEntryMs > 0 && r.EntryTime.UnixMilli() < tvMinEntryMs {
			continue
		}
		inRange = append(inRange, r)
	}

	// 统计
	totalTrades := len(inRange)
	var totalPnL, grossProfit, grossLoss float64
	wins := 0
	for _, r := range inRange {
		totalPnL += r.PnLUSDT
		if r.Profit {
			grossProfit += r.PnLUSDT
			wins++
		} else {
			grossLoss += math.Abs(r.PnLUSDT)
		}
	}
	winRate := 0.0
	if totalTrades > 0 {
		winRate = float64(wins) / float64(totalTrades) * 100
	}
	profitFactor := 0.0
	if grossLoss > 0 {
		profitFactor = grossProfit / grossLoss
	} else if grossProfit > 0 {
		profitFactor = 999.99
	} else {
		profitFactor = 0
	}

	if tvMinEntryMs > 0 {
		log.Printf("（TV_ALIGN=1：仅统计 EntryTime >= TV 首笔的 round）")
	}
	log.Printf("===== %s 回测统计 (%s ~ %s) =====", symbol, startStr, endStr)
	log.Printf("总交易次数: %d", totalTrades)
	log.Printf("胜率: %.1f%%", winRate)
	log.Printf("总盈亏: %.2f USDT", totalPnL)
	log.Printf("盈利因子: %.2f", profitFactor)
	log.Println("================================")
	if totalTrades > 0 {
		log.Println("--- 交易清单（可与 TV 逐笔对照）---")
		for i, r := range inRange {
			emoji := "✅"
			if !r.Profit {
				emoji = "❌"
			}
			log.Printf("  #%2d %s %s | 入场 %s @%.4f 出场 %s @%.4f | 净损益 %.2f USDT (%.2f%%)",
				i+1, emoji, r.Direction, r.EntryTime.UTC().Format("01-02 15:04"), r.EntryPrice, r.ExitTime.UTC().Format("01-02 15:04"), r.ExitPrice, r.PnLUSDT, (r.PnLUSDT/strategy.SimNotionalUSDT)*100)
		}
	}
	// 输出完整信号序列（进场+出场，便于与 TV 交易清单逐行对照）
	log.Println("--- 信号序列（进场/出场按时间排序）---")
	var inRangeSigs []*strategy.Signal
	for _, s := range signals {
		if s.Symbol != symbol {
			continue
		}
		ms := s.Time.UnixMilli()
		if ms >= startMs && ms <= endMs {
			inRangeSigs = append(inRangeSigs, s)
		}
	}
	sort.Slice(inRangeSigs, func(i, j int) bool { return inRangeSigs[i].Time.Before(inRangeSigs[j].Time) })
	tradeNo := 0
	for _, s := range inRangeSigs {
		label := string(s.Type)
		switch s.Type {
		case strategy.SignalLongMain:
			tradeNo++
			label = "多头进场 多底仓"
		case strategy.SignalLongAdd:
			label = "多头进场 多加仓"
		case strategy.SignalLongExit:
			label = "多头出场 趋势离场"
		case strategy.SignalShortMain:
			tradeNo++
			label = "空头进场 空底仓"
		case strategy.SignalShortAdd:
			label = "空头进场 空加仓"
		case strategy.SignalShortExit:
			label = "空头出场 趋势离场"
		default:
			label = string(s.Type)
		}
		log.Printf("  交易#%2d | %s | %s | 价格 %.4f", tradeNo, s.Time.UTC().Format("01-02 15:04"), label, s.Price)
	}
}

// runLiveSim 模拟实盘扫描：用 1440 根 K 计算 PF，与 scanSymbol 逻辑完全一致
func runLiveSim(cfg *config.Config) {
	symbol := os.Getenv("SYMBOL")
	if symbol == "" {
		symbol = "ATOMUSDT"
	}
	tf := "1h"
	tfLabel := "1H"
	if symbols4H[symbol] {
		tf = "4h"
		tfLabel = "4H"
	}
	required := storage.KlineSimBars
	if cfg.KlineLookback > required {
		required = cfg.KlineLookback
	}
	bc := binance.NewClient(cfg.BinanceBaseURL, cfg.ProxyURL)
	klines, err := bc.GetKlinesChunked(symbol, tf, required)
	if err != nil {
		log.Fatalf("获取 K 线失败: %v", err)
	}
	opts := strategy.BacktestOpts{
		ADXLimit:         cfg.ADXLimit,
		ADXRequireRising: cfg.ADXRequireRising,
		Timeframe:        tfLabel,
	}
	allSignals := strategy.BacktestSignals(symbol, klines, 9999, opts)
	rounds := strategy.RoundsWithFullPnLSplitByTV(allSignals)
	grossMap := strategy.GrossProfitLossBySymbol(rounds)
	minPF := cfg.ValidProfitFactorMin
	if minPF <= 0 {
		minPF = 2.0
	}
	log.Printf("===== %s 实盘模拟（%d 根 %s K，多空合并 PF）=====", symbol, len(klines), tfLabel)
	for sym, gl := range grossMap {
		pf := 0.0
		if gl.GrossLoss > 0 {
			pf = gl.GrossProfit / gl.GrossLoss
		} else if gl.GrossProfit > 0 {
			pf = 999.99
		}
		valid := pf >= minPF
		log.Printf("  %s: grossProfit=%.1f grossLoss=%.1f 盈利因子=%.2f 有效=%v (需>=%.2f)", sym, gl.GrossProfit, gl.GrossLoss, pf, valid, minPF)
	}
	recentSigs := strategy.LiveSignalsFromBacktest(symbol, klines, opts, allSignals)
	log.Printf("最近 1 根 bar 信号数: %d", len(recentSigs))
	for _, s := range recentSigs {
		rp := strategy.RoundProfitForSignal(s, grossMap, minPF)
		valid := rp != nil && *rp
		log.Printf("  %s %s @ %.4f RoundProfit=%v 会执行=%v", s.Type, s.Symbol, s.Price, valid, valid)
	}
}

func runPnLSimTest(cfg *config.Config) {
	symbol := os.Getenv("SYMBOL")
	if symbol == "" {
		symbol = "PIPPINUSDT"
	}
	klinesCount := 720
	if c := os.Getenv("PNL_SIM_KLINES"); c != "" {
		if n, err := strconv.Atoi(c); err == nil && n >= 250 {
			klinesCount = n
		}
	}
	bc := binance.NewClient(cfg.BinanceBaseURL, cfg.ProxyURL)
	log.Printf("PnL 模拟测试: %s, %d 根 K 线 (10000 USDT/笔)", symbol, klinesCount)
	klines, err := bc.GetKlinesChunked(symbol, "1h", klinesCount)
	if err != nil {
		log.Fatalf("获取 K 线失败: %v", err)
	}
	signals := strategy.BacktestSignals(symbol, klines, 999, strategy.BacktestOpts{
		ADXLimit: cfg.ADXLimit, ADXRequireRising: cfg.ADXRequireRising, Timeframe: "1H",
	})
	rounds := strategy.RoundsWithFullPnL(signals)
	log.Printf("信号数: %d, 交易轮数: %d", len(signals), len(rounds))
	log.Println("--- 信号明细（可与 TV 对照）---")
	for _, s := range signals {
		log.Printf("  %s %s @ %.4f | %s", s.Time.UTC().Format("01-02 15:04"), s.Type, s.Price, s.Extra)
	}
	log.Println("--- 每轮 PnL ---")
	var totalPnL float64
	for i, r := range rounds {
		totalPnL += r.PnLUSDT
		emoji := "❌"
		if r.Profit {
			emoji = "✅"
		}
		log.Printf("  轮 %d %s %s | PnL=%.2f USDT | 累计 %.2f", i+1, emoji, r.Direction, r.PnLUSDT, totalPnL)
	}
	log.Printf("累计 PnL: %.2f USDT (可对比 TV 回测)", totalPnL)
}

// filterPanicWhenAddSameBar 同一 symbol 同 bar 若同时有 空恐慌收割 和 空加仓，过滤掉 空恐慌收割（加仓优先）
func filterPanicWhenAddSameBar(signals []*strategy.Signal) []*strategy.Signal {
	type key struct {
		symbol string
		ms     int64
	}
	hasShortAdd := make(map[key]bool)
	for _, s := range signals {
		if s.Type == strategy.SignalShortAdd {
			hasShortAdd[key{s.Symbol, s.Time.UnixMilli()}] = true
		}
	}
	var out []*strategy.Signal
	for _, s := range signals {
		if s.Type == strategy.SignalShortPanic {
			k := key{s.Symbol, s.Time.UnixMilli()}
			if hasShortAdd[k] {
				continue
			}
		}
		out = append(out, s)
	}
	return out
}

// filterOpenWhenExitSameBar 同一 symbol 同 bar 若有 多出场/空出场，过滤掉该 bar 的 多底仓/空底仓
// 避免 TV 平仓时仍推送开仓（回测可能与 TV trail  timing 不同步）
func filterOpenWhenExitSameBar(signals []*strategy.Signal) []*strategy.Signal {
	type key struct {
		symbol string
		ms     int64
	}
	hasLongExit := make(map[key]bool)
	hasShortExit := make(map[key]bool)
	for _, s := range signals {
		k := key{s.Symbol, s.Time.UnixMilli()}
		if s.Type == strategy.SignalLongExit {
			hasLongExit[k] = true
		}
		if s.Type == strategy.SignalShortExit {
			hasShortExit[k] = true
		}
	}
	var out []*strategy.Signal
	for _, s := range signals {
		k := key{s.Symbol, s.Time.UnixMilli()}
		if s.Type == strategy.SignalLongMain && hasLongExit[k] {
			continue
		}
		if s.Type == strategy.SignalShortMain && hasShortExit[k] {
			continue
		}
		out = append(out, s)
	}
	return out
}

func getFilteredSymbols(bc *binance.Client, minVol float64) ([]string, error) {
	all, err := bc.GetUSDTPerpetuals()
	if err != nil {
		return nil, err
	}
	tickers, err := bc.GetAll24hTickers()
	if err != nil {
		return nil, err
	}
	var filtered []string
	for _, s := range all {
		t, ok := tickers[s]
		if !ok {
			continue
		}
		qv, _ := strconv.ParseFloat(t.QuoteVolume, 64)
		if qv >= minVol {
			filtered = append(filtered, s)
		}
	}
	return filtered, nil
}

func runScan(bc *binance.Client, tg *telegram.Bot, cfg *config.Config, pushed *strategy.PushedEntries, lastSignal *strategy.LastSignalState, pushedSignals *strategy.PushedSignalsStore, posStore *trading.PositionStore) {
	scanTime := time.Now()
	symbols, err := getFilteredSymbols(bc, cfg.MinDailyVolume)
	if err != nil {
		log.Printf("[%s] 获取币种列表失败: %v", scanTime.Format("15:04:05"), err)
		return
	}
	log.Printf("[%s] 开始扫描 %d 个币种（回测引擎，日交易量>=%.0f万，整点 2/32 分统计）...", scanTime.Format("15:04:05"), len(symbols), cfg.MinDailyVolume/1e4)

	if err := pushed.Load(); err != nil {
		log.Printf("[%s] 加载 pushed_entries 失败: %v", scanTime.Format("15:04:05"), err)
	}
	if err := pushedSignals.Load(); err != nil {
		log.Printf("[%s] 加载 pushed_signals 失败: %v", scanTime.Format("15:04:05"), err)
	}

	var allSignals []*strategy.Signal
	var mu sync.Mutex
	var wg sync.WaitGroup
	conc := cfg.ScanConcurrency
	if conc <= 0 {
		conc = 6
	}
	sem := make(chan struct{}, conc)
	for _, sym := range symbols {
		wg.Add(1)
		sem <- struct{}{}
		go func(symbol string) {
			defer wg.Done()
			defer func() { <-sem }()
			sigs := scanSymbol(bc, symbol, cfg, pushed)
			if len(sigs) > 0 {
				mu.Lock()
				allSignals = append(allSignals, sigs...)
				mu.Unlock()
			}
		}(sym)
	}
	wg.Wait()

	// 同一 symbol 同 bar 若有 多出场/空出场，过滤掉该 bar 的 多底仓/空底仓（TV 平仓时不应再收开仓信号）
	// 必须对 allSignals 生效，确保 TG 推送与交易执行使用同一信号集
	allSignalsFiltered := filterOpenWhenExitSameBar(allSignals)
	allSignalsFiltered = filterPanicWhenAddSameBar(allSignalsFiltered)

	// 过滤已推送过的信号（02 分和 32 分会扫到同一 bar，避免重复推送到 TG）
	newSignals := pushedSignals.FilterNew(allSignalsFiltered)

	// 只要有新信号才推送，并记录 K 线时间（新信号对应新 bar，时间会变）
	if len(newSignals) > 0 {
		if err := tg.SendSignalsBundle(newSignals, scanTime); err != nil {
			log.Printf("TG 推送失败: %v", err)
		} else {
			pushedSignals.AddAll(newSignals)
			// 取信号对应的 K 线时间（最新 bar）
			var barTime time.Time
			for _, s := range newSignals {
				if s.Time.After(barTime) {
					barTime = s.Time
				}
			}
			if err := lastSignal.Save(barTime); err != nil {
				log.Printf("[%s] 保存 last_signal_time 失败: %v", scanTime.Format("15:04:05"), err)
			}
			dup := len(allSignalsFiltered) - len(newSignals)
			if dup > 0 {
				log.Printf("[%s] 扫描完成，推送 %d 条到群组（过滤 02/32 分重复 %d 条），K 线时间 %s", scanTime.Format("15:04:05"), len(newSignals), dup, barTime.Format("01-02 15:04"))
			} else {
				log.Printf("[%s] 扫描完成，推送 %d 条信号到群组，K 线时间 %s", scanTime.Format("15:04:05"), len(newSignals), barTime.Format("01-02 15:04"))
			}
		}
		// 交易托管：使用与 TG 一致的 allSignalsFiltered，确保推送与执行一致
		if cfg.TradingEnabled && cfg.BinanceAPIKey != "" && cfg.BinanceAPISecret != "" {
			runTrading(cfg, allSignalsFiltered, posStore)
		}
	} else if len(allSignalsFiltered) > 0 {
		log.Printf("[%s] 扫描完成，本次 %d 条信号均已推送过（02/32 分去重），不再重复推送到 TG", scanTime.Format("15:04:05"), len(allSignalsFiltered))
		// 交易托管照常执行，executed_store 会跳过已执行的
		if cfg.TradingEnabled && cfg.BinanceAPIKey != "" && cfg.BinanceAPISecret != "" {
			runTrading(cfg, allSignalsFiltered, posStore)
		}
	} else {
		if len(allSignals) == 0 {
			log.Printf("[%s] 扫描完成，本次无信号（%d 币种策略均未触发），不推送", scanTime.Format("15:04:05"), len(symbols))
		} else {
			log.Printf("[%s] 扫描完成，本次 %d 条信号经 filter 后归零，不推送", scanTime.Format("15:04:05"), len(allSignals))
		}
	}

	if err := pushedSignals.Save(); err != nil {
		log.Printf("[%s] 保存 pushed_signals 失败: %v", scanTime.Format("15:04:05"), err)
	}
	if err := pushed.Save(); err != nil {
		log.Printf("[%s] 保存 pushed_entries 失败: %v", scanTime.Format("15:04:05"), err)
	}
}

// sortSignalsForExecution 确保同一 symbol 先执行 多出场/空出场 再执行 多底仓/空底仓
func sortSignalsForExecution(signals []*strategy.Signal) []*strategy.Signal {
	cpy := make([]*strategy.Signal, len(signals))
	copy(cpy, signals)
	// 出场类优先于入场类（同一 symbol 同 bar 时）
	exitTypes := map[strategy.SignalType]bool{
		strategy.SignalLongExit: true, strategy.SignalShortExit: true,
		strategy.SignalShortPanic: true,
	}
	entryTypes := map[strategy.SignalType]bool{
		strategy.SignalLongMain: true, strategy.SignalShortMain: true,
		strategy.SignalLongAdd: true, strategy.SignalShortAdd: true,
	}
	sort.Slice(cpy, func(i, j int) bool {
		a, b := cpy[i], cpy[j]
		if a.Symbol != b.Symbol {
			return a.Symbol < b.Symbol
		}
		// 同 symbol：出场优先于入场
		aExit, bExit := exitTypes[a.Type], exitTypes[b.Type]
		aEntry, bEntry := entryTypes[a.Type], entryTypes[b.Type]
		if aExit && bEntry {
			return true
		}
		if aEntry && bExit {
			return false
		}
		return a.Time.Before(b.Time)
	})
	return cpy
}

func runTrading(cfg *config.Config, signals []*strategy.Signal, posStore *trading.PositionStore) {
	executedStore := trading.NewExecutedStore()
	if err := executedStore.Load(); err != nil {
		log.Printf("[交易] 加载 executed_signals 失败: %v", err)
	}
	client := binance.NewTradingClient(cfg.BinanceBaseURL, cfg.BinanceAPIKey, cfg.BinanceAPISecret, cfg.ProxyURL)
	executor := trading.NewExecutor(cfg.MainNotionalUSDT, cfg.AddNotionalUSDT, cfg.ValidProfitFactorMin)
	accountID := "default"
	executed := 0
	posStoreModified := false
	signals = sortSignalsForExecution(signals)
	log.Printf("[交易] 待执行 %d 条: %v", len(signals), trading.SignalSummary(signals))
	for _, s := range signals {
		if executor.Execute(client, s, executedStore, accountID) {
			executed++
			switch s.Type {
			case strategy.SignalLongMain:
				posStore.AddLong(accountID, s.Symbol, s.Price)
				posStoreModified = true
			case strategy.SignalShortMain:
				posStore.AddShort(accountID, s.Symbol, s.Price)
				posStoreModified = true
			case strategy.SignalLongExit, strategy.SignalShortExit:
				posStore.Remove(accountID, s.Symbol)
				posStoreModified = true
			}
		}
	}
	if executed > 0 {
		if err := executedStore.Save(); err != nil {
			log.Printf("[交易] 保存 executed_signals 失败: %v", err)
		}
		log.Printf("[交易] 本次执行 %d 笔", executed)
	}
	if posStoreModified {
		if err := posStore.Save(); err != nil {
			log.Printf("[交易] 保存 positions 失败: %v", err)
		}
		posStore.LogSummary(accountID)
	}
}

// scanSymbol 用回测引擎计算该币种最近 1 根 bar 的信号，BTC/ETH/BNB/SOL/SUI 用 4H，其余 1H
// 每次直拉最新 K 线（不缓存），只推送上一根已收盘 bar 的信号
func scanSymbol(bc *binance.Client, symbol string, cfg *config.Config, pushed *strategy.PushedEntries) []*strategy.Signal {
	t0 := time.Now()
	tf := "1h"
	tfLabel := "1H"
	if symbols4H[symbol] {
		tf = "4h"
		tfLabel = "4H"
	}

	// 分片拉取 1440 根供回测（币安单次最多 500，需约 3 次请求）
	required := storage.KlineSimBars
	if cfg.KlineLookback > required {
		required = cfg.KlineLookback
	}
	klines, err := bc.GetKlinesChunked(symbol, tf, required)
	tFetch := time.Since(t0)
	if err != nil {
		return nil
	}

	t1 := time.Now()
	opts := strategy.BacktestOpts{
		ADXLimit:         cfg.ADXLimit,
		ADXRequireRising: cfg.ADXRequireRising,
		Timeframe:        tfLabel,
	}

	allSignals := strategy.BacktestSignals(symbol, klines, 9999, opts)
	rounds := strategy.RoundsWithFullPnLSplitByTV(allSignals)
	totalPnLMap := strategy.TotalPnLBySymbol(rounds)
	grossMap := strategy.GrossProfitLossBySymbol(rounds)
	tBacktest := time.Since(t1)

	recentSigs := strategy.LiveSignalsFromBacktest(symbol, klines, opts, allSignals)

	minPF := cfg.ValidProfitFactorMin
	if minPF <= 0 {
		minPF = 2.0
	}
	var result []*strategy.Signal
	totalRounds, winRate := strategy.TotalRoundsAndWinRate(rounds)
	for _, s := range recentSigs {
		// 复制一份以便设置 RoundProfit、TotalPnLUSDT、ProfitFactor、TotalRounds、WinRate，避免修改共享对象
		sig := *s
		sig.RoundProfit = strategy.RoundProfitForSignal(s, grossMap, minPF)
		sig.TotalPnLUSDT, sig.ProfitFactor = strategy.TotalPnLAndClassicProfitFactor(s, totalPnLMap, grossMap)
		sig.TotalRounds = totalRounds
		sig.WinRate = winRate
		s = &sig

		result = append(result, s)
		switch s.Type {
		case strategy.SignalLongMain:
			pushed.SetLong(symbol, true)
		case strategy.SignalShortMain:
			pushed.SetShort(symbol, true)
		case strategy.SignalLongExit:
			pushed.SetLong(symbol, false)
		case strategy.SignalShortExit:
			pushed.SetShort(symbol, false)
		}
	}

	total := time.Since(t0)
	// 耗时>3s 时打印分解，便于排查慢币种
	if total > 3*time.Second {
		log.Printf("  [耗时] %s 总%.1fs (拉取%.2fs 回测%.2fs)", symbol, total.Seconds(), tFetch.Seconds(), tBacktest.Seconds())
	}
	for _, s := range result {
		log.Printf("  ✓ %s %s @ %.4f", symbol, s.Type, s.Price)
	}
	return result
}
