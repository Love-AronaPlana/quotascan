package notify

import (
	"html"
	"strings"
	"time"

	"github.com/Love-AronaPlana/quotascan/internal/store"
)

// Severity colors match the dashboard so the chat card reads the same way.
const (
	wxColorCritical = "#b32d23"
	wxColorWarning  = "#8f5600"
	wxColorInfo     = "#2558c9"
	wxColorOK       = "#0f7a4c"
)

func wxSeverityColor(severity string) string {
	switch severity {
	case store.SeverityCritical:
		return wxColorCritical
	case store.SeverityWarning:
		return wxColorWarning
	default:
		return wxColorInfo
	}
}

// wxPusherHTML renders one event as a small card. Inline styles are required:
// the WxPusher client strips stylesheets, and the message body is placed
// inside its own document.
//
// Every value is escaped. The account name, the site and the body can all be
// typed by the operator, and the body may echo an upstream message.
func wxPusherHTML(ev Event) string {
	color := wxSeverityColor(ev.Severity)
	var b strings.Builder
	b.WriteString(`<div style="font-family:-apple-system,BlinkMacSystemFont,'Segoe UI','PingFang SC',sans-serif;`)
	b.WriteString(`font-size:14px;line-height:1.6;color:#14171c;background:#ffffff;border-radius:10px;padding:14px 16px;">`)

	// Header: title plus a colored status dot.
	b.WriteString(`<div style="display:flex;align-items:center;gap:8px;margin-bottom:10px;">`)
	b.WriteString(`<span style="display:inline-block;width:8px;height:8px;border-radius:50%;background:`)
	b.WriteString(color + `;"></span>`)
	b.WriteString(`<span style="font-size:16px;font-weight:600;">` + html.EscapeString(ev.Title) + `</span>`)
	b.WriteString(`</div>`)

	// The main fact, large and first.
	if ev.Body != "" {
		b.WriteString(`<div style="background:#f2f4f7;border-radius:8px;padding:12px;margin-bottom:12px;">`)
		b.WriteString(`<div style="font-size:12px;color:#5f6875;margin-bottom:4px;">说明</div>`)
		b.WriteString(`<div style="color:#14171c;">` + html.EscapeString(ev.Body) + `</div>`)
		b.WriteString(`</div>`)
	}

	// Values: a two column table keeps names and numbers aligned.
	if len(ev.Values) > 0 || ev.Account != "" || ev.Site != "" {
		b.WriteString(`<table style="width:100%;border-collapse:collapse;margin-bottom:12px;">`)
		row := func(label, value string, strong bool) {
			if value == "" {
				return
			}
			b.WriteString(`<tr>`)
			b.WriteString(`<td style="padding:6px 0;color:#5f6875;width:34%;vertical-align:top;">`)
			b.WriteString(html.EscapeString(label) + `</td>`)
			b.WriteString(`<td style="padding:6px 0;color:#14171c;`)
			if strong {
				b.WriteString(`font-weight:600;font-size:15px;`)
			}
			b.WriteString(`">` + html.EscapeString(value) + `</td></tr>`)
		}
		row("账号", ev.Account, true)
		row("站点", ev.Site, false)
		for _, kv := range ev.Values {
			row(kv.Label, kv.Value, false)
		}
		row("时间", time.Unix(ev.At, 0).Format("2006-01-02 15:04:05"), false)
		b.WriteString(`</table>`)
	}

	// A link button when the dashboard is reachable. It opens the home
	// page; the login is still required, so a forwarded chat message never
	// exposes balances.
	if ev.Link != "" {
		b.WriteString(`<div style="margin-top:4px;">`)
		b.WriteString(`<a href="` + html.EscapeString(ev.Link) + `" `)
		b.WriteString(`style="display:inline-block;background:` + color)
		b.WriteString(`;color:#ffffff;text-decoration:none;padding:8px 14px;border-radius:6px;font-weight:500;">`)
		b.WriteString(`打开控制台</a>`)
		b.WriteString(`</div>`)
	}

	b.WriteString(`<div style="margin-top:12px;font-size:12px;color:#5f6875;">`)
	b.WriteString(`QuotaScan · 点开按钮需要在浏览器登录后查看</div>`)
	b.WriteString(`</div>`)
	return b.String()
}
