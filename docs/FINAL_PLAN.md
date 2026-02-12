# dfun_signal 最终方案

整合：PnL 过滤推送 + K 线本地存储增量更新

---

## 一、K 线本地存储 + 增量更新

### 1.1 目的

减少每次扫描的 API 请求量和数据量，从「每 symbol 拉 1440 根」变为「仅拉 1～2 根新 bar」。

### 1.2 存储结构

```
data/klines/
  PIPPINUSDT_1h.json
  PIPPINUSDT_4h.json
  RIVERUSDT_1h.json
  ...
```

每个文件：JSON 数组，按 `OpenTime` 升序。单 symbol+tf 最多保留 2000 根。

### 1.3 增量逻辑

| 场景 | 行为 |
|------|------|
| 首次 / 无本地文件 | 拉取 1440 根，写入 |
| 有本地数据 | `startTime = 最后 CloseTime + 1`，只拉新 bar，去重追加 |

### 1.4 配置

- `KLINE_STORE_DIR`：存储目录，默认 `data/klines`
- `KLINE_MAX_BARS`：单 symbol+tf 最多保留根数，默认 2000

### 1.5 新增模块

- `internal/storage/klines.go`：`LoadOrFetchKlines(symbol, tf, minBars, client)`，内部做读写与增量拉取

---

## 二、PnL 过滤推送

### 2.1 目的

- 开仓：仅推送模拟盈利的 round
- 平仓：已推送过的开仓，对应平仓必须推送（不论盈亏）

### 2.2 推送规则

| 信号类型 | 条件 | 动作 |
|---------|------|------|
| **多底仓 / 空底仓** | 该 round 模拟盈利 | 推送；记录 `pushed[symbol].long/short = true` |
| **多底仓 / 空底仓** | 该 round 亏损 或 未平仓 | 不推送 |
| **多加仓 / 空加仓** | `pushed[symbol].long/short == true` | 推送 |
| **多出场 / 空出场** | `pushed[symbol].long/short == true` | 推送；随后清除 `pushed[symbol].long/short = false` |

### 2.3 持久化

- 文件：`data/pushed_entries.json`
- 结构：`{"PIPPINUSDT":{"long":false,"short":false}, ...}`

### 2.4 流程

1. `LoadOrFetchKlines(symbol, tf, 1440)` 取 K 线（优先本地，缺则/少则请求 Binance）
2. `BacktestSignals` → 全部信号
3. `RoundsWithFullPnL` → 每轮盈亏
4. 建立 entry → round 的映射（对应 round 是否盈利）
5. `LiveSignalsFromBacktest` → 最近 2 根 bar 待推送信号
6. 按规则过滤
7. 推送并更新 `pushed_entries.json`

### 2.5 新增/修改

- `internal/strategy/pnl_sim.go`：`EntryToRoundProfitMap(signals, rounds)`，entry → 是否盈利
- `internal/strategy/persistence.go`：`pushed_entries` 的 Load/Save
- `cmd/main.go`：`scanSymbol` 中接入 K 线存储 + PnL 过滤

---

## 三、整体数据流

```
每小时整点 2 分触发
  ↓
getFilteredSymbols() → 约 185 个 symbol
  ↓
对每个 symbol（并发）：
  ├─ LoadOrFetchKlines(symbol, tf, 1440)  ← 优先本地，增量拉取
  ├─ BacktestSignals → 全部信号
  ├─ RoundsWithFullPnL → 每轮盈亏
  ├─ EntryToRoundProfitMap → entry 是否盈利
  ├─ LiveSignalsFromBacktest → 最近 2 bar 信号
  ├─ 按规则过滤（PnL + pushed_entries）
  └─ 收集待推送信号
  ↓
SendSignalsBundle → 一次发到 TG
  ↓
更新 pushed_entries.json
```

---

## 四、实现顺序

1. **K 线存储**：`internal/storage/klines.go` + 修改 `scanSymbol` 使用 `LoadOrFetchKlines`
2. **PnL 过滤**：`EntryToRoundProfitMap` + `pushed_entries` + `scanSymbol` 过滤逻辑
3. **联调与部署**

---

## 五、文件变更清单

| 文件 | 变更 |
|------|------|
| `internal/storage/klines.go` | 新建：K 线存储与增量拉取 |
| `internal/strategy/pnl_sim.go` | 新增：`EntryToRoundProfitMap` |
| `internal/strategy/persistence.go` | 新增：`pushed_entries` Load/Save |
| `internal/binance/client.go` | 新增：`GetKlinesWithStartTime(symbol, tf, startTime, limit)` |
| `cmd/main.go` | 修改：`scanSymbol` 接入存储 + PnL 过滤 |
| `config/config.go` | 可选：`KlineStoreDir`、`KlineMaxBars` |
