package store

import (
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"strings"
)

// Setting keys.
const (
	KeySiteTitle       = "site_title"
	KeyDisplayCurrency = "display_currency"
	KeyDefaultInterval = "default_interval"
	KeyDefaultFX       = "default_fx"
	KeyLowBalance      = "low_balance"
	KeyBurnAlertHours  = "burn_alert_hours"
	// KeyBurnDays is the legacy single threshold in days. It is still read as
	// a fallback for databases written by older builds and written back as the
	// smallest configured threshold, so an older binary keeps alerting.
	KeyBurnDays      = "burn_days"
	KeyFailStreak    = "fail_streak"
	KeyAlertCooldown = "alert_cooldown"
	KeyNotifyRecover = "notify_recover"
	// KeyRecoverBandPct is the dead band around every threshold: a firing
	// alert is only cleared once the metric is that much above the threshold,
	// so a value that hovers right on the line cannot flip the state and send
	// a recovery message every few polls.
	KeyRecoverBandPct = "recover_band_pct"
	// KeyRecoverConfirm is how many consecutive evaluations must agree before
	// a state change is applied. One noisy sample on either side of the band
	// must not raise or clear an alert.
	KeyRecoverConfirm      = "recover_confirm"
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
	KeyBurnAlertHours:      "72,6",
	KeyBurnDays:            "3",
	KeyFailStreak:          "3",
	KeyAlertCooldown:       "21600",
	KeyNotifyRecover:       "true",
	KeyRecoverBandPct:      "10",
	KeyRecoverConfirm:      "2",
	KeyRetentionDays:       "90",
	KeyRetentionHourlyDays: "365",
	KeyHTTPTimeout:         "15",
}

// Settings is the hot-reloadable configuration edited from the dashboard.
type Settings struct {
	SiteTitle           string    `json:"site_title"`
	DisplayCurrency     string    `json:"display_currency"`
	DefaultInterval     int       `json:"default_interval"`
	DefaultFX           float64   `json:"default_fx"`
	LowBalance          float64   `json:"low_balance"`
	BurnAlertHours      []float64 `json:"burn_alert_hours"`
	FailStreak          int       `json:"fail_streak"`
	AlertCooldown       int       `json:"alert_cooldown"`
	NotifyRecover       bool      `json:"notify_recover"`
	RecoverBandPct      int       `json:"recover_band_pct"`
	RecoverConfirm      int       `json:"recover_confirm"`
	RetentionDays       int       `json:"retention_days"`
	RetentionHourlyDays int       `json:"retention_hourly_days"`
	HTTPTimeout         int       `json:"http_timeout"`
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
	stored := make(map[string]bool, len(settingDefaults))
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return defaultSettings(), err
		}
		if _, ok := settingDefaults[k]; ok {
			raw[k] = v
			stored[k] = true
		}
	}
	if err := rows.Err(); err != nil {
		return defaultSettings(), err
	}
	// Databases written before burn_alert_hours only have burn_days. Convert
	// that single day threshold into the new hour list once, so an upgrade
	// keeps the operator's value instead of silently resetting it.
	if !stored[KeyBurnAlertHours] && stored[KeyBurnDays] {
		if days := atof(raw[KeyBurnDays], 0); days > 0 {
			raw[KeyBurnAlertHours] = formatBurnHours([]float64{days * 24})
			stored[KeyBurnAlertHours] = true
		}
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
		BurnAlertHours:      []float64{72, 6},
		FailStreak:          3,
		AlertCooldown:       21600,
		NotifyRecover:       true,
		RecoverBandPct:      10,
		RecoverConfirm:      2,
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
	out.BurnAlertHours = parseBurnHours(raw[KeyBurnAlertHours], def.BurnAlertHours)
	out.FailStreak = sanitize(atoi(raw[KeyFailStreak], 0), inRange(1, 100), def.FailStreak)
	out.AlertCooldown = sanitize(atoi(raw[KeyAlertCooldown], 0), inRange(60, 604800), def.AlertCooldown)
	out.NotifyRecover = raw[KeyNotifyRecover] == "true"
	out.RecoverBandPct = sanitize(atoi(raw[KeyRecoverBandPct], 0), inRange(0, 50), def.RecoverBandPct)
	out.RecoverConfirm = sanitize(atoi(raw[KeyRecoverConfirm], 0), inRange(1, 10), def.RecoverConfirm)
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
	if len(s.BurnAlertHours) < 1 || len(s.BurnAlertHours) > 20 {
		return errors.New("剩余时长告警需要 1 到 20 个阈值")
	}
	seenHours := make(map[string]bool, len(s.BurnAlertHours))
	for _, h := range s.BurnAlertHours {
		if !(h > 0 && h <= 87600) {
			return errors.New("剩余时长阈值需要大于 0 且不超过 87600 小时")
		}
		key := strconv.FormatFloat(h, 'f', -1, 64)
		if seenHours[key] {
			return errors.New("剩余时长阈值不能重复")
		}
		seenHours[key] = true
	}
	if s.FailStreak < 1 || s.FailStreak > 100 {
		return errors.New("连续失败次数需要在 1 到 100 之间")
	}
	if s.AlertCooldown < 60 || s.AlertCooldown > 604800 {
		return errors.New("告警冷却时间需要在 60 到 604800 秒之间")
	}
	if s.RecoverBandPct < 0 || s.RecoverBandPct > 50 {
		return errors.New("恢复余量需要在 0 到 50 之间（百分比）")
	}
	if s.RecoverConfirm < 1 || s.RecoverConfirm > 10 {
		return errors.New("恢复确认次数需要在 1 到 10 之间")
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
	// Normalize before validation: duplicate or unsorted thresholds are
	// harmless edits from a hand-written API call and should be stored in one
	// canonical order rather than rejected.
	v.BurnAlertHours = normalizeBurnHours(v.BurnAlertHours)
	if err := v.Validate(); err != nil {
		return err
	}
	hours := v.BurnAlertHours
	pairs := map[string]string{
		KeySiteTitle:           strings.TrimSpace(v.SiteTitle),
		KeyDisplayCurrency:     v.DisplayCurrency,
		KeyDefaultInterval:     strconv.Itoa(v.DefaultInterval),
		KeyDefaultFX:           strconv.FormatFloat(v.DefaultFX, 'f', -1, 64),
		KeyLowBalance:          strconv.FormatFloat(v.LowBalance, 'f', -1, 64),
		KeyBurnAlertHours:      formatBurnHours(hours),
		KeyBurnDays:            strconv.FormatFloat(hours[len(hours)-1]/24, 'f', -1, 64),
		KeyFailStreak:          strconv.Itoa(v.FailStreak),
		KeyAlertCooldown:       strconv.Itoa(v.AlertCooldown),
		KeyNotifyRecover:       strconv.FormatBool(v.NotifyRecover),
		KeyRecoverBandPct:      strconv.Itoa(v.RecoverBandPct),
		KeyRecoverConfirm:      strconv.Itoa(v.RecoverConfirm),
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

// parseBurnHours accepts a comma/space separated list of hour thresholds. It
// keeps only positive finite values, drops duplicates, sorts descending and
// caps the list so a hand-edited row cannot create an unbounded number of
// alert rules. An unusable value falls back to the supplied defaults.
func parseBurnHours(raw string, fallback []float64) []float64 {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '\t' || r == '\n'
	})
	out := make([]float64, 0, len(fields))
	seen := make(map[string]bool, len(fields))
	for _, f := range fields {
		v, err := strconv.ParseFloat(strings.TrimSpace(f), 64)
		if err != nil || !(v > 0) || v > 87600 {
			continue
		}
		key := strconv.FormatFloat(v, 'f', -1, 64)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, v)
	}
	if len(out) == 0 {
		return append([]float64(nil), fallback...)
	}
	return normalizeBurnHours(out)
}

