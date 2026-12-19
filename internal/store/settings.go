package store

import (
	"errors"
	"log/slog"
	"strconv"
	"strings"
)

// Setting keys.
const (
	KeySiteTitle           = "site_title"
	KeyDisplayCurrency     = "display_currency"
	KeyDefaultInterval     = "default_interval"
	KeyDefaultFX           = "default_fx"
	KeyLowBalance          = "low_balance"
	KeyBurnDays            = "burn_days"
	KeyFailStreak          = "fail_streak"
	KeyAlertCooldown       = "alert_cooldown"
	KeyNotifyRecover       = "notify_recover"
	KeyRetentionDays       = "retention_days"
	KeyRetentionHourlyDays = "retention_hourly_days"
	KeyHTTPTimeout         = "http_timeout"
)

var settingDefaults = map[string]string{
	KeySiteTitle:           "QuotaScan",
	KeyDisplayCurrency:     "CNY",
	KeyDefaultInterval:     "600",
	KeyDefaultFX:           "7.20",
	KeyLowBalance:          "20",
	KeyBurnDays:            "3",
	KeyFailStreak:          "3",
	KeyAlertCooldown:       "21600",
	KeyNotifyRecover:       "true",
	KeyRetentionDays:       "90",
	KeyRetentionHourlyDays: "365",
	KeyHTTPTimeout:         "15",
}

// Settings is the hot-reloadable configuration edited from the dashboard.
type Settings struct {
	SiteTitle           string  `json:"site_title"`
	DisplayCurrency     string  `json:"display_currency"`
	DefaultInterval     int     `json:"default_interval"`
	DefaultFX           float64 `json:"default_fx"`
	LowBalance          float64 `json:"low_balance"`
	BurnDays            float64 `json:"burn_days"`
	FailStreak          int     `json:"fail_streak"`
	AlertCooldown       int     `json:"alert_cooldown"`
	NotifyRecover       bool    `json:"notify_recover"`
	RetentionDays       int     `json:"retention_days"`
	RetentionHourlyDays int     `json:"retention_hourly_days"`
	HTTPTimeout         int     `json:"http_timeout"`
}

// LoadSettings reads the settings, filling gaps with defaults. Unknown keys in
// the database are ignored, so a newer database can be read by an older
// build.
//
// Stored values that fail validation are replaced by their defaults instead
// of failing the call. A single out-of-range row written by an older build or
// by hand would otherwise stop every fetch and every page with an error that
// names no key. The returned error is non-nil only when the database itself
// cannot be read, and the caller may use the defaults in that case too.
func (s *Store) LoadSettings() (Settings, error) {
	raw := make(map[string]string, len(settingDefaults))
	for k, v := range settingDefaults {
		raw[k] = v
	}
	rows, err := s.db.Query(`SELECT key, value FROM settings`)
	if err != nil {
		return defaultSettings(), err
	}
	defer rows.Close()
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return defaultSettings(), err
		}
		if _, ok := settingDefaults[k]; ok {
			raw[k] = v
		}
	}
	if err := rows.Err(); err != nil {
		return defaultSettings(), err
	}
	out := settingsFromRaw(raw)
	// A value that was replaced by its default is a problem the operator
	// cannot see on the dashboard, so it is reported here.
	if fixed := replacedKeys(raw); len(fixed) > 0 {
		slog.Warn("设置里有越界的值，已回退到默认值", "keys", strings.Join(fixed, ","))
	}
	return out, nil
}

// defaultSettings returns the built-in values. It never reads the database,
// so it is also the fallback when the settings table cannot be queried.
func defaultSettings() Settings {
	return Settings{
		SiteTitle:           settingDefaults[KeySiteTitle],
		DisplayCurrency:     settingDefaults[KeyDisplayCurrency],
		DefaultInterval:     600,
		DefaultFX:           7.2,
		LowBalance:          20,
		BurnDays:            3,
		FailStreak:          3,
		AlertCooldown:       21600,
		NotifyRecover:       true,
		RetentionDays:       90,
		RetentionHourlyDays: 365,
		HTTPTimeout:         15,
	}
}

