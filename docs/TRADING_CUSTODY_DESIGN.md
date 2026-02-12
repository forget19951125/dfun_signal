# dfun_signal 交易托管系统设计方案

基于 dfun_signal 有效信号，对接币安合约 API 自动开平仓。支持多账号配置。

---

## 一、交易规则

| 信号类型 | 动作 | 名义仓位 | 执行条件 |
|---------|------|----------|----------|
| **多底仓** | 开多 | 500 USDT | **必须有效信号**（RoundProfit=true） |
| **空底仓** | 开空 | 500 USDT | **必须有效信号** |
| **多加仓** | 加多 | 300 USDT | **必须有效信号** |
| **空加仓** | 加空 | 300 USDT | **必须有效信号** |
| **多出场** | 全平多仓 | - | **有仓位就执行**，不论信号有效/无效 |
| **空出场** | 全平空仓 | - | **有仓位就执行**，不论信号有效/无效 |
| **空恐慌收割50%** | 平 50% 空仓 | - | **有仓位就执行**，不论信号有效/无效 |

- **开仓类**（多底仓、空底仓、多加仓、空加仓）：仅对有效信号执行
- **平仓类**（多出场、空出场、空恐慌）：只要有对应仓位就执行，不关心信号是否有效

---

## 二、信号去重（防重复开仓）

每次推送的信号带有 **信号时间**（`signal.Time`，对应 K 线 bar 的 OpenTime）。同一 bar 的同一信号可能在多次扫描中被重复推送（如 02 分、32 分都扫到同一根 bar），必须去重，避免同一信号重复执行。

### 2.1 去重键

```
去重键 = symbol + "|" + signal_type + "|" + signal_time_ms
例如：ASTERUSDT|多底仓|1739318400000
```

- `signal_time_ms`：`signal.Time.UnixMilli()`，精确到毫秒，同一 bar 信号时间相同

### 2.2 已执行信号持久化

- 文件：`data/executed_signals.json`
- 结构：按账号记录已执行的去重键

```json
{
  "account_1": ["ASTERUSDT|多底仓|1739318400000", "SOLUSDT|空出场|1739322000000"],
  "account_2": ["ASTERUSDT|多底仓|1739318400000"]
}
```

- 每次执行成功后，将对应去重键追加到该账号列表
- 执行前检查：若去重键已存在，则跳过，不重复开/平仓

### 2.3 执行前检查伪代码

```go
func shouldExecute(accountID, symbol, signalType string, signalTime time.Time) bool {
    key := fmt.Sprintf("%s|%s|%d", symbol, signalType, signalTime.UnixMilli())
    return !executedStore.Has(accountID, key)
}

func afterExecute(accountID, symbol, signalType string, signalTime time.Time) {
    key := fmt.Sprintf("%s|%s|%d", symbol, signalType, signalTime.UnixMilli())
    executedStore.Add(accountID, key)
}
```

### 2.4 清理策略（可选）

- 可定期清理过旧的去重键（如只保留最近 7 天）
- 或按条数上限清理（如每账号最多保留 1000 条），避免文件过大

---

## 四、持仓监控（15% 跟踪止盈）

为避免 1H 扫描间隔导致多单止盈滞后，**独立持仓监控**每 N 分钟（默认 1 分钟）检查所有托管多仓：

1. **数据源**：`data/positions.json` 按**账号**记录 symbol、entryTime、entryPrice（不同账号点位分开）
2. **启动同步**：启动时从币安 `positionRisk` 拉取已有持仓，若 store 无记录则纳入监控（用 entryPrice、updateTime）
3. **HighSinceEntry**：从开仓时刻至今的 1H K 线，取各 bar High 的最大值
4. **trailStop** = HighSinceEntry × 0.85（15% 回撤）
5. **触发**：当前标记价 < trailStop → 执行全平多仓，并从 positions 移除，并推送 TG 通知
6. **配置**：`MONITOR_INTERVAL_SEC=60`（可 60～600，默认 1 分钟）

---

## 五、杠杆逻辑

1. 每次开仓前：`GetLeverageBracket(symbol)` 获取该币种最大杠杆
2. `SetLeverage(symbol, maxLeverage)` 设置为最大杠杆
3. 名义仓位 → 数量：`qty = notionalUSDT / price`（最大杠杆下占用保证金最小）

---

## 六、多账号配置

### 5.1 配置结构

```yaml
# config/accounts.yaml 或 环境变量
accounts:
  - id: "account_1"
    name: "主账号"
    api_key: "${BINANCE_API_KEY_1}"
    api_secret: "${BINANCE_API_SECRET_1}"
    enabled: true
    # 可选：该账号只交易部分 symbol
    symbols: []  # 空=全部，非空=白名单

  - id: "account_2"
    name: "小号"
    api_key: "${BINANCE_API_KEY_2}"
    api_secret: "${BINANCE_API_SECRET_2}"
    enabled: true
    symbols: ["BTCUSDT", "ETHUSDT"]
```

### 5.2 环境变量方式（ simpler）

```bash
# 账号 1（必填）
BINANCE_API_KEY_1=xxx
BINANCE_API_SECRET_1=xxx

# 账号 2（可选）
BINANCE_API_KEY_2=xxx
BINANCE_API_SECRET_2=xxx

# 是否启用自动交易（默认 false，需显式开启）
TRADING_ENABLED=1
```

---

## 七、模块设计（参考 cyan）

### 6.1 从 cyan 借鉴的 API

