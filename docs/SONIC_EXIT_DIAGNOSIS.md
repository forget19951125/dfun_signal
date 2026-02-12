# SONIC 出场信号排查报告

## 问题概述

| 信号 | 程序输出 | TV 实际 | 偏差 |
|------|----------|---------|------|
| 多出场 | 01-29 02:00 | 01-25 19:00 | 晚 4 天 |
| 空出场 | 02-10 05:00 | 02-06 13:00 | 晚 4 天 |

---

## 一、多单出场 (01-25 19:00 vs 01-29 02:00)

### 诊断数据 (01-25 14:00~20:00)

| 时间 | L | stCur | stPrev | trail | trailCur | trailPrev |
|------|---|-------|--------|-------|----------|-----------|
| 14:00 | 0.0686 | 0.0697 | 0.0640 | 0.0638 | 0.0604 | 0.0640 |
| 15:00 | 0.0682 | 0.0693 | 0.0640 | 0.0640 | 0.0614 | 0.0640 |
| 16:00 | 0.0658 | 0.0681 | 0.0637 | 0.0640 | 0.0614 | 0.0637 |
| 17:00 | 0.0675 | 0.0682 | 0.0616 | 0.0637 | 0.0614 | 0.0616 |
| 18:00 | 0.0654 | 0.0660 | 0.0616 | 0.0616 | 0.0614 | 0.0616 |
| **19:00** | **0.0636** | **0.0641** | 0.0600 | 0.0616 | 0.0614 | 0.0614 |
| 20:00 | 0.0633 | 0.0637 | 0.0580 | 0.0600 | 0.0614 | 0.0614 |

### 根因

**Pine 逻辑：** `stop = math.max(st_long, high_since_entry * (1 - long_trail_percent))`  
即：`stop = max(本 bar 的 st_long, trail)`

**当前实现：** 使用 **前 bar 的 st_long**（idx-1），理由是「本 bar st_long 依赖本 bar close 尚未可知」。  
但在**历史回测**中，处理到某 bar 时 OHLC 已全部确定，本 bar 的 st_long 可计算。

**19:00 关键数据：**
- 本 bar st_long (stCur) = 0.0641
- 前 bar st_long (stPrev) = 0.0600
- L = 0.0636
- trail ≈ 0.0614

- 使用 **本 bar st_long**：stop = 0.0641，L(0.0636) < 0.0641 → **应出场** ✓  
- 使用 **前 bar st_long**：0.0600 < trail，被忽略，stop = 0.0614，L(0.0636) > 0.0614 → **不出场** ✗  

因此，多单出场应改为使用**本 bar 的 st_long**。

---

## 二、空单出场 (02-06 13:00 vs 02-10 05:00)

### 诊断数据 (02-05 11:00 ~ 02-06 14:00)

所有 bar 的 SuperTrend 方向均为 **dir=1 (uptrend)**，例如：
- 02-06 13:00: H=0.0399, ST=0.0372, **dir=1**, prevDir=1  
- 因此 exitA (dir=-1 && H>ST) 和 exitB (prevDir=-1 → flip) 均不成立。

### 根因分析

1. **Pine 空出场条件：** `strategy.exit("Exit_Short", stop=st_short)`  
   - 空单止损在 st_short 之上，价格向上触及 st_short 时出场  
   - 空出场需在 **downtrend (dir=-1)** 时，st_short 为上轨，价格向上突破触发

2. **当前情况：**  
   我们的 SuperTrend 在 02-05~02-06 一直为 dir=1 (uptrend)，而 TV 很可能在 02-06 13:00 附近为 dir=-1，因此 TV 在该 bar 触发出场。

3. **可能原因：**
   - SuperTrend 计算公式与 Pine `ta.supertrend` 不一致  
   - ATR/RMA 计算差异  
   - K 线数据与 TV 不同（如时区、数据源）  
   - Pine 中 `ta.supertrend(factor, length)` 的 length 默认 10，需确认 ATR 周期一致

### 后续建议

1. 在 TV 上导出 02-05 11:00~02-06 14:00 的 SuperTrend 数值和方向，与本地计算逐 bar 对比  
2. 若数值接近而方向不同，重点检查 flip 逻辑；若数值差异大，则检查 ATR / RMA 实现

---

## 三、建议修改项

### 1. 多单出场：使用本 bar 的 st_long（高优先级）

```go
// 修改前
stLongForExit = stAtBar(highs, lows, closes, idx-1, STFactorLong)

// 修改后（回测时本 bar 已完整，可安全使用）
stLongForExit = stAtBar(highs, lows, closes, idx, STFactorLong)
```

### 2. 空单出场：需核对 SuperTrend 与 TV 后再决定

- 优先做：多单 st_long 修改，验证 01-25 19:00 是否对齐  
- 空单：需 TV 侧 SuperTrend 数据支撑，再调整公式或参数
