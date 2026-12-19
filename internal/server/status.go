package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/Love-AronaPlana/quotascan/internal/provider"
)

// statusPath is the read-only page opened from a notification. It requires a
// signed-in session, so a forwarded message never exposes balances.
const statusPath = "/status"

// statusSnapshot is one account as shown on the status page. It carries no
// credential, no endpoint and no error detail from upstream.
type statusSnapshot struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Provider     string   `json:"provider"`
	Host         string   `json:"host"`
	Enabled      bool     `json:"enabled"`
	Kind         string   `json:"kind"`
	RemainingUSD *float64 `json:"remaining_usd"`
	RemainingCNY *float64 `json:"remaining_cny"`
	UsedUSD      *float64 `json:"used_usd"`
	CNYRate      *float64 `json:"cny_rate"`
	SnapshotAt   *int64   `json:"snapshot_at"`
	SnapshotOK   bool     `json:"snapshot_ok"`
	HasProblem   bool     `json:"has_problem"`
}

// statusData is the whole payload of the page. It is served both inside the
// HTML and as JSON for the periodic refresh.
type statusData struct {
	SiteTitle     string           `json:"site_title"`
	DisplayCur    string           `json:"display_currency"`
	UpdatedAt     int64            `json:"updated_at"`
	TotalUSD      float64          `json:"total_usd"`
	TotalCNY      float64          `json:"total_cny"`
	WalletCount   int              `json:"wallet_count"`
	AccountCount  int              `json:"account_count"`
	FiringAlerts  int              `json:"firing_alerts"`
	Alerts        []statusAlert    `json:"alerts"`
	Accounts      []statusSnapshot `json:"accounts"`
	RefreshSecond int              `json:"refresh_seconds"`
}

// statusAlert is one firing alert. The message is the text the collector
// already stores, which never contains a credential.
type statusAlert struct {
	AccountName string `json:"account_name"`
	Rule        string `json:"rule"`
	Message     string `json:"message"`
	StartedAt   int64  `json:"started_at"`
}

// statusDataFor builds the payload. Only accounts that are enabled and have
// a snapshot are included: a paused account has no current balance.
func (s *Server) statusDataFor() (statusData, error) {
	settings, err := s.st.LoadSettings()
	if err != nil {
		return statusData{}, err
	}
	accounts, err := s.st.ListAccounts()
	if err != nil {
		return statusData{}, err
	}
	out := statusData{
		SiteTitle:     settings.SiteTitle,
		DisplayCur:    settings.DisplayCurrency,
		UpdatedAt:     time.Now().Unix(),
		RefreshSecond: 10,
	}
	for _, a := range accounts {
		if !a.Enabled {
			continue
		}
		out.AccountCount++
		if a.RemainingUSD != nil && a.Kind == provider.KindWallet {
			out.TotalUSD += *a.RemainingUSD
			out.WalletCount++
		}
		if a.RemainingCNY != nil && a.Kind == provider.KindWallet {
			out.TotalCNY += *a.RemainingCNY
		}
		out.Accounts = append(out.Accounts, statusSnapshot{
			ID:           a.ID,
			Name:         a.Name,
			Provider:     a.Provider,
			Host:         provider.Host(a.BaseURL),
			Enabled:      a.Enabled,
			Kind:         a.Kind,
			RemainingUSD: a.RemainingUSD,
			RemainingCNY: a.RemainingCNY,
			UsedUSD:      a.UsedUSD,
			CNYRate:      a.CNYRate,
			SnapshotAt:   a.SnapshotAt,
			SnapshotOK:   a.SnapshotOK,
			HasProblem:   a.SnapshotAt == nil || !a.SnapshotOK,
		})
	}
	if out.Accounts == nil {
		out.Accounts = []statusSnapshot{}
	}
	alerts, err := s.st.ListAlerts(true)
	if err != nil {
		return statusData{}, err
	}
	for _, al := range alerts {
		out.Alerts = append(out.Alerts, statusAlert{
			AccountName: al.AccountName, Rule: al.Rule, Message: al.Message,
			StartedAt: al.StartedAt,
		})
	}
	if out.Alerts == nil {
		out.Alerts = []statusAlert{}
	}
	out.FiringAlerts = len(out.Alerts)
	return out, nil
}

// handleStatusPage serves the read-only page. It is behind requireAuth, so
// an anonymous visitor cannot open it.
func (s *Server) handleStatusPage(w http.ResponseWriter, r *http.Request) {
	settings, _ := s.st.LoadSettings()
	data := s.appData(r, "status", "实时状态", nil)
	data["SiteTitle"] = settings.SiteTitle
	s.render(w, r, "app", data)
}

// apiStatus serves the same data as JSON for the periodic refresh. It is
// behind requireAuth as well.
func (s *Server) apiStatus(w http.ResponseWriter, r *http.Request) {
	data, err := s.statusDataFor()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "读取状态失败")
		return
	}
	writeJSON(w, http.StatusOK, data)
}

// StatusLink is only produced when a public URL is configured: a phone must
// be able to reach it. Opening it still requires signing in.
func (s *Server) StatusLink() string {
	if s.cfg.PublicURL == "" {
		return ""
	}
	return strings.TrimRight(s.cfg.PublicURL, "/") + statusPath
}
