package trading

import (
	"fmt"
	"log"
	"math"
	"time"

	"github.com/dfun_signal/config"
	"github.com/dfun_signal/internal/binance"
	"github.com/dfun_signal/internal/telegram"
)

// LongTrailPct 多单跟踪止盈回撤比例，与策略一致
const LongTrailPct = 0.15

// RunPositionMonitor 持仓监控循环：每 N 分钟检查多仓是否触及 15% 跟踪止盈
// accountID 用于区分不同账号，点位分开
func RunPositionMonitor(bc *binance.Client, tc *binance.TradingClient, posStore *PositionStore, cfg *config.Config, tg *telegram.Bot, accountID string) {
	interval := time.Duration(cfg.MonitorIntervalSec) * time.Second
	if interval < 60*time.Second {
		interval = 60 * time.Second
	}
	log.Printf("[监控] 持仓止盈监控已启动 (账号=%s)，间隔 %v", accountID, interval)
	for {
		time.Sleep(interval)
		if !cfg.TradingEnabled || cfg.BinanceAPIKey == "" || cfg.BinanceAPISecret == "" {
			continue
		}
		if err := posStore.Load(); err != nil {
			log.Printf("[监控] 加载 positions 失败: %v", err)
			continue
		}
		symbols := posStore.GetLongSymbols(accountID)
		if len(symbols) == 0 {
			continue
		}
		log.Printf("[监控] 本轮检查 %d 个多仓: %v", len(symbols), symbols)
		for _, symbol := range symbols {
			checkLongTrailStop(bc, tc, posStore, tg, accountID, symbol)
		}
	}
}

func checkLongTrailStop(bc *binance.Client, tc *binance.TradingClient, posStore *PositionStore, tg *telegram.Bot, accountID, symbol string) {
	tracked := posStore.Get(accountID, symbol)
	if tracked == nil || tracked.Direction != "long" {
		return
	}
	// 确认币安仍有该多仓
	pos, err := tc.GetLongPosition(symbol)
	if err != nil {
		log.Printf("[监控] %s 查询持仓失败: %v", symbol, err)
		return
	}
	if pos == nil || math.Abs(pos.Size) < 0.0001 {
		log.Printf("[监控] %s 币安已无多仓，从 store 移除", symbol)
		posStore.Remove(accountID, symbol)
		_ = posStore.Save()
		return
	}
	// 拉取 1H K 线从开仓时刻至今，计算 HighSinceEntry
	// 对齐到整点：开仓所在 bar 的 OpenTime
	entryMs := tracked.EntryTime.UnixMilli()
	barMs := int64(3600 * 1000) // 1H
	startMs := (entryMs / barMs) * barMs
	
	klines, err := bc.GetKlinesWithStartTime(symbol, "1h", startMs, 500)
	if err != nil || len(klines) == 0 {
		log.Printf("[监控] %s 拉取 K 线失败: %v", symbol, err)
		return
	}
	highSinceEntry := tracked.EntryPrice
	lowSinceEntry := klines[0].Low
	for _, k := range klines {
		if k.High > highSinceEntry {
			highSinceEntry = k.High
		}
		if k.Low < lowSinceEntry {
			lowSinceEntry = k.Low
		}
	}
	trailStop := highSinceEntry * (1 - LongTrailPct)

	// 获取当前价格
	markPrice, err := tc.GetPrice(symbol)
	if err != nil {
		log.Printf("[监控] %s 获取价格失败: %v", symbol, err)
		return
	}
	distPct := (markPrice - trailStop) / trailStop * 100
	log.Printf("[监控] %s 开仓=%.4f 开仓时间=%s | 最高=%.4f 最低=%.4f 止盈线=%.4f 现价=%.4f 距止盈=%.2f%%",
		symbol, tracked.EntryPrice, tracked.EntryTime.Format("01-02 15:04"), highSinceEntry, lowSinceEntry, trailStop, markPrice, distPct)
	if markPrice < trailStop {
		log.Printf("[监控] %s 触及跟踪止盈: 高价=%.4f 止盈=%.4f 现价=%.4f", symbol, highSinceEntry, trailStop, markPrice)
		if err := tc.CloseLongPosition(symbol); err != nil {
			log.Printf("[监控] %s 平多失败: %v", symbol, err)
			return
		}
		// 回撤百分比：从最高价到成交价
		drawdownPct := (highSinceEntry - markPrice) / highSinceEntry * 100
		// 利润百分比：从开仓到成交
		profitPct := (markPrice - tracked.EntryPrice) / tracked.EntryPrice * 100
		log.Printf("[监控] ✓ %s 多出场 执行成功 (跟踪止盈 利润%.2f%%)", symbol, profitPct)

		if tg != nil {
			msg := formatTrailStopNotify(symbol, highSinceEntry, lowSinceEntry, markPrice, tracked.EntryPrice, drawdownPct, profitPct)
			if err := tg.SendMessage(msg); err != nil {
				log.Printf("[监控] TG 推送平仓通知失败: %v", err)
			}
		}

		posStore.Remove(accountID, symbol)
		_ = posStore.Save()
	}
}

func formatTrailStopNotify(symbol string, highPrice, lowPrice, exitPrice, entryPrice, drawdownPct, profitPct float64) string {
	return fmt.Sprintf(`🛑 <b>跟踪止盈 · 保住利润</b>

币种: <code>%s</code>
达到 15%% 回撤，已平仓

📈 最高价: %.4f
📉 最低价: %.4f
💰 成交价: %.4f
📊 回撤: %.2f%%
✅ 利润: %.2f%%

🕐 %s 北京时间`,
		symbol, highPrice, lowPrice, exitPrice, drawdownPct, profitPct,
		time.Now().In(telegram.BeijingTZ()).Format("01-02 15:04"))
}
