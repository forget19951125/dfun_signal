# 扫描与推送逻辑说明

整点过了几分钟后执行扫描、计算、推送。当前逻辑如下：

---

## 一、触发时机

- **调度**：每小时整点 **2 分** 执行（如 08:02、09:02、10:02 北京时间）
- **目的**：延后 2 分钟，使 Binance 1H K 线在整点收盘后有时间更新完成

---

## 二、K 线数据获取

- **不使用缓存**，每次扫描对每个 symbol 分片拉取 `bc.GetKlinesChunked(symbol, tf, 1440)`
- 币安单次最多 500 根，需约 3 次请求拼出 1440 根供回测
- 最后一根 = 上一根已收盘 bar，保证换线后（如 00:02）能拿到 23:00 bar 的完整数据

---

## 三、信号计算流程（scanSymbol）

```
1. bc.GetKlinesChunked(symbol, tf, 1440) → 分片拉取 1440 根（约 3 次请求）
2. BacktestSignals(klines)              → 全历史信号
3. RoundsWithFullPnL(allSignals)         → 每轮 PnL（开仓→平仓）
4. TotalPnLBySymbolDirection(rounds)     → 按 symbol+direction 汇总总 PnL
5. LiveSignalsFromBacktest(..., allSignals) → 只取最近 1 根 bar 的信号
6. RoundProfitForSignal(...)             → 盈利因子=(总PnL+本金)/本金，>=1.2 有效
7. 多底仓/多加仓/空底仓/空加仓 一律推送，仅按盈利分配到有效/无效/待确认
8. 有信号才推送，并更新 data/last_signal_time.json
```

---

## 四、「最近 1 根 bar」的定义

- `cutoff = klines[n-1].OpenTime`（最后一根 K 线）
- 只保留 `Time >= cutoff` 的信号

**示例**（北京时间 00:02 执行）：

- 服务器 UTC，对应 16:02 UTC
- 1H 最后一根已收盘 bar：OpenTime = 15:00 UTC（即北京时间 23:00）
- 本次推送中的信号全部来自该 bar，时间显示为 **02-11 23:00 北京时间**

---

## 五、信号时间的含义

| 信号类型 | 时间来源 | 说明 |
|---------|----------|------|
| 多底仓/空底仓 | 条件 bar 的**下一根** OpenTime | 条件在 bar close 满足，fill 用下一 bar open |
| 多加仓/空加仓 | 同上 | 同上 |
| 多出场/空出场 | **当前 bar** 的 OpenTime | 触及 trail/止损时成交 |
| 空恐慌 | 当前 bar OpenTime + 1h | 1H 用整点显示 |

---

## 六、推送规则

- **每整点 2 分、32 分**各执行一次扫描
- **有信号才推送**：本次扫描若有任意信号则推送，无信号则不推送
- **记录 K 线时间**：推送成功后写入 `data/last_signal_time.json`，记录信号对应的 K 线时间；新信号对应新 bar，时间会变
- **分类**：按 round 盈利分有效/无效/待确认（未平仓为待确认）

---

## 七、已移除：K 线缓存

- 此前使用 `data/klines/` 本地缓存，存在 2 小时跳过增量导致数据滞后问题
- 现改为每次直拉，不再使用缓存，保证每次推送均为上一根 bar 的真实信号
