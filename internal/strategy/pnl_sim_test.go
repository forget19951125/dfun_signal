package strategy

import (
	"testing"
)

func TestSimulatePnL_SingleLongRound(t *testing.T) {
	// 简单测试：多底仓 @10, 多出场 @12 → 盈利
	signals := []*Signal{
		{Type: SignalLongMain, Price: 10, Symbol: "TEST"},
		{Type: SignalLongExit, Price: 12, Symbol: "TEST"},
	}
	rounds := SimulatePnL(signals)
	if len(rounds) != 1 {
		t.Fatalf("expected 1 round, got %d", len(rounds))
	}
	r := rounds[0]
	if r.Direction != "long" {
		t.Errorf("direction = %s", r.Direction)
	}
	expected := (12.0 - 10.0) * (10000 / 10.0)
	if r.PnLUSDT < expected-1 || r.PnLUSDT > expected+1 {
		t.Errorf("PnL = %.2f, expected ~%.2f", r.PnLUSDT, expected)
	}
	if !r.Profit {
		t.Error("expected profit")
	}
}

func TestSimulatePnL_SingleShortRound(t *testing.T) {
	// 空底仓 @10, 空出场 @8 → 盈利
	signals := []*Signal{
		{Type: SignalShortMain, Price: 10, Symbol: "TEST"},
		{Type: SignalShortExit, Price: 8, Symbol: "TEST"},
	}
	rounds := SimulatePnL(signals)
	if len(rounds) != 1 {
		t.Fatalf("expected 1 round, got %d", len(rounds))
	}
	r := rounds[0]
	expected := (10.0 - 8.0) * (10000 / 10.0)
	if r.PnLUSDT < expected-1 || r.PnLUSDT > expected+1 {
		t.Errorf("PnL = %.2f, expected ~%.2f", r.PnLUSDT, expected)
	}
	if !r.Profit {
		t.Error("expected profit")
	}
}

func TestSimulatePnL_LongWithAdd(t *testing.T) {
	// 多底仓 @10, 多加仓 @11, 多出场 @12
	// avg = (10000+10000)/(1000+909) = 10.48, qty=1909, pnl = (12-10.48)*1909
	signals := []*Signal{
		{Type: SignalLongMain, Price: 10, Symbol: "TEST"},
		{Type: SignalLongAdd, Price: 11, Symbol: "TEST"},
		{Type: SignalLongExit, Price: 12, Symbol: "TEST"},
	}
	rounds := SimulatePnL(signals)
	if len(rounds) != 1 {
		t.Fatalf("expected 1 round, got %d", len(rounds))
	}
	r := rounds[0]
	if !r.Profit {
		t.Errorf("expected profit, PnL=%.2f", r.PnLUSDT)
	}
}
