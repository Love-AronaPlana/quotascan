package store

import (
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/Love-AronaPlana/quotascan/internal/secretbox"
)

// Notification channel kinds.
const (
	ChannelWebhook  = "webhook"
	ChannelTelegram = "telegram"
	ChannelFeishu   = "feishu"
	ChannelDingTalk = "dingtalk"
	ChannelWeCom    = "wecom"
	ChannelBark     = "bark"
	ChannelGotify   = "gotify"
	ChannelSMTP     = "smtp"
	ChannelWxPusher = "wxpusher"
)

// Channel is one notification destination.
type Channel struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Enabled     bool   `json:"enabled"`
	Username    string `json:"username"`
	Target      string `json:"target"`
	SecretHint  string `json:"secret_hint"`
	HasSecret   bool   `json:"has_secret"`
	MinSeverity string `json:"min_severity"`
	CreatedAt   int64  `json:"created_at"`
	UpdatedAt   int64  `json:"updated_at"`
	LastSentAt  *int64 `json:"last_sent_at"`
	LastError   string `json:"last_error"`
	LastErrorAt *int64 `json:"last_error_at"`
}

// ChannelSecrets are the decrypted parts of a channel.
type ChannelSecrets struct {
	Endpoint string // may embed a token, as Telegram and Bark do
	Secret   string // signing key, bot token or SMTP password
	Target   string // chat id, email recipients, etc.
}

// ChannelInput is the payload accepted when creating or updating a channel.
type ChannelInput struct {
	Name        string `json:"name"`
	Kind        string `json:"kind"`
	Enabled     bool   `json:"enabled"`
	Endpoint    string `json:"endpoint"`
	Username    string `json:"username"`
	Target      string `json:"target"`
	Secret      string `json:"secret"`
	ClearSecret bool   `json:"clear_secret"`
	MinSeverity string `json:"min_severity"`
}

// Severities, ordered.
const (
	SeverityInfo     = "info"
	SeverityWarning  = "warning"
	SeverityCritical = "critical"
)

func severityRank(s string) int {
	switch s {
	case SeverityCritical:
		return 2
	case SeverityWarning:
		return 1
	default:
		return 0
	}
}

// SeverityAtLeast reports whether event severity meets the minimum.
func SeverityAtLeast(event, min string) bool {
	return severityRank(event) >= severityRank(min)
}

// normalizeChannel validates the input. requireEndpoint is false on update,
// where an empty endpoint means "keep the stored one".
func normalizeChannel(in *ChannelInput, requireEndpoint bool) error {
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return errors.New("渠道名称不能为空")
	}
	if len([]rune(in.Name)) > 60 {
		return errors.New("渠道名称不能超过 60 个字符")
	}
	in.Kind = strings.ToLower(strings.TrimSpace(in.Kind))
	switch in.Kind {
	case ChannelWebhook, ChannelTelegram, ChannelFeishu, ChannelDingTalk,
		ChannelWeCom, ChannelBark, ChannelGotify, ChannelSMTP, ChannelWxPusher:
	default:
		return errors.New("不支持的通知渠道类型")
	}
	in.Endpoint = strings.TrimSpace(in.Endpoint)
	in.Username = strings.TrimSpace(in.Username)
	in.Target = strings.TrimSpace(in.Target)
	in.Secret = strings.TrimSpace(in.Secret)

	if in.Kind == ChannelWxPusher {
		// The endpoint is fixed, but a self-hosted mirror or a test server
		// may supply one, so an empty value means "use the official host".
		if in.Endpoint != "" {
			u, err := url.Parse(in.Endpoint)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return errors.New("推送地址必须是完整的 http 或 https 链接")
			}
		}
	} else if in.Kind == ChannelSMTP {
		if in.Endpoint == "" && requireEndpoint {
			return errors.New("SMTP 需要填写服务器地址，例如 smtp.example.com:587")
		}
		if in.Username == "" {
			return errors.New("SMTP 需要填写发件邮箱，它同时作为登录账号")
		}
		if in.Target == "" {
			return errors.New("SMTP 需要填写收件邮箱，多个用逗号分隔")
		}
	} else if in.Endpoint != "" || (requireEndpoint && in.Kind != ChannelWxPusher) {
		if in.Endpoint == "" {
			return errors.New("需要填写推送地址")
		}
		u, err := url.Parse(in.Endpoint)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return errors.New("推送地址必须是完整的 http 或 https 链接")
		}
	}
	if in.Kind == ChannelTelegram && in.Secret == "" && requireEndpoint {
		return errors.New("Telegram 需要填写 Bot Token")
	}
	switch in.MinSeverity {
	case "", SeverityInfo:
		in.MinSeverity = SeverityInfo
	case SeverityWarning, SeverityCritical:
	default:
		return errors.New("最低级别只能是 info、warning 或 critical")
	}
	return nil
}

func aadChannel(id int64, field string) string {
	return fmt.Sprintf("channel:%d:%s", id, field)
}

var channelCols = []string{
	"id", "name", "kind", "enabled", "username", "target", "secret_hint",
	"(secret_enc IS NOT NULL OR endpoint_enc IS NOT NULL)", "min_severity",
	"created_at", "updated_at", "last_sent_at", "last_error", "last_error_at",
}

func channelColumns() string { return strings.Join(channelCols, ", ") }

func scanChannel(sc interface{ Scan(...any) error }) (*Channel, error) {
	var c Channel
	var enabled, hasSecret int
	var lastSent, lastErrAt sql.NullInt64
	err := sc.Scan(&c.ID, &c.Name, &c.Kind, &enabled, &c.Username, &c.Target, &c.SecretHint, &hasSecret,
		&c.MinSeverity, &c.CreatedAt, &c.UpdatedAt, &lastSent, &c.LastError, &lastErrAt)
	if err != nil {
		return nil, err
	}
	c.Enabled = enabled == 1
	c.HasSecret = hasSecret == 1
	c.LastSentAt = scanInt(lastSent)
	c.LastErrorAt = scanInt(lastErrAt)
	return &c, nil
}