// settingsFromRaw parses raw values. A value that fails the same rules as
// Validate is replaced by its default, so one out-of-range row does not stop
// every fetch and does not discard the other settings either.
func settingsFromRaw(raw map[string]string) Settings {
	def := defaultSettings()
	out := def
	out.SiteTitle = sanitize(raw[KeySiteTitle], func(v string) bool {
		return strings.TrimSpace(v) != "" && len([]rune(v)) <= 40
	}, def.SiteTitle)
	out.DisplayCurrency = sanitize(strings.ToUpper(raw[KeyDisplayCurrency]),
		func(v string) bool { return v == "CNY" || v == "USD" }, def.DisplayCurrency)
	out.DefaultInterval = sanitize(atoi(raw[KeyDefaultInterval], 0), inRange(60, 86400), def.DefaultInterval)
	out.DefaultFX = sanitize(atof(raw[KeyDefaultFX], 0), inRangeF(0, 1000), def.DefaultFX)
	out.LowBalance = sanitize(atof(raw[KeyLowBalance], -1),
		func(v float64) bool { return v >= 0 && v <= 1e9 }, def.LowBalance)
	out.BurnDays = sanitize(atof(raw[KeyBurnDays], 0), inRangeF(0, 3650), def.BurnDays)
	out.FailStreak = sanitize(atoi(raw[KeyFailStreak], 0), inRange(1, 100), def.FailStreak)
	out.AlertCooldown = sanitize(atoi(raw[KeyAlertCooldown], 0), inRange(60, 604800), def.AlertCooldown)
	out.NotifyRecover = raw[KeyNotifyRecover] == "true"
	out.RetentionDays = sanitize(atoi(raw[KeyRetentionDays], 0), inRange(1, 3650), def.RetentionDays)
	out.RetentionHourlyDays = sanitize(atoi(raw[KeyRetentionHourlyDays], 0),
		inRange(out.RetentionDays, 36500), def.RetentionHourlyDays)
	out.HTTPTimeout = sanitize(atoi(raw[KeyHTTPTimeout], 0), inRange(3, 120), def.HTTPTimeout)
	return out
}

// sanitize returns v when ok(v) holds, and fallback otherwise.
func sanitize[T any](v T, ok func(T) bool, fallback T) T {
	if ok(v) {
		return v
	}
	return fallback
}

func inRange(lo, hi int) func(int) bool {
	return func(v int) bool { return v >= lo && v <= hi }
}

func inRangeF(lo, hi float64) func(float64) bool {
	return func(v float64) bool { return v > lo && v <= hi }
}

// Validate rejects values that would break the scheduler or the math.
func (s Settings) Validate() error {
	if strings.TrimSpace(s.SiteTitle) == "" {
		return errors.New("站点标题不能为空")
	}
	if len([]rune(s.SiteTitle)) > 40 {
		return errors.New("站点标题不能超过 40 个字符")
	}
	if s.DisplayCurrency != "CNY" && s.DisplayCurrency != "USD" {
		return errors.New("显示币种只能是 CNY 或 USD")
	}
	if s.DefaultInterval < 60 || s.DefaultInterval > 86400 {
		return errors.New("默认轮询间隔需要在 60 到 86400 秒之间")
	}
	if s.DefaultFX <= 0 || s.DefaultFX > 1000 {
		return errors.New("默认汇率需要大于 0 且不超过 1000")
	}
	if s.LowBalance < 0 || s.LowBalance > 1e9 {
		return errors.New("低余额阈值不能为负数")
	}
	if s.BurnDays <= 0 || s.BurnDays > 3650 {
		return errors.New("预计耗尽天数需要在 0 到 3650 之间")
	}
	if s.FailStreak < 1 || s.FailStreak > 100 {
		return errors.New("连续失败次数需要在 1 到 100 之间")
	}
	if s.AlertCooldown < 60 || s.AlertCooldown > 604800 {
		return errors.New("告警冷却时间需要在 60 到 604800 秒之间")
	}
	if s.RetentionDays < 1 || s.RetentionDays > 3650 {
		return errors.New("原始数据保留天数需要在 1 到 3650 之间")
	}
	if s.RetentionHourlyDays < s.RetentionDays || s.RetentionHourlyDays > 36500 {
		return errors.New("聚合数据保留天数不能小于原始数据保留天数，且不超过 36500")
	}
	if s.HTTPTimeout < 3 || s.HTTPTimeout > 120 {
		return errors.New("请求超时需要在 3 到 120 秒之间")
	}
	return nil
}