// normalizeBurnHours sorts descending, removes duplicates and caps the list.
func normalizeBurnHours(in []float64) []float64 {
	out := make([]float64, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, v := range in {
		if !(v > 0) || v > 87600 {
			continue
		}
		key := strconv.FormatFloat(v, 'f', -1, 64)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, v)
	}
	sort.Sort(sort.Reverse(sort.Float64Slice(out)))
	if len(out) > 20 {
		out = out[:20]
	}
	return out
}

func formatBurnHours(in []float64) string {
	parts := make([]string, 0, len(in))
	for _, v := range in {
		parts = append(parts, strconv.FormatFloat(v, 'f', -1, 64))
	}
	return strings.Join(parts, ",")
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
	burnOK := false
	for _, f := range strings.FieldsFunc(raw[KeyBurnAlertHours], func(r rune) bool {
		return r == ',' || r == ';' || r == ' ' || r == '	' || r == '\n'
	}) {
		if v, err := strconv.ParseFloat(strings.TrimSpace(f), 64); err == nil && v > 0 && v <= 87600 {
			burnOK = true
			break
		}
	}
	check(KeyBurnAlertHours, burnOK)
	check(KeyFailStreak, inRange(1, 100)(atoi(raw[KeyFailStreak], 0)))
	check(KeyAlertCooldown, inRange(60, 604800)(atoi(raw[KeyAlertCooldown], 0)))
	check(KeyRecoverBandPct, inRange(0, 50)(atoi(raw[KeyRecoverBandPct], -1)))
	check(KeyRecoverConfirm, inRange(1, 10)(atoi(raw[KeyRecoverConfirm], 0)))
	retention := atoi(raw[KeyRetentionDays], 0)
	check(KeyRetentionDays, inRange(1, 3650)(retention))
	check(KeyRetentionHourlyDays, inRange(retention, 36500)(atoi(raw[KeyRetentionHourlyDays], 0)))
	check(KeyHTTPTimeout, inRange(3, 120)(atoi(raw[KeyHTTPTimeout], 0)))
	return out
}
