package telegram

import (
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dfun_signal/internal/strategy"
)

var beijingTZ *time.Location

func init() {
	beijingTZ, _ = time.LoadLocation("Asia/Shanghai")
	if beijingTZ == nil {
		beijingTZ = time.FixedZone("CST", 8*3600)
	}
}

// BeijingTZ 返回北京时间时区（供其他包格式化时间）
func BeijingTZ() *time.Location {
	if beijingTZ != nil {
		return beijingTZ
	}
	return time.FixedZone("CST", 8*3600)
}

type Bot struct {
	token  string
	chatID string
	client *http.Client
}

func NewBot(token, chatID, proxyURL string) *Bot {
	transport := &http.Transport{}
	if proxyURL != "" {
		if u, err := url.Parse(proxyURL); err == nil {
			transport.Proxy = http.ProxyURL(u)
		}
	}
	return &Bot{
		token:  token,
		chatID: chatID,
		client: &http.Client{
			Timeout:   15 * time.Second,
			Transport: transport,
		},
	}
}

func (b *Bot) SendSignal(s *strategy.Signal) error {
	text := formatSignal(s)
	return b.send(text)
}

// SendSignalsBundle 将本轮扫描的所有信号打包成一条消息发送，排版更美观
func (b *Bot) SendSignalsBundle(signals []*strategy.Signal, scanTime time.Time) error {
	text := formatSignalsBundle(signals, scanTime)
	return b.send(text)
}

// SendMessage 发送任意 HTML 文本（用于监控平仓通知等）
func (b *Bot) SendMessage(text string) error {
	return b.send(text)
}

func (b *Bot) send(text string) error {
	apiURL := fmt.Sprintf("https://api.telegram.org/bot%s/sendMessage", b.token)
	form := url.Values{}
	form.Set("chat_id", b.chatID)
	form.Set("text", text)
	form.Set("parse_mode", "HTML")
	form.Set("disable_web_page_preview", "true")
	resp, err := b.client.PostForm(apiURL, form)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		var errResp struct {
			Description string `json:"description"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&errResp)
		return fmt.Errorf("telegram api error: %s", errResp.Description)
	}
	return nil
}

func formatSignal(s *strategy.Signal) string {
	emoji := signalEmoji(s.Type)
	t := s.Time
	if beijingTZ != nil {
		t = s.Time.In(beijingTZ)
	}
	typeLabel := string(s.Type)
	if s.RoundProfit != nil {
		if *s.RoundProfit {
			typeLabel += " [有效信号]"
		} else {
			typeLabel += " [无效信号]"
		}
	}
	return fmt.Sprintf(`%s <b>%s %s</b>
币种: <code>%s</code>
价格: %.4f
%s
时间: %s 北京时间`,
		emoji, s.Timeframe, typeLabel, s.Symbol, s.Price, s.Extra, t.Format("2006-01-02 15:04"))
}

func formatSignalsBundle(signals []*strategy.Signal, scanTime time.Time) string {
	t := scanTime
	if beijingTZ != nil {
		t = scanTime.In(beijingTZ)
	}
	timeStr := t.Format("01-02 15:04 北京时间")

	var sb strings.Builder
	sb.WriteString("📊 <b>信号扫描报告</b>\n")
	sb.WriteString("有效=1440根K多空合并盈利因子>=2 · 仅有效信号执行开仓\n")
	sb.WriteString("────────────────────\n")

	if len(signals) == 0 {
		sb.WriteString("\n")
		sb.WriteString("本次扫描无新信号\n")
	} else {
		var validEntry, invalidEntry, exitSignals []*strategy.Signal
		for _, s := range signals {
			if s.Type == strategy.SignalLongExit || s.Type == strategy.SignalShortExit || s.Type == strategy.SignalShortPanic {
				exitSignals = append(exitSignals, s)
			} else if s.RoundProfit != nil && *s.RoundProfit {
				validEntry = append(validEntry, s)
			} else {
				invalidEntry = append(invalidEntry, s)
			}
		}
		appendSignals := func(list []*strategy.Signal, tag string) {
			for _, s := range list {
				emoji := signalEmoji(s.Type)
				tSig := s.Time
				if beijingTZ != nil {
					tSig = s.Time.In(beijingTZ)
				}
				extra := html.EscapeString(s.Extra)
				typeLabel := html.EscapeString(string(s.Type)) + " <i>[" + tag + "]</i>"
				sb.WriteString(fmt.Sprintf("\n%s <b>%s</b> %s\n", emoji, html.EscapeString(s.Symbol), typeLabel))
				sb.WriteString(fmt.Sprintf("   💵 %.4f · %s\n", s.Price, extra))
				sb.WriteString(fmt.Sprintf("   📈 总PnL: %.1f USDT  盈利因子: %.2f\n", s.TotalPnLUSDT, s.ProfitFactor))
				if s.TotalRounds > 0 {
					sb.WriteString(fmt.Sprintf("   📊 回测: 共 %d 次平仓  胜率 %.1f%%\n", s.TotalRounds, s.WinRate))
				} else {
					sb.WriteString("   📊 回测: 暂无平仓记录\n")
				}
				sb.WriteString(fmt.Sprintf("   🕐 %s\n", tSig.Format("01-02 15:04")))
			}
		}
		if len(validEntry) > 0 {
			sb.WriteString("\n✅ <b>有效开仓</b>（PF&gt;=2，执行交易）\n")
			appendSignals(validEntry, "有效")
		}
		if len(invalidEntry) > 0 {
			sb.WriteString("\n────────────────────\n")
			sb.WriteString("❌ <b>无效开仓</b>（PF&lt;2，仅推送，不执行）\n")
			appendSignals(invalidEntry, "无效")
		}
		if len(exitSignals) > 0 {
			sb.WriteString("\n────────────────────\n")
			sb.WriteString("🚪 <b>出场信号</b>（有仓即平，不校验 PF）\n")
			appendSignals(exitSignals, "出场")
		}
		sb.WriteString("\n────────────────────\n")
		sb.WriteString(fmt.Sprintf("📋 共 %d 条（有效开仓 %d / 无效开仓 %d / 出场 %d）", len(validEntry)+len(invalidEntry)+len(exitSignals), len(validEntry), len(invalidEntry), len(exitSignals)))
	}
	sb.WriteString("\n\n")
	sb.WriteString(timeStr)
	return sb.String()
}

func signalEmoji(t strategy.SignalType) string {
	switch t {
	case strategy.SignalLongMain, strategy.SignalLongAdd:
		return "🟢"
	case strategy.SignalShortMain, strategy.SignalShortAdd:
		return "🔴"
	case strategy.SignalLongExit:
		return "🟢"
	case strategy.SignalShortPanic:
		return "🟡"
	case strategy.SignalShortExit:
		return "🔴"
	default:
		return "📌"
	}
}
