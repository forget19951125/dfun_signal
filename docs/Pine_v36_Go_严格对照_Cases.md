# Pine v36 与 Go 严格对照 — 差异 Case 清单

> 基于 `pine/v36` 与 `internal/strategy/backtest.go` 逐行对照，找出可能导致交易逻辑偏差的不一致点。**确认后再修改。**

---

## 一、Pine v36 逻辑摘要（基准）

| 信号 | Pine 条件 |
|------|-----------|
| 多底仓 | `can_execute` 且 `position_size==0` 且 `close > upper_band` 且 `close > ema_trend` 且 `base_filters` |
| 多加仓 | `can_execute` 且 `position_size>0` 且 `opentrades==1` 且 `close > position_avg_price + atr` |
| 多出场 | `strategy.exit("X_L","M", stop=l_stop)`，`l_stop = max(st_long, high_marker*(1-0.15))` |
| 空底仓 | `can_execute` 且 `position_size==0` 且 `close < lower_band` 且 `close < ema_trend` 且 `rsi < 45` 且 `base_filters` |
| 空加仓 | `can_execute` 且 `position_size<0` 且 `opentrades==1` 且 `close < position_avg_price - atr` |
| 空出场 | `strategy.exit("X_S","M", stop=st_short)`，无跟踪止盈 |

`base_filters` = `(adx > 20) and (adx > adx[1]) and (ta.sma(volume,50) > 0)`  
`upper_band` = `ta.highest(high, 30)[1]`  
`lower_band` = `ta.lowest(low, 30)[1]`  
`[_, _, adx] = ta.dmi(12, 12)`

---

## 二、已对齐项（无需修改）

| 项 | Pine | Go | 状态 |
|----|------|-----|------|
| Donchian | `ta.highest(high,30)[1]` | `indicator.Highest(h, 30, 1)` | ✓ 一致 |
| DMI/ADX | `ta.dmi(12,12)` | `indicator.DMI(..., 12, 12, 0)` | ✓ 一致 |
| base_filters | adx>limit, adx>adx[1], volMA>0 | 同上 | ✓ 一致 |
| 空底仓条件 | 无阴线 | checkShortAtBar 无 `close<open` | ✓ 已移除 |
| 空恐慌 | 无 | checkShortAtBar 不产生 SignalShortPanic | ✓ 已移除 |
| last_cmd_bar | 同一 bar 只执行一条 | 多→空顺序，executed 后 canExecuteShort=false | ✓ 一致 |
| high_marker 加仓重置 | `position_size>position_size[1]` 重置 | AddedLastBar 下一 bar 重置 HighSinceEntry | ✓ 一致 |
| 加仓 bar 不检查出场 | 进场 bar 无新 exit 单 | `idx != EntryBarIndex && idx != AddBarIndex` | ✓ 一致 |

---

## 三、差异 Case（待确认后修改）

### Case 1：空出场 情况 A — effectiveStop 在 prevDir≠-1 时误用

**位置**：`checkShortAtBar` L1807-1817

**Pine**：空出场 `strategy.exit(stop=st_short)`。st_short 仅在 **downtrend (dir=-1)** 时作为上轨，价格涨到上轨才触发。uptrend 时 st_short 为下轨，对空头无意义。

**Go 现状**：
```go
effectiveStop := stShort  // 默认用当前 bar
if idx > 0 && prevStShort > 0 && prevDir == -1 {
    effectiveStop = prevStShort
}
if highNow > effectiveStop { ... }
```

当 `prevDir == 1`（前一 bar 已是 uptrend）时，`effectiveStop = stShort`（当前下轨），`highNow > 下轨` 几乎恒成立，可能**误触发空出场**。

**建议**：仅当 `prevDir == -1` 时执行 `highNow > effectiveStop` 检查；`prevDir != -1` 时跳过 Case A，由 Case B (flip) 或下一 bar 处理。

**✓ 已修复**：`checkShortAtBar` 仅在 `prevDir == -1` 时执行 `highNow > effectiveStop` 检查。

---

### Case 2：空出场 fill 价 — TV 用 stop 价还是 bar 内价

**Pine**：`strategy.exit` 触发时，TV 的 fill 价通常是 **stop 价** 或 bar 内触及价。

**Go 现状**：
- Case A：`fillPrice = effectiveStop`
- Case C：`exitPrice = klines[idx].Open`