| 功能 | cyan 实现 | 用途 |
|-----|-----------|------|
| 杠杆档位 | `GetLeverageBracket(symbol)` | 获取最大杠杆 |
| 设置杠杆 | `SetLeverage(symbol, leverage)` | 开仓前设为最大 |
| 市价开仓 | `PlaceOrder(symbol, side, quantity)` | 多底仓/空底仓/加仓 |
| 平仓 | `ClosePosition(symbol, side, quantity)` | 恐慌 50% |
| 获取空仓 | `GetShortPosition(symbol)` | 恐慌前先查空仓数量，计算 50% |
| 全平 | `CloseAllPositions(symbol)` | 多出场/空出场 |
| 查询持仓 | `GetPosition(symbol)` / `GetPositions()` | 计算平仓数量 |
| 价格 | `GetPrice(symbol)` | 名义仓位→数量 |

### 6.2 dfun_signal 需新增

1. **internal/binance/trading_client.go**（或扩展 client）
   - 需签名请求：复制 cyan 的 `getRaw`/`postRaw`、HMAC 签名
   - `GetLeverageBracket`、`SetLeverage`、`PlaceOrder`、`ClosePosition`、`CloseAllPositions`、`GetPositions`、`GetShortPosition`、`GetPrice`

2. **internal/trading/executor.go**
   - `ExecuteSignal(account *AccountConfig, signal *Signal)`：根据信号类型执行对应动作
   - 开仓前校验 RoundProfit；平仓前校验有仓位

3. **internal/trading/executed_store.go**
   - `ExecutedSignalsStore`：持久化已执行信号（按 account + symbol + type + time 去重）
   - `Has(accountID, key)` / `Add(accountID, key)` / `Load` / `Save`

4. **config/accounts.go**
   - 加载多账号配置

---

## 八、执行流程

```
扫描 (每整点 2 分、32 分)
  → runScan: 获取所有信号（有效+无效）
  → 对每个 enabled 账号：
       → 对每条信号：
            → 若 account.symbols 非空且 symbol 不在白名单：跳过
            → 开仓类：若 RoundProfit != true，跳过
            → 平仓类：若对应方向无仓位，跳过
            → 去重检查：已执行过 (symbol, type, time) 则跳过
            → ExecuteSignal(account, signal)
            → 执行成功后写入已执行记录
```

### ExecuteSignal 伪代码

```go
func ExecuteSignal(account *AccountConfig, signal *Signal) error {
    client := NewTradingClient(account.APIKey, account.APISecret)
    
    switch signal.Type {
    case SignalLongMain:
        setMaxLeverage(client, signal.Symbol)
        qty := 500 / signal.Price  // 名义 500U
        return client.PlaceOrder(signal.Symbol, "BUY", qty)
    case SignalShortMain:
        setMaxLeverage(client, signal.Symbol)
        qty := 500 / signal.Price
        return client.PlaceOrder(signal.Symbol, "SELL", qty)
    case SignalLongAdd:
        qty := 300 / signal.Price
        return client.PlaceOrder(signal.Symbol, "BUY", qty)
    case SignalShortAdd:
        qty := 300 / signal.Price
        return client.PlaceOrder(signal.Symbol, "SELL", qty)
    case SignalLongExit:
        return client.CloseAllPositions(signal.Symbol)  // 只平多，需按 positionSide 过滤
    case SignalShortExit:
        return client.CloseAllPositions(signal.Symbol)  // 只平空
    case SignalShortPanic:
        // 必须先生成仓位信息，才能计算平 50% 的数量
        pos, err := client.GetShortPosition(signal.Symbol)  // 专门获取空仓
        if err != nil || pos == nil || math.Abs(pos.Size) < 0.0001 {
            return nil  // 无空仓或获取失败，跳过（不重复平仓）
        }
        closeQty := math.Abs(pos.Size) * 0.5
        return client.ClosePosition(signal.Symbol, "BUY", closeQty)  // 空仓用 BUY 平
    }
}
```

**注意**：
- `CloseAllPositions` 在 cyan 中会平掉该 symbol 的多+空。若多空分开，需实现 `CloseLongPosition(symbol)`、`CloseShortPosition(symbol)`。
- **空恐慌平 50%**：必须先调用 `GetShortPosition(symbol)` 或从 `GetPositions()` 中筛出 SHORT，拿到当前空仓数量后再算 `closeQty = |size| * 0.5`。币安 `/fapi/v2/positionRisk` 可实时返回持仓，能保证执行前拿到准确仓位。

---

## 九、安全与风控

1. **默认关闭交易**：`TRADING_ENABLED=0` 时仅推送，不执行
2. **API 权限**：只需「读取」+「期货交易」，不要提现
3. **测试网**：可配置 `BINANCE_TESTNET=1` 使用 testnet
4. **限频**：多账号串行执行，避免触发 API 限频
5. **日志**：每次执行记录 account_id、signal、下单结果

---

## 九、配置项汇总

| 变量 | 说明 | 默认 |
|-----|------|------|
| `TRADING_ENABLED` | 是否启用自动交易 | 0 |
| `BINANCE_TESTNET` | 是否使用测试网 | 0 |
| `BINANCE_API_KEY_1` | 账号1 API Key | - |
| `BINANCE_API_SECRET_1` | 账号1 Secret | - |
| `BINANCE_API_KEY_2` | 账号2（可选） | - |
| `BINANCE_API_SECRET_2` | 账号2（可选） | - |
| `MAIN_NOTIONAL_USDT` | 底仓名义 | 500 |
| `ADD_NOTIONAL_USDT` | 加仓名义 | 300 |

---

## 十、实现顺序建议

1. **Phase 1**：扩展 dfun_signal 的 binance client，增加签名请求 + 交易 API（参考 cyan）
2. **Phase 2**：单账号执行器，仅在 `TRADING_ENABLED=1` 时执行
3. **Phase 3**：多账号配置与执行
4. **Phase 4**：测试网联调、实盘小仓位验证
