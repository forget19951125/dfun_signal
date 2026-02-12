package binance

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"time"
)

type Client struct {
	baseURL string
	client  *http.Client
}

func NewClient(baseURL, proxyURL string) *Client {
	transport := &http.Transport{}
	if proxyURL != "" {
		if u, err := url.Parse(proxyURL); err == nil {
			transport.Proxy = http.ProxyURL(u)
		}
	}
	return &Client{
		baseURL: baseURL,
		client: &http.Client{
			Timeout:   30 * time.Second,
			Transport: transport,
		},
	}
}

type ExchangeInfo struct {
	Symbols []SymbolInfo `json:"symbols"`
}

type SymbolInfo struct {
	Symbol       string `json:"symbol"`
	ContractType string `json:"contractType"`
	QuoteAsset   string `json:"quoteAsset"`
}

func (c *Client) GetUSDTPerpetuals() ([]string, error) {
	u := c.baseURL + "/fapi/v1/exchangeInfo"
	resp, err := c.client.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var info ExchangeInfo
	if err := json.Unmarshal(body, &info); err != nil {
		return nil, err
	}
	var symbols []string
	for _, s := range info.Symbols {
		if s.ContractType == "PERPETUAL" && s.QuoteAsset == "USDT" {
			symbols = append(symbols, s.Symbol)
		}
	}
	return symbols, nil
}

type Ticker24h struct {
	Symbol      string `json:"symbol"`
	QuoteVolume string `json:"quoteVolume"`
	LastPrice   string `json:"lastPrice"`
}

func (c *Client) Get24hTicker(symbol string) (*Ticker24h, error) {
	u := c.baseURL + "/fapi/v1/ticker/24hr?symbol=" + url.QueryEscape(symbol)
	resp, err := c.client.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var t Ticker24h
	if err := json.Unmarshal(body, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

func (c *Client) GetAll24hTickers() (map[string]*Ticker24h, error) {
	u := c.baseURL + "/fapi/v1/ticker/24hr"
	resp, err := c.client.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var list []Ticker24h
	if err := json.Unmarshal(body, &list); err != nil {
		return nil, err
	}
	m := make(map[string]*Ticker24h)
	for i := range list {
		m[list[i].Symbol] = &list[i]
	}
	return m, nil
}

type Kline struct {
	OpenTime  int64
	Open      float64
	High      float64
	Low       float64
	Close     float64
	Volume    float64
	CloseTime int64
}

func (c *Client) GetKlinesWithStartTime(symbol, interval string, startTime int64, limit int) ([]Kline, error) {
	u := fmt.Sprintf("%s/fapi/v1/klines?symbol=%s&interval=%s&limit=%d&startTime=%d",
		c.baseURL, url.QueryEscape(symbol), url.QueryEscape(interval), limit, startTime)
	resp, err := c.client.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var raw [][]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	klines := make([]Kline, 0, len(raw))
	for _, r := range raw {
		if len(r) < 11 {
			continue
		}
		klines = append(klines, parseKline(r))
	}
	return klines, nil
}

// GetKlinesChunked 分片拉取，币安单次最多 500 根，拉满 count 根供回测用
func (c *Client) GetKlinesChunked(symbol, interval string, count int) ([]Kline, error) {
	const chunkSize = 500
	var all []Kline
	for len(all) < count {
		var batch []Kline
		var err error
		if len(all) == 0 {
			batch, err = c.GetKlines(symbol, interval, chunkSize)
		} else {
			oldest := all[0].OpenTime
			batch, err = c.GetKlinesWithEndTime(symbol, interval, oldest-1, chunkSize)
		}
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		all = append(batch, all...)
		sort.Slice(all, func(i, j int) bool { return all[i].OpenTime < all[j].OpenTime })
		if len(batch) < chunkSize {
			break
		}
	}
	if len(all) > count {
		all = all[len(all)-count:]
	}
	return all, nil
}

func parseKline(r []interface{}) Kline {
	k := Kline{}
	if v, ok := r[0].(float64); ok {
		k.OpenTime = int64(v)
	}
	if v, ok := r[1].(string); ok {
		k.Open, _ = strconv.ParseFloat(v, 64)
	}
	if v, ok := r[2].(string); ok {
		k.High, _ = strconv.ParseFloat(v, 64)
	}
	if v, ok := r[3].(string); ok {
		k.Low, _ = strconv.ParseFloat(v, 64)
	}
	if v, ok := r[4].(string); ok {
		k.Close, _ = strconv.ParseFloat(v, 64)
	}
	if v, ok := r[5].(string); ok {
		k.Volume, _ = strconv.ParseFloat(v, 64)
	}
	if v, ok := r[6].(float64); ok {
		k.CloseTime = int64(v)
	}
	return k
}

func (c *Client) GetKlinesWithEndTime(symbol, interval string, endTime int64, limit int) ([]Kline, error) {
	u := fmt.Sprintf("%s/fapi/v1/klines?symbol=%s&interval=%s&limit=%d&endTime=%d",
		c.baseURL, url.QueryEscape(symbol), url.QueryEscape(interval), limit, endTime)
	resp, err := c.client.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var raw [][]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	klines := make([]Kline, 0, len(raw))
	for _, r := range raw {
		if len(r) < 11 {
			continue
		}
		klines = append(klines, parseKline(r))
	}
	return klines, nil
}

func (c *Client) GetKlines(symbol, interval string, limit int) ([]Kline, error) {
	u := fmt.Sprintf("%s/fapi/v1/klines?symbol=%s&interval=%s&limit=%d",
		c.baseURL, url.QueryEscape(symbol), url.QueryEscape(interval), limit)
	resp, err := c.client.Get(u)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	var raw [][]interface{}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, err
	}
	klines := make([]Kline, 0, len(raw))
	for _, r := range raw {
		if len(r) < 11 {
			continue
		}
		klines = append(klines, parseKline(r))
	}
	return klines, nil
}
