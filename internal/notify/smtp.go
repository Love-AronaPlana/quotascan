package notify

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"

	"github.com/Love-AronaPlana/quotascan/internal/netguard"
	"github.com/Love-AronaPlana/quotascan/internal/store"
)

// sendSMTP delivers the event by mail. The endpoint is host[:port]; port 465
// uses implicit TLS, every other port must offer STARTTLS. A server without
// encryption is refused, because the login and the message would travel in
// clear text.
func (s *Sender) sendSMTP(ctx context.Context, ch store.Channel, sec store.ChannelSecrets, ev Event,
	allowPrivate bool) error {
	host, port := splitHostPort(sec.Endpoint)
	if host == "" {
		return fmt.Errorf("SMTP 服务器地址无效")
	}
	if sec.Secret == "" {
		return fmt.Errorf("SMTP 需要填写密码或授权码")
	}
	recipients := splitList(sec.Target)
	if len(recipients) == 0 {
		return fmt.Errorf("SMTP 需要至少一个收件邮箱")
	}
	from := ch.Username
	msg := buildMail(from, recipients, ev)

	var conn net.Conn
	var err error
	if port == 465 {
		// tls.DialWithDialer needs a *net.Dialer, so the guarded dial runs
		// first and the plain TLS handshake follows on the checked socket.
		raw, dialErr := netguard.NewDial(allowPrivate)(ctx, "tcp",
			net.JoinHostPort(host, strconv.Itoa(port)))
		if dialErr != nil {
			return fmt.Errorf("连接 SMTP 服务器失败：%w", dialErr)
		}
		tlsConn := tls.Client(raw, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			raw.Close()
			return fmt.Errorf("SMTP TLS 握手失败：%w", err)
		}
		conn = tlsConn
	} else {
		conn, err = netguard.NewDial(allowPrivate)(ctx, "tcp",
			net.JoinHostPort(host, strconv.Itoa(port)))
	}
	if err != nil {
		return fmt.Errorf("连接 SMTP 服务器失败：%w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	}

	client, err := smtp.NewClient(conn, host)
	if err != nil {
		return fmt.Errorf("SMTP 握手失败：%w", err)
	}
	defer client.Close()
	if port != 465 {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return fmt.Errorf("SMTP 服务器不支持 STARTTLS，已拒绝明文发送；请改用 465 端口")
		}
		if err := client.StartTLS(&tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			return fmt.Errorf("SMTP STARTTLS 失败：%w", err)
		}
	}
	if ok, _ := client.Extension("AUTH"); !ok {
		return fmt.Errorf("SMTP 服务器不支持登录认证，已拒绝发送")
	}
	if err := client.Auth(smtp.PlainAuth("", from, sec.Secret, host)); err != nil {
		return fmt.Errorf("SMTP 登录失败：%w", err)
	}
	if err := client.Mail(from); err != nil {
		return fmt.Errorf("SMTP 发件人被拒绝：%w", err)
	}
	for _, rcpt := range recipients {
		if err := client.Rcpt(rcpt); err != nil {
			return fmt.Errorf("SMTP 收件人 %s 被拒绝：%w", rcpt, err)
		}
	}
	w, err := client.Data()
	if err != nil {
		return fmt.Errorf("SMTP 写入失败：%w", err)
	}
	if _, err := w.Write(msg); err != nil {
		return fmt.Errorf("SMTP 写入失败：%w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("SMTP 发送失败：%w", err)
	}
	return client.Quit()
}

func splitHostPort(endpoint string) (string, int) {
	endpoint = strings.TrimSpace(endpoint)
	if strings.Contains(endpoint, "://") {
		endpoint = endpoint[strings.Index(endpoint, "://")+3:]
	}
	endpoint = strings.TrimSuffix(endpoint, "/")
	if h, p, err := net.SplitHostPort(endpoint); err == nil {
		n, _ := strconv.Atoi(p)
		if n == 0 {
			n = 587
		}
		return h, n
	}
	return endpoint, 587
}

func splitList(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\n'
	})
	out := make([]string, 0, len(fields))
	for _, f := range fields {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func buildMail(from string, to []string, ev Event) []byte {
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + strings.Join(to, ", ") + "\r\n")
	b.WriteString("Subject: [QuotaScan] " + ev.Title + "\r\n")
	b.WriteString("Date: " + time.Unix(ev.At, 0).Format(time.RFC1123Z) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(ev.Text(), "\n", "\r\n"))
	return []byte(b.String())
}
