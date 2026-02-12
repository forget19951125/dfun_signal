package binance

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// TradingClient 币安合约交易客户端（需 API Key 签名）
type TradingClient struct {
	baseURL   string
	apiKey    string
	apiSecret string
	client    *http.Client
}

// NewTradingClient 创建交易客户端
func NewTradingClient(baseURL, apiKey, apiSecret, proxyURL string) *TradingClient {
	transport := &http.Transport{}
	if proxyURL != "" {
		if u, err := url.Parse(proxyURL); err == nil {
			transport.Proxy = http.ProxyURL(u)
		}
	}
	return &TradingClient{
		baseURL:   baseURL,
		apiKey:    apiKey,
		apiSecret: apiSecret,
		client: &http.Client{
			Timeout:   30 * time.Second,
			Transport: transport,
		},
	}
}

func (c *TradingClient) signature(query string) string {
	h := hmac.New(sha256.New, []byte(c.apiSecret))
	h.Write([]byte(query))
	return hex.EncodeToString(h.Sum(nil))
}

func (c *TradingClient) getRaw(endpoint string, params url.Values, signed bool) ([]byte, error) {
	if signed {
		params.Set("timestamp", strconv.FormatInt(time.Now().UnixMilli(), 10))
		params.Set("recvWindow", "5000")
		queryString := params.Encode()
		params.Set("signature", c.signature(queryString))
	}
	queryString := params.Encode()
	reqURL := c.baseURL + endpoint
	if queryString != "" {
		reqURL += "?" + queryString
	}
	req, err := http.NewRequest("GET", reqURL, nil)
	if err != nil {
		return nil, err
	}
	if signed {
		req.Header.Set("X-MBX-APIKEY", c.apiKey)
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API %d: %s", resp.StatusCode, string(body))
	}
	return body, nil
}

