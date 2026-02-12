package indicator

import "math"

// ========== 基础：ta.highest, ta.lowest ==========
// Pine: ta.lowest(source, length) 含当前 bar。ta.lowest(low,30)[1] = 前一 bar 的 lowest
// 即 min(low[i-30]..low[i-1])，共 30 根（含 bar i-1）
func Highest(highs []float64, period int, shift int) float64 {
	if len(highs) < period+shift {
		return 0
	}
	start := len(highs) - period - shift
	end := len(highs) - shift
	if start < 0 {
		start = 0
	}
	max := highs[start]
	for i := start + 1; i < end && i < len(highs); i++ {
		if highs[i] > max {
			max = highs[i]
		}
	}
	return max
}

func Lowest(lows []float64, period int, shift int) float64 {
	if len(lows) < period+shift {
		return 0
	}
	// shift=1: 取前一 bar 的 lowest，区间 low[i-30]..low[i-1]
	start := len(lows) - period - shift
	end := len(lows) - shift
	if start < 0 {
		start = 0
	}
	min := lows[start]
	for i := start + 1; i < end && i < len(lows); i++ {
		if lows[i] < min {
			min = lows[i]
		}
	}
	return min
}

// LowestExcludeCurrentBar 尝试：length 不含当前 bar 的语义
// ta.lowest(low,30) at bar j = min of low[j-30]..low[j-1]，不含 bar j
// [1] 时取 bar i-1 的值 = min of low[i-31]..low[i-2]
func LowestExcludeCurrentBar(lows []float64, period int, shift int) float64 {
	n := len(lows)
	if n < period+shift+1 {
		return 0
	}
	// 当前 bar n-1，[1] 取 bar n-2，其 lowest(不含自己)= bars (n-2)-30 .. (n-2)-1 = n-32..n-3
	start := n - period - shift - 1
	end := n - shift - 1
	if start < 0 || end <= start || end > n {
		return Lowest(lows, period, shift)
	}
	min := lows[start]
	for i := start + 1; i < end && i < n; i++ {
		if lows[i] < min {
			min = lows[i]
		}
	}
	return min
}

// ========== ta.sma ==========
func SMA(src []float64, period int, shift int) float64 {
	if len(src) < period+shift {
		return 0
	}
	sum := 0.0
	start := len(src) - period - shift
	for i := 0; i < period && start+i < len(src); i++ {
		sum += src[start+i]
	}
	return sum / float64(period)
}

// ========== ta.ema - alpha=2/(len+1)，首值=src[0]，递推 ema=alpha*src+(1-alpha)*prev ==========
func EMA(src []float64, period int, shift int) float64 {
	n := len(src)
	if n < period+shift+1 {
		return 0
	}
	alpha := 2.0 / float64(period+1)
	ema := src[0]
	for i := 1; i <= n-1-shift; i++ {
		ema = alpha*src[i] + (1-alpha)*ema
	}
	return ema
}

// ========== ta.rma - Wilder 平滑：首值=SMA(前period个)，后续 rma=(prev*(len-1)+src)/len ==========
func RMA(src []float64, period int, shift int) float64 {
	n := len(src)
	if n < period+shift {
		return 0
	}
	idx := n - 1 - shift
	if idx < period {
		return 0
	}
	sum := 0.0
	for i := 0; i < period; i++ {
		sum += src[i]
	}
	rma := sum / float64(period)
	for i := period; i <= idx; i++ {
		rma = (rma*float64(period-1) + src[i]) / float64(period)
	}
	return rma
}

// ========== ta.atr - 使用 ta.rma(TR)，非 SMA ==========
func ATR(highs, lows, closes []float64, period int, shift int) float64 {
	n := len(closes)
	if n < period+shift+1 {
		return 0
	}
	trs := make([]float64, n)
	trs[0] = highs[0] - lows[0]
	for i := 1; i < n; i++ {
		tr := math.Max(highs[i]-lows[i],
			math.Max(math.Abs(highs[i]-closes[i-1]), math.Abs(lows[i]-closes[i-1])))
		trs[i] = tr
	}
	return RMA(trs, period, shift)
}

// ========== ta.rsi - rs = ta.rma(u,len)/ta.rma(d,len), RSI = 100-100/(1+rs) ==========
// Pine: gain/loss 从 close[1]-close[0] 开始，即 u[1]；u[0] 不参与，需用 u[1:] 做 RMA
func RSI(closes []float64, period int, shift int) float64 {
	n := len(closes)
	if n < period+shift+2 {
		return 50
	}
	// gain/loss 从 bar 1 开始，共 n-1 个有效值
	u := make([]float64, n-1)
	d := make([]float64, n-1)
	for i := 1; i < n; i++ {
		chg := closes[i] - closes[i-1]
		if chg > 0 {
			u[i-1] = chg
			d[i-1] = 0
		} else {
			u[i-1] = 0
			d[i-1] = -chg
		}
	}
	rmaU := RMA(u, period, shift)
	rmaD := RMA(d, period, shift)
	if rmaD == 0 {
		return 100
	}
	rs := rmaU / rmaD
	return 100 - 100/(1+rs)
}