// SaveSettings validates and stores every setting in one transaction.
func (s *Store) SaveSettings(v Settings) error {
	if err := v.Validate(); err != nil {
		return err
	}
	pairs := map[string]string{
		KeySiteTitle:           strings.TrimSpace(v.SiteTitle),
		KeyDisplayCurrency:     v.DisplayCurrency,
		KeyDefaultInterval:     strconv.Itoa(v.DefaultInterval),
		KeyDefaultFX:           strconv.FormatFloat(v.DefaultFX, 'f', -1, 64),
		KeyLowBalance:          strconv.FormatFloat(v.LowBalance, 'f', -1, 64),
		KeyBurnDays:            strconv.FormatFloat(v.BurnDays, 'f', -1, 64),
		KeyFailStreak:          strconv.Itoa(v.FailStreak),
		KeyAlertCooldown:       strconv.Itoa(v.AlertCooldown),
		KeyNotifyRecover:       strconv.FormatBool(v.NotifyRecover),
		KeyRetentionDays:       strconv.Itoa(v.RetentionDays),
		KeyRetentionHourlyDays: strconv.Itoa(v.RetentionHourlyDays),
		KeyHTTPTimeout:         strconv.Itoa(v.HTTPTimeout),
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	for k, val := range pairs {
		if _, err := tx.Exec(
			`INSERT INTO settings (key, value) VALUES (?, ?)
			 ON CONFLICT(key) DO UPDATE SET value = excluded.value`, k, val); err != nil {
			tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func atoi(s string, fallback int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return fallback
	}
	return n
}

func atof(s string, fallback float64) float64 {
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return fallback
	}
	return f
}

// replacedKeys returns the keys whose stored value does not pass the same
// rules as Validate and was therefore replaced by the default.
func replacedKeys(raw map[string]string) []string {
	var out []string
	check := func(key string, ok bool) {
		if !ok {
			out = append(out, key)
		}
	}
	title := raw[KeySiteTitle]
	check(KeySiteTitle, strings.TrimSpace(title) != "" && len([]rune(title)) <= 40)
	currency := strings.ToUpper(raw[KeyDisplayCurrency])
	check(KeyDisplayCurrency, currency == "CNY" || currency == "USD")
	check(KeyDefaultInterval, inRange(60, 86400)(atoi(raw[KeyDefaultInterval], 0)))
	check(KeyDefaultFX, inRangeF(0, 1000)(atof(raw[KeyDefaultFX], 0)))
	low := atof(raw[KeyLowBalance], -1)
	check(KeyLowBalance, low >= 0 && low <= 1e9)
	check(KeyBurnDays, inRangeF(0, 3650)(atof(raw[KeyBurnDays], 0)))
	check(KeyFailStreak, inRange(1, 100)(atoi(raw[KeyFailStreak], 0)))
	check(KeyAlertCooldown, inRange(60, 604800)(atoi(raw[KeyAlertCooldown], 0)))
	retention := atoi(raw[KeyRetentionDays], 0)
	check(KeyRetentionDays, inRange(1, 3650)(retention))
	check(KeyRetentionHourlyDays, inRange(retention, 36500)(atoi(raw[KeyRetentionHourlyDays], 0)))
	check(KeyHTTPTimeout, inRange(3, 120)(atoi(raw[KeyHTTPTimeout], 0)))
	return out
}