func (c *TradingClient) postRaw(endpoint string, params url.Values) ([]byte, error) {
	params.Set("timestamp", strconv.FormatInt(time.Now().UnixMilli(), 10))
	params.Set("recvWindow", "5000")
	queryString := params.Encode()
	params.Set("signature", c.signature(queryString))
	req, err := http.NewRequest("POST", c.baseURL+endpoint, strings.NewReader(params.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("X-MBX-APIKEY", c.apiKey)
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("API %d: %s", resp.StatusCode, string(body))
	}
	return body, nil
}

// GetPrice 获取标记价格
func (c *TradingClient) GetPrice(symbol string) (float64, error) {
	params := url.Values{}
	params.Set("symbol", symbol)
	body, err := c.getRaw("/fapi/v1/premiumIndex", params, false)
	if err != nil {
		return 0, err
	}
	var r struct {
		MarkPrice string `json:"markPrice"`
	}
	if err := json.Unmarshal(body, &r); err != nil {
		return 0, err
	}
	return strconv.ParseFloat(r.MarkPrice, 64)
}

// LeverageBracket 杠杆档位
type LeverageBracket struct {
	Symbol       string
	MaxLeverage  int
}

// GetLeverageBracket 获取杠杆档位，返回最大杠杆
func (c *TradingClient) GetLeverageBracket(symbol string) (*LeverageBracket, error) {
	params := url.Values{}
	params.Set("symbol", symbol)
	body, err := c.getRaw("/fapi/v1/leverageBracket", params, true)
	if err != nil {
		return nil, err
	}
	var list []struct {
		Symbol   string `json:"symbol"`
		Brackets []struct {
			InitialLeverage int `json:"initialLeverage"`
		} `json:"brackets"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, err
	}
	for _, item := range list {
		if item.Symbol == symbol && len(item.Brackets) > 0 {
			maxLev := 0
			for _, b := range item.Brackets {
				if b.InitialLeverage > maxLev {
					maxLev = b.InitialLeverage
				}
			}
			return &LeverageBracket{Symbol: symbol, MaxLeverage: maxLev}, nil
		}
	}
	return nil, fmt.Errorf("未找到 %s 杠杆档位", symbol)
}

// SetLeverage 设置杠杆
func (c *TradingClient) SetLeverage(symbol string, leverage int) error {
	params := url.Values{}
	params.Set("symbol", symbol)
	params.Set("leverage", strconv.Itoa(leverage))
	_, err := c.postRaw("/fapi/v1/leverage", params)
	return err
}

// GetSymbolPrecision 获取数量步长
func (c *TradingClient) GetSymbolPrecision(symbol string) (stepSize float64, precision int, err error) {
	body, err := c.getRaw("/fapi/v1/exchangeInfo", url.Values{}, false)
	if err != nil {
		return 0, 8, err
	}
	var info struct {
		Symbols []struct {
			Symbol  string `json:"symbol"`
			Filters []struct {
				FilterType string `json:"filterType"`
				StepSize   string `json:"stepSize"`
			} `json:"filters"`
		} `json:"symbols"`
	}
	if err := json.Unmarshal(body, &info); err != nil {
		return 0, 8, err
	}
	for _, s := range info.Symbols {
		if s.Symbol == symbol {
			for _, f := range s.Filters {
				if f.FilterType == "LOT_SIZE" && f.StepSize != "" {
					stepSize, _ = strconv.ParseFloat(f.StepSize, 64)
					precision = 8
					if stepSize > 0 && stepSize < 1 {
						prec := len(strings.TrimRight(strings.Split(f.StepSize, ".")[1], "0"))
						if prec > 0 {
							precision = prec
						}
					}
					return stepSize, precision, nil
				}
			}
			break
		}
	}
	return 0, 8, nil
}

func adjustQuantityPrecision(q, step float64) float64 {
	if step <= 0 {
		return q
	}
	return math.Floor(q/step) * step
}

// PlaceOrder 市价下单
func (c *TradingClient) PlaceOrder(symbol, side string, quantity float64) error {
	stepSize, prec, err := c.GetSymbolPrecision(symbol)
	if err == nil && stepSize > 0 {
		quantity = adjustQuantityPrecision(quantity, stepSize)
	}
	if quantity <= 0 {
		return fmt.Errorf("数量无效 %.8f", quantity)
	}
	qtyStr := strconv.FormatFloat(quantity, 'f', prec, 64)
	qtyStr = strings.TrimRight(strings.TrimRight(qtyStr, "0"), ".")

	positionMode := true // 默认双向
	params := url.Values{}
	params.Set("symbol", symbol)
	params.Set("side", side)
	params.Set("type", "MARKET")
	params.Set("quantity", qtyStr)
	if positionMode {
		if side == "BUY" {
			params.Set("positionSide", "LONG")
		} else {
			params.Set("positionSide", "SHORT")
		}
	}
	_, err = c.postRaw("/fapi/v1/order", params)
	return err
}

// TradingPosition 持仓
type TradingPosition struct {
	Symbol       string
	Size         float64
	PositionSide string
}

// PositionRisk 持仓详情（含开仓均价、更新时间，用于同步）
type PositionRisk struct {
	Symbol       string
	Size         float64
	PositionSide string
	EntryPrice   float64
	UpdateTime   int64
}

// GetPositions 获取所有持仓
func (c *TradingClient) GetPositions() ([]*TradingPosition, error) {
	list, err := c.getPositionRiskList()
	if err != nil {
		return nil, err
	}
	var out []*TradingPosition
	for _, p := range list {
		if math.Abs(p.Size) > 0.0001 {
			out = append(out, &TradingPosition{Symbol: p.Symbol, Size: p.Size, PositionSide: p.PositionSide})
		}
	}
	return out, nil
}

// GetPositionRisk 获取持仓详情（含 entryPrice、updateTime）
func (c *TradingClient) GetPositionRisk() ([]*PositionRisk, error) {
	return c.getPositionRiskList()
}

func (c *TradingClient) getPositionRiskList() ([]*PositionRisk, error) {
	body, err := c.getRaw("/fapi/v2/positionRisk", url.Values{}, true)
	if err != nil {
		return nil, err
	}
	var list []struct {
		Symbol       string `json:"symbol"`
		PositionAmt  string `json:"positionAmt"`
		PositionSide string `json:"positionSide"`
		EntryPrice   string `json:"entryPrice"`
		UpdateTime   int64  `json:"updateTime"`
	}
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, err
	}
	var out []*PositionRisk
	for _, p := range list {
		size, _ := strconv.ParseFloat(p.PositionAmt, 64)
		entryPrice, _ := strconv.ParseFloat(p.EntryPrice, 64)
		out = append(out, &PositionRisk{
			Symbol:       p.Symbol,
			Size:         size,
			PositionSide: p.PositionSide,
			EntryPrice:   entryPrice,
			UpdateTime:   p.UpdateTime,
		})
	}
	return out, nil
}

// GetShortPosition 获取指定 symbol 的空仓
func (c *TradingClient) GetShortPosition(symbol string) (*TradingPosition, error) {
	positions, err := c.GetPositions()
	if err != nil {
		return nil, err
	}
	for _, p := range positions {
		if p.Symbol == symbol && (p.PositionSide == "SHORT" || (p.PositionSide == "" && p.Size < 0)) {
			return p, nil
		}
	}
	return nil, nil
}

// GetLongPosition 获取指定 symbol 的多仓
func (c *TradingClient) GetLongPosition(symbol string) (*TradingPosition, error) {
	positions, err := c.GetPositions()
	if err != nil {
		return nil, err
	}
	for _, p := range positions {
		if p.Symbol == symbol && (p.PositionSide == "LONG" || (p.PositionSide == "" && p.Size > 0)) {
			return p, nil
		}
	}
	return nil, nil
}

// ClosePosition 平仓（reduceOnly）
func (c *TradingClient) ClosePosition(symbol, side string, quantity float64) error {
	stepSize, prec, _ := c.GetSymbolPrecision(symbol)
	if stepSize > 0 {
		quantity = adjustQuantityPrecision(quantity, stepSize)
	}
	if quantity <= 0 {
		return nil
	}
	qtyStr := strconv.FormatFloat(quantity, 'f', prec, 64)
	qtyStr = strings.TrimRight(strings.TrimRight(qtyStr, "0"), ".")

	positions, err := c.GetPositions()
	if err != nil {
		return err
	}
	var posSide string
	for _, p := range positions {
		if p.Symbol == symbol && math.Abs(p.Size) > 0.0001 {
			if p.PositionSide == "LONG" || p.Size > 0 {
				posSide = "LONG"
			} else {
				posSide = "SHORT"
			}
			break
		}
	}
	if posSide == "" {
		return nil // 无持仓
	}
	params := url.Values{}
	params.Set("symbol", symbol)
	params.Set("side", side)
	params.Set("type", "MARKET")
	params.Set("quantity", qtyStr)
	params.Set("positionSide", posSide)
	params.Set("reduceOnly", "true")
	_, err = c.postRaw("/fapi/v1/order", params)
	return err
}

// CloseLongPosition 全平多仓
func (c *TradingClient) CloseLongPosition(symbol string) error {
	pos, err := c.GetLongPosition(symbol)
	if err != nil || pos == nil || math.Abs(pos.Size) < 0.0001 {
		return nil
	}
	return c.ClosePosition(symbol, "SELL", math.Abs(pos.Size))
}

// CloseShortPosition 全平空仓
func (c *TradingClient) CloseShortPosition(symbol string) error {
	pos, err := c.GetShortPosition(symbol)
	if err != nil || pos == nil || math.Abs(pos.Size) < 0.0001 {
		return nil
	}
	return c.ClosePosition(symbol, "BUY", math.Abs(pos.Size))
}