// ========== ta.dmi - TR/+DM/-DM 用 RMA 平滑，ADX 用 RMA(DX)；Pine 与 Wilder 一致 ==========
// TR[0]=high-low；+DM[0]=-DM[0]=0；RMA 首值=SMA(前 diPeriod 个)
func DMI(highs, lows, closes []float64, adxPeriod, diPeriod int, shift int) (plusDI, minusDI, adx float64) {
	n := len(closes)
	if n < adxPeriod+diPeriod+shift+2 {
		return 0, 0, 0
	}
	trs := make([]float64, n)
	plusDMs := make([]float64, n)
	minusDMs := make([]float64, n)
	trs[0] = highs[0] - lows[0]
	for i := 1; i < n; i++ {
		trs[i] = math.Max(highs[i]-lows[i],
			math.Max(math.Abs(highs[i]-closes[i-1]), math.Abs(lows[i]-closes[i-1])))
		upMove := highs[i] - highs[i-1]
		downMove := lows[i-1] - lows[i]
		if upMove > downMove && upMove > 0 {
			plusDMs[i] = upMove
		}
		if downMove > upMove && downMove > 0 {
			minusDMs[i] = downMove
		}
	}
	idx := n - 1 - shift
	if idx < diPeriod {
		return 0, 0, 0
	}
	// 首值 SMA(trs[0..diPeriod-1])，与 Pine ta.rma 一致
	smTR := 0.0
	smP := 0.0
	smM := 0.0
	for i := 0; i < diPeriod; i++ {
		smTR += trs[i]
		smP += plusDMs[i]
		smM += minusDMs[i]
	}
	// 收集 DX 供 ADX 用；首根有效 DI 在 bar diPeriod-1，DX = 100*|+DI--DI|/(+DI+-DI)
	dxVals := make([]float64, 0, idx+1)
	if smTR > 0 && smP+smM > 0 {
		dxVals = append(dxVals, 100*math.Abs(smP-smM)/(smP+smM))
	}
	for i := diPeriod; i <= idx; i++ {
		smTR = (smTR*float64(diPeriod-1) + trs[i]) / float64(diPeriod)
		smP = (smP*float64(diPeriod-1) + plusDMs[i]) / float64(diPeriod)
		smM = (smM*float64(diPeriod-1) + minusDMs[i]) / float64(diPeriod)
		p, m := 0.0, 0.0
		if smTR > 0 {
			p = 100 * smP / smTR
			m = 100 * smM / smTR
		}
		if p+m > 0 {
			dxVals = append(dxVals, 100*math.Abs(p-m)/(p+m))
		}
	}
	if smTR > 0 {
		plusDI = 100 * smP / smTR
		minusDI = 100 * smM / smTR
	}
	adx = 0
	if len(dxVals) >= adxPeriod {
		sum := 0.0
		for i := 0; i < adxPeriod; i++ {
			sum += dxVals[i]
		}
		adx = sum / float64(adxPeriod)
		for i := adxPeriod; i < len(dxVals); i++ {
			adx = (adx*float64(adxPeriod-1) + dxVals[i]) / float64(adxPeriod)
		}
	}
	return plusDI, minusDI, adx
}

// ========== ta.supertrend - 与 Pine ta.supertrend 一致 ==========
// finalBand 条件需用 prev 的 finalBand：finalLower[1]/finalUpper[1]，非 basicBand
func SuperTrend(highs, lows, closes []float64, factor float64, atrPeriod int, shift int) (st float64, dir int) {
	n := len(closes)
	if n < atrPeriod+shift+2 {
		return 0, 0
	}
	idx := n - 1 - shift
	if idx < atrPeriod+1 {
		return 0, 0
	}
	trs := make([]float64, n)
	trs[0] = highs[0] - lows[0]
	for i := 1; i < n; i++ {
		trs[i] = math.Max(highs[i]-lows[i],
			math.Max(math.Abs(highs[i]-closes[i-1]), math.Abs(lows[i]-closes[i-1])))
	}
	dir = -1
	st = 0
	var prevFinalLower, prevFinalUpper float64
	// 首个有效 bar 的 prev 用前一 bar 的 basic 初始化
	if atrPeriod >= 1 {
		prevHl2 := (highs[atrPeriod] + lows[atrPeriod]) / 2
		prevAtr := rmaSlice(trs, atrPeriod, atrPeriod)
		prevFinalLower = prevHl2 - factor*prevAtr
		prevFinalUpper = prevHl2 + factor*prevAtr
	}
	for i := atrPeriod + 1; i <= idx; i++ {
		atrVal := rmaSlice(trs, atrPeriod, i)
		hl2 := (highs[i] + lows[i]) / 2
		basicUpper := hl2 + factor*atrVal
		basicLower := hl2 - factor*atrVal
		closeNow := closes[i]
		prevClose := closes[i-1]
		var finalLower, finalUpper float64
		// Pine: finalLower = basicLower when (basicLower > prevFinalLower) or (prevClose < prevFinalLower)
		if basicLower > prevFinalLower || prevClose < prevFinalLower {
			finalLower = basicLower
		} else {
			finalLower = prevFinalLower
		}
		// Pine: finalUpper = basicUpper when (basicUpper < prevFinalUpper) or (prevClose > prevFinalUpper)
		if basicUpper < prevFinalUpper || prevClose > prevFinalUpper {
			finalUpper = basicUpper
		} else {
			finalUpper = prevFinalUpper
		}
		// TV: flip 用当前 close
		if dir == -1 {
			if closeNow > finalUpper {
				st = finalLower
				dir = 1
			} else {
				st = finalUpper
				dir = -1
			}
		} else {
			if closeNow < finalLower {
				st = finalUpper
				dir = -1
			} else {
				st = finalLower
				dir = 1
			}
		}
		prevFinalLower = finalLower
		prevFinalUpper = finalUpper
	}
	return st, dir
}

func rmaSlice(src []float64, period int, endIdx int) float64 {
	if endIdx < period {
		return 0
	}
	sum := 0.0
	for i := 0; i < period; i++ {
		sum += src[i]
	}
	rma := sum / float64(period)
	for i := period; i <= endIdx; i++ {
		rma = (rma*float64(period-1) + src[i]) / float64(period)
	}
	return rma
}