Case C 使用「下一 bar open」作为 fill。TV 可能使用 **触及 stop 时的价格**（即 stop 价），与下一 bar open 可能有 1 bar 或价差差异。

**影响**：出场价细微差异，影响 PnL 计算，对实盘执行影响较小（市价平仓）。

**建议**：保持现状，或 Case C 改为 `exitPrice = prevPrevST`（即 stop 价），需对照 TV 逐笔确认。

**✓ 已修复**：Case C 的 `exitPrice` 改为 `prevPrevST`（stop 价），与 TV 语义更一致。

---

### Case 3：多出场 — prevLStop 与 trailStop 的 bar 对齐

**位置**：`check1HLongAtBar` L1694-1722

**Pine**：`strategy.exit` 在 bar N close 下单，stop=l_stop(N)。bar N+1 内 low 触及即成交。

**Go 现状**：用 `prevLStop`（idx-1 的 l_stop）作为 trigger，本 bar low 触及即成交于 `prevLStop` 或 `trailStop`。逻辑基本一致。

**潜在点**：`idx != pos.AddBarIndex` — 加仓 bar 不检查出场。Pine 加仓 bar 上 `high_marker` 会重置，`l_stop` 可能变化。Go 在加仓 bar 直接跳过出场检查，与 Pine 一致。

**结论**：无明显偏差，可保持现状。

---

### Case 4：DebugShortConditions 仍含阴线 — 仅调试输出，不影响交易

**位置**：`DebugShortConditions` L1931

```go
shortMainOK := closeNow < lowerBand && closeNow < emaTrend && rsi < 45 && closeNow < openNow && baseFilters
```

**说明**：`closeNow < openNow`（阴线）仍在 DebugCond 中。**主交易逻辑** `checkShortAtBar` 已移除阴线，此处仅影响调试输出，不参与信号生成。

**建议**：为与 Pine 完全一致，可移除 `closeNow < openNow`，使 ShortMainOK 与 Pine 一致，便于调试对比。

---

### Case 5：canExecuteShort 与 lastCmdBar 的更新时序

**Pine**：`last_cmd_bar := bar_index` 在任一 order 执行后更新，该 bar 后续条件检查 `can_execute` 为 false。

**Go 现状**：`canExecuteShort := canExecute && !executed`。当 long 执行后 `executed=true`，`canExecuteShort=false`，short 不再执行。但 `lastCmdBar` 在 long 执行时已设为 `i`，下一 bar 的 `canExecute` 为 `i > lastCmdBar`，即 true。逻辑正确。

**结论**：无偏差。

---

### Case 6：空头开仓前检查 HasLong — Pine 是否隐含

**Pine**：多空互斥通过 `strategy.position_size`。开空时若有多仓，会先平多（由 `strategy.order("M", strategy.long, ...)` 的互斥逻辑处理）。

**Go 现状**：`checkShortAtBar` 在 `shortOK` 成立后、发空底仓前有：
```go
if store.HasLong(symbol) {
    return signals  // 有多仓时直接 return，不发空底仓
}
```

Pine 中，若 `position_size > 0`，空底仓条件 `position_size == 0` 不满足，不会开空。但 Pine 在开多后同一 bar 会先平空（若之前有空仓）。Go 这里是「有多仓则不开空」，与 Pine 的互斥一致，但顺序不同：Pine 可能在同一 bar 先平空再开多，Go 则是「有多就不开空」。若多空不能同时持仓，效果等价。

**结论**：逻辑等价，无需修改。

---

## 四、汇总表

| Case | 类型 | 影响 | 建议 |
|------|------|------|------|
| **1** | 空出场 effectiveStop | prevDir≠-1 时可能误平空 | ✓ 已修复：仅 prevDir==-1 时检查 highNow>effectiveStop |
| **2** | 空出场 fill 价 | PnL 与 TV 可能有小幅差异 | ✓ 已修复：Case C 用 prevPrevST（stop 价）替代 open |
| **3** | 多出场 | 无明显差异 | 保持 |
| **4** | DebugShortConditions 阴线 | 仅调试 | 可选：移除阴线以便与 Pine 对齐 |
| **5** | lastCmdBar | 无偏差 | 保持 |
| **6** | 空头 HasLong 检查 | 逻辑等价 | 保持 |

---

## 五、建议优先处理

**Case 1** 与 **Case 2** 已修复。其余 Case 无实质性偏差或为可选优化。