// CreateChannel stores a new notification channel.
func (s *Store) CreateChannel(in ChannelInput) (*Channel, error) {
	if err := normalizeChannel(&in, true); err != nil {
		return nil, err
	}
	now := Now()
	res, err := s.db.Exec(`INSERT INTO channels
		(name, kind, enabled, username, target, min_severity, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		in.Name, in.Kind, boolInt(in.Enabled), in.Username, in.Target, in.MinSeverity, now, now)
	if err != nil {
		return nil, err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return nil, err
	}
	if err := s.sealChannel(id, in.Endpoint, in.Secret); err != nil {
		return nil, err
	}
	return s.GetChannel(id)
}

// UpdateChannel changes a channel. An empty endpoint or secret keeps the
// stored value.
func (s *Store) UpdateChannel(id int64, in ChannelInput) (*Channel, error) {
	if err := normalizeChannel(&in, false); err != nil {
		return nil, err
	}
	cur, err := s.GetChannel(id)
	if err != nil {
		return nil, err
	}
	// The endpoint may embed a token, so an empty value on update means
	// "keep the stored one". Switching kind always requires a new endpoint.
	endpointChanged := in.Endpoint != ""
	if cur.Kind != in.Kind && !endpointChanged {
		return nil, errors.New("更换渠道类型时必须重新填写推送地址")
	}
	res, err := s.db.Exec(`UPDATE channels SET name = ?, kind = ?, enabled = ?, username = ?,
		target = ?, min_severity = ?, updated_at = ? WHERE id = ?`,
		in.Name, in.Kind, boolInt(in.Enabled), in.Username, in.Target, in.MinSeverity, Now(), id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, ErrNotFound
	}
	switch {
	case in.ClearSecret:
		if _, err := s.db.Exec(
			`UPDATE channels SET endpoint_enc = NULL, secret_enc = NULL, secret_hint = '' WHERE id = ?`,
			id); err != nil {
			return nil, err
		}
	case endpointChanged || in.Secret != "":
		if err := s.sealChannel(id, in.Endpoint, in.Secret); err != nil {
			return nil, err
		}
	}
	return s.GetChannel(id)
}

func (s *Store) sealChannel(id int64, endpoint, secret string) error {
	if endpoint != "" {
		enc, err := s.box.Seal(endpoint, aadChannel(id, "endpoint"))
		if err != nil {
			return err
		}
		if _, err := s.db.Exec(
			`UPDATE channels SET endpoint_enc = ?, secret_hint = ? WHERE id = ?`,
			enc, secretbox.Mask(endpoint), id); err != nil {
			return err
		}
	}
	if secret != "" {
		enc, err := s.box.Seal(secret, aadChannel(id, "secret"))
		if err != nil {
			return err
		}
		// The hint must follow the secret. A channel that carries only a
		// token, such as WxPusher, previously showed an empty hint because
		// only the endpoint branch set it.
		hint := secretbox.Mask(secret)
		if _, err := s.db.Exec(`UPDATE channels SET secret_enc = ?,
			secret_hint = CASE WHEN ? <> '' THEN ? ELSE secret_hint END WHERE id = ?`,
			enc, hint, hint, id); err != nil {
			return err
		}
	}
	return nil
}

// GetChannel loads one channel without its secrets.
func (s *Store) GetChannel(id int64) (*Channel, error) {
	row := s.db.QueryRow(`SELECT `+channelColumns()+` FROM channels WHERE id = ?`, id)
	c, err := scanChannel(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return c, err
}

// ListChannels returns every channel.
func (s *Store) ListChannels() ([]Channel, error) {
	rows, err := s.db.Query(`SELECT ` + channelColumns() + ` FROM channels ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// ChannelSecrets decrypts the sensitive parts of one channel.
func (s *Store) ChannelSecrets(id int64) (*ChannelSecrets, error) {
	var endpointEnc, secretEnc []byte
	var target string
	err := s.db.QueryRow(`SELECT endpoint_enc, secret_enc, target FROM channels WHERE id = ?`, id).
		Scan(&endpointEnc, &secretEnc, &target)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	out := &ChannelSecrets{Target: target}
	if len(endpointEnc) > 0 {
		if out.Endpoint, err = s.box.Open(endpointEnc, aadChannel(id, "endpoint")); err != nil {
			return nil, err
		}
	}
	if len(secretEnc) > 0 {
		if out.Secret, err = s.box.Open(secretEnc, aadChannel(id, "secret")); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// DeleteChannel removes a channel.
func (s *Store) DeleteChannel(id int64) error {
	res, err := s.db.Exec(`DELETE FROM channels WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// EnabledChannels returns the channels that should receive notifications.
func (s *Store) EnabledChannels() ([]Channel, error) {
	rows, err := s.db.Query(`SELECT ` + channelColumns() + ` FROM channels WHERE enabled = 1 ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Channel
	for rows.Next() {
		c, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *c)
	}
	return out, rows.Err()
}

// RecordChannelResult stores the outcome of one delivery attempt.
func (s *Store) RecordChannelResult(id int64, sendErr error) error {
	if sendErr == nil {
		_, err := s.db.Exec(`UPDATE channels SET last_sent_at = ?, last_error = '', last_error_at = NULL
			WHERE id = ?`, Now(), id)
		return err
	}
	_, err := s.db.Exec(`UPDATE channels SET last_error = ?, last_error_at = ? WHERE id = ?`,
		clip(sendErr.Error(), 300), Now(), id)
	return err
}
