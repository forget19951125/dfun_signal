package trading

import (
	"log"
	"math"

	"github.com/dfun_signal/internal/binance"
	"github.com/dfun_signal/internal/strategy"
)

// Executor 交易执行器
type Executor struct {
	MainNotional float64 // 底仓名义 500
	AddNotional  float64 // 加仓名义 300
}

// NewExecutor 创建执行器
func NewExecutor(mainNotional, addNotional float64) *Executor {
	if mainNotional <= 0 {
		mainNotional = 500
	}
	if addNotional <= 0 {
		addNotional = 300
	}
	return &Executor{MainNotional: mainNotional, AddNotional: addNotional}
}

// Execute 执行信号，返回是否执行成功
func (e *Executor) Execute(client *binance.TradingClient, s *strategy.Signal, store *ExecutedStore, accountID string) bool {
	key := Key(s.Symbol, string(s.Type), s.Time.UnixMilli())
	if store.Has(accountID, key) {
		return false
	}

	var err error
	switch s.Type {
	case strategy.SignalLongMain:
		if s.RoundProfit == nil || !*s.RoundProfit {
			return false
		}
		err = e.openLong(client, s)
	case strategy.SignalShortMain:
		if s.RoundProfit == nil || !*s.RoundProfit {
			return false
		}
		err = e.openShort(client, s)
	case strategy.SignalLongAdd:
		if s.RoundProfit == nil || !*s.RoundProfit {
			return false
		}
		err = e.addLong(client, s)
	case strategy.SignalShortAdd:
		if s.RoundProfit == nil || !*s.RoundProfit {
			return false
		}
		err = e.addShort(client, s)
	case strategy.SignalLongExit:
		err = client.CloseLongPosition(s.Symbol)
	case strategy.SignalShortExit:
		err = client.CloseShortPosition(s.Symbol)
	case strategy.SignalShortPanic:
		err = e.closeShort50(client, s)
	default:
		return false
	}

	if err != nil {
		log.Printf("[交易] %s %s 执行失败: %v", s.Symbol, s.Type, err)
		return false
	}
	store.Add(accountID, key)
	log.Printf("[交易] ✓ %s %s 执行成功", s.Symbol, s.Type)
	return true
}

func (e *Executor) openLong(c *binance.TradingClient, s *strategy.Signal) error {
	bracket, err := c.GetLeverageBracket(s.Symbol)
	if err == nil && bracket.MaxLeverage > 0 {
		_ = c.SetLeverage(s.Symbol, bracket.MaxLeverage)
	}
	price := s.Price
	if price <= 0 {
		price, _ = c.GetPrice(s.Symbol)
	}
	if price <= 0 {
		return nil
	}
	qty := e.MainNotional / price
	return c.PlaceOrder(s.Symbol, "BUY", qty)
}

func (e *Executor) openShort(c *binance.TradingClient, s *strategy.Signal) error {
	bracket, err := c.GetLeverageBracket(s.Symbol)
	if err == nil && bracket.MaxLeverage > 0 {
		_ = c.SetLeverage(s.Symbol, bracket.MaxLeverage)
	}
	price := s.Price
	if price <= 0 {
		price, _ = c.GetPrice(s.Symbol)
	}
	if price <= 0 {
		return nil
	}
	qty := e.MainNotional / price
	return c.PlaceOrder(s.Symbol, "SELL", qty)
}

func (e *Executor) addLong(c *binance.TradingClient, s *strategy.Signal) error {
	price := s.Price
	if price <= 0 {
		price, _ = c.GetPrice(s.Symbol)
	}
	if price <= 0 {
		return nil
	}
	qty := e.AddNotional / price
	return c.PlaceOrder(s.Symbol, "BUY", qty)
}

func (e *Executor) addShort(c *binance.TradingClient, s *strategy.Signal) error {
	price := s.Price
	if price <= 0 {
		price, _ = c.GetPrice(s.Symbol)
	}
	if price <= 0 {
		return nil
	}
	qty := e.AddNotional / price
	return c.PlaceOrder(s.Symbol, "SELL", qty)
}

func (e *Executor) closeShort50(c *binance.TradingClient, s *strategy.Signal) error {
	pos, err := c.GetShortPosition(s.Symbol)
	if err != nil || pos == nil || math.Abs(pos.Size) < 0.0001 {
		return nil
	}
	closeQty := math.Abs(pos.Size) * 0.5
	return c.ClosePosition(s.Symbol, "BUY", closeQty)
}
