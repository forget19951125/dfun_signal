package config

import (
	"os"
	"strconv"
)

type Config struct {
	BinanceBaseURL   string
	ProxyURL         string
	TelegramBotToken string
	TelegramChatID   string
	MinDailyVolume   float64
	ScanIntervalSec  int
	KlineLookback    int
	KlineInterval    string  // "1h" 或 "4h"，与 TV 图表周期必须一致（策略名 ETH 4H）
	ADXLimit         int     // ADX 阈值，默认 20
	ADXRequireRising bool    // ADX 必须上升(adx>adx[1])，默认 true
	KlineStoreDir    string  // K 线存储目录，默认 data/klines
	KlineMaxBars     int     // 单 symbol+tf 最多保留根数，默认 2000
	ScanConcurrency  int     // 扫描并发数，默认 6，避免 CPU 满载
	// 交易托管
	TradingEnabled      bool    // 是否启用自动交易，默认 false
	BinanceAPIKey       string  // 交易 API Key
	BinanceAPISecret    string  // 交易 API Secret
	MainNotionalUSDT       float64 // 底仓名义，默认 500
	AddNotionalUSDT        float64 // 加仓名义，默认 300
	ValidProfitFactorMin   float64 // 有效信号盈利因子下限，默认 2，> 此值才执行开仓
	MonitorIntervalSec     int     // 持仓监控间隔秒，默认 60（1 分钟）
}

func Load() *Config {
	minVol := 10_000_000.0
	if v := os.Getenv("MIN_DAILY_VOLUME"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil {
			minVol = f
		}
	}
	interval := 600 // 默认每 10 分钟扫描一次
	if v := os.Getenv("SCAN_INTERVAL_SEC"); v != "" {
		if i, err := strconv.Atoi(v); err == nil && i > 0 {
			interval = i
		}
	}
	lookback := 300
	if v := os.Getenv("KLINE_LOOKBACK"); v != "" {
		if i, err := strconv.Atoi(v); err == nil && i >= 250 {
			lookback = i
		}
	}
	baseURL := "https://fapi.binance.com"
	if v := os.Getenv("BINANCE_BASE_URL"); v != "" {
		baseURL = v
	}
	proxyURL := os.Getenv("HTTP_PROXY")
	if proxyURL == "" {
		proxyURL = os.Getenv("HTTPS_PROXY")
	}
	adxLimit := 20
	if v := os.Getenv("ADX_LIMIT"); v != "" {
		if i, err := strconv.Atoi(v); err == nil && i > 0 {
			adxLimit = i
		}
	}
	adxRequireRising := os.Getenv("ADX_REQUIRE_RISING") != "0"
	klineInterval := "1h"
	if v := os.Getenv("TIMEFRAME"); v == "4h" || v == "4H" {
		klineInterval = "4h"
	}
	klineStoreDir := "data/klines"
	if v := os.Getenv("KLINE_STORE_DIR"); v != "" {
		klineStoreDir = v
	}
	klineMaxBars := 2000
	if v := os.Getenv("KLINE_MAX_BARS"); v != "" {
		if i, err := strconv.Atoi(v); err == nil && i > 0 {
			klineMaxBars = i
		}
	}
	scanConcurrency := 6
	if v := os.Getenv("SCAN_CONCURRENCY"); v != "" {
		if i, err := strconv.Atoi(v); err == nil && i >= 1 && i <= 50 {
			scanConcurrency = i
		}
	}
	tradingEnabled := os.Getenv("TRADING_ENABLED") == "1"
	mainNotional := 500.0
	if v := os.Getenv("MAIN_NOTIONAL_USDT"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			mainNotional = f
		}
	}
	addNotional := 300.0
	if v := os.Getenv("ADD_NOTIONAL_USDT"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f > 0 {
			addNotional = f
		}
	}
	validPFMin := 2.0
	if v := os.Getenv("VALID_PROFIT_FACTOR_MIN"); v != "" {
		if f, err := strconv.ParseFloat(v, 64); err == nil && f >= 0 {
			validPFMin = f
		}
	}
	monitorInterval := 60 // 1 分钟
	if v := os.Getenv("MONITOR_INTERVAL_SEC"); v != "" {
		if i, err := strconv.Atoi(v); err == nil && i >= 60 && i <= 600 {
			monitorInterval = i
		}
	}
	return &Config{
		BinanceBaseURL:   baseURL,
		ProxyURL:         proxyURL,
		KlineInterval:    klineInterval,
		ADXLimit:         adxLimit,
		ADXRequireRising: adxRequireRising,
		TelegramBotToken: os.Getenv("TELEGRAM_BOT_TOKEN"),
		TelegramChatID:   os.Getenv("TELEGRAM_CHAT_ID"),
		MinDailyVolume:   minVol,
		ScanIntervalSec:  interval,
		KlineLookback:    lookback,
		KlineStoreDir:    klineStoreDir,
		KlineMaxBars:        klineMaxBars,
		ScanConcurrency:     scanConcurrency,
		TradingEnabled:      tradingEnabled,
		BinanceAPIKey:       os.Getenv("BINANCE_API_KEY"),
		BinanceAPISecret:    os.Getenv("BINANCE_API_SECRET"),
		MainNotionalUSDT:      mainNotional,
		AddNotionalUSDT:       addNotional,
		ValidProfitFactorMin:  validPFMin,
		MonitorIntervalSec:    monitorInterval,
	}
}
