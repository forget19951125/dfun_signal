# dfun_signal

基于 TradingView Pine Script 策略的币安合约信号通知系统。策略与 TV 脚本一致，通过 Telegram 推送信号。

## 功能

- 监控币安全部 USDT 永续合约
- 过滤：日成交量 ≥ 1000 万 USDT
- **山寨币**（除下方 5 个外）：1H 周期，做多/做空均用 1H（多底仓、多加仓、跟踪止盈/止损；空底仓、空加仓、恐慌收割 50%、SuperTrend 止损）
- **BTC、ETH、BNB、SOL、SUI**：4H 周期，做多/做空均用 4H
- Telegram 群组实时推送

## 配置

| 环境变量 | 必填 | 说明 |
|----------|------|------|
| `TELEGRAM_BOT_TOKEN` | ✓ | Telegram Bot Token |
| `TELEGRAM_CHAT_ID` | ✓ | 群组 Chat ID |
| `MIN_DAILY_VOLUME` |   | 最低日成交量 USDT，默认 10000000 |
| `SCAN_INTERVAL_SEC` |   | 扫描间隔秒数，默认 300 |
| `KLINE_LOOKBACK` |    | K 线回看根数，默认 300 |
| `BINANCE_BASE_URL` |   | Binance API 地址，默认 https://fapi.binance.com |
| `ADX_LIMIT` |   | ADX 阈值，默认 20 |
| `ADX_REQUIRE_RISING` |   | ADX 是否必须上升，默认 1；设 0 可放宽以匹配 TV |

### 获取 Telegram Chat ID

1. 创建 Bot：找 @BotFather，发送 `/newbot`
2. 将 Bot 拉入群组
3. 在群组发一条消息后，访问 `https://api.telegram.org/bot<TOKEN>/getUpdates` 查看 `chat.id`（群组 ID 通常为负数）

## 运行

```bash
export TELEGRAM_BOT_TOKEN="your_bot_token"
export TELEGRAM_CHAT_ID="-1001234567890"
go run ./cmd
```

或编译后运行：

```bash
go build -o dfun_signal ./cmd
./dfun_signal
```

## 注意事项

- 持仓状态会持久化到 `positions.json`，重启后自动恢复
- 建议部署在稳定运行的环境（如云服务器）
