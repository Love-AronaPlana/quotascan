// Command quotascan runs the balance scanner: a scheduler, the dashboard and
// the JSON API in one binary.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/Love-AronaPlana/quotascan/internal/auth"
	"github.com/Love-AronaPlana/quotascan/internal/collector"
	"github.com/Love-AronaPlana/quotascan/internal/config"
	"github.com/Love-AronaPlana/quotascan/internal/events"
	"github.com/Love-AronaPlana/quotascan/internal/secretbox"
	"github.com/Love-AronaPlana/quotascan/internal/server"
	"github.com/Love-AronaPlana/quotascan/internal/store"
)

// version is overridden at build time with -ldflags "-X main.version=…".
var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "quotascan:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	level := slog.LevelInfo
	if cfg.Debug {
		level = slog.LevelDebug
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: level}))
	slog.SetDefault(log)

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("create data dir: %w", err)
	}
	key, generated, err := loadMasterKey(cfg)
	if err != nil {
		return err
	}
	box, err := secretbox.New(key)
	if err != nil {
		return err
	}

	st, err := store.Open(cfg.DBPath(), box)
	if err != nil {
		return err
	}
	defer st.Close()

	hub := events.NewHub(32)
	col := collector.New(st, hub, log, cfg.UserAgent, cfg.PublicURL, cfg.AllowPrivateUpstream)
	// In a container every request arrives from the bridge network, so the
	// first administrator cannot be created from loopback. Print a one-time
	// token for the setup page when the operator did not configure one.
	if n, err := st.UserCount(); err == nil && n == 0 && cfg.SetupToken == "" && cfg.AdminPassword == "" {
		token, err := auth.NewToken()
		if err != nil {
			return err
		}
		cfg.SetupToken = token
		log.Warn("首次运行：打开 /setup 创建管理员，初始化令牌为 " + token + "（仅本次运行有效）")
	}
	srv, err := server.New(cfg, st, col, hub, log, version)
	if err != nil {
		return err
	}
	// Alert messages carry the read-only status page, which still requires a
	// signed-in session.
	col.SetStatusLink(srv.StatusLink())

	// An administrator can be created from the environment on first run.
	if cfg.AdminPassword != "" {
		hash, err := auth.HashPassword(cfg.AdminPassword)
		if err != nil {
			return fmt.Errorf("QUOTASCAN_ADMIN_PASSWORD: %w", err)
		}
		created, err := st.CreateFirstUser(cfg.AdminUsername, hash)
		switch {
		case err == nil:
			log.Info("administrator created from environment", "username", created.Username)
			srv, err = server.New(cfg, st, col, hub, log, version)
			if err != nil {
				return err
			}
		case errors.Is(err, store.ErrAlreadyInitialized):
			// A user already exists, nothing to do.
		default:
			return fmt.Errorf("create administrator: %w", err)
		}
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// A restart after a long stop must not leave expired sessions valid for
	// hours, and stale rows from a previous run are dropped right away.
	if err := st.DeleteExpiredSessions(); err != nil {
		log.Warn("prune expired sessions", "err", err)
	}
	col.Prune()
	srv.Prune()

	go col.Run(ctx)
	go func() {
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				col.Prune()
				srv.Prune()
				_ = st.DeleteExpiredSessions()
			}
		}
	}()

	httpSrv := &http.Server{
		Addr:              cfg.Addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0, // the event stream is long-lived
		IdleTimeout:       60 * time.Second,
	}

	logStartup(log, cfg, key, generated, st, srv)

	errCh := make(chan error, 1)
	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return fmt.Errorf("listen on %s: %w", cfg.Addr, err)
	case <-ctx.Done():
		log.Info("shutting down")
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return httpSrv.Shutdown(shutdownCtx)
}

// loadMasterKey returns the master key, generating and saving one when the
// environment does not provide it.
func loadMasterKey(cfg *config.Config) ([]byte, bool, error) {
	if cfg.MasterKey != "" {
		key, err := secretbox.ParseKey(cfg.MasterKey)
		if err != nil {
			return nil, false, fmt.Errorf("QUOTASCAN_MASTER_KEY: %w", err)
		}
		return key, false, nil
	}
	path := cfg.KeyPath()
	if data, err := os.ReadFile(path); err == nil {
		key, err := secretbox.ParseKey(string(data))
		if err != nil {
			return nil, false, fmt.Errorf("%s: %w", path, err)
		}
		return key, false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, false, fmt.Errorf("read %s: %w", path, err)
	}
	key, err := secretbox.GenerateKey()
	if err != nil {
		return nil, false, err
	}
	// Create with owner-only permissions and refuse to overwrite a key that
	// another process wrote in the meantime.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		if errors.Is(err, os.ErrExist) {
			data, readErr := os.ReadFile(path)
			if readErr != nil {
				return nil, false, readErr
			}
			key, parseErr := secretbox.ParseKey(string(data))
			return key, false, parseErr
		}
		return nil, false, fmt.Errorf("create %s: %w", path, err)
	}
	defer f.Close()
	if _, err := f.WriteString(secretbox.EncodeKey(key) + "\n"); err != nil {
		return nil, false, fmt.Errorf("write %s: %w", path, err)
	}
	return key, true, nil
}

func logStartup(log *slog.Logger, cfg *config.Config, key []byte, generated bool, st *store.Store, srv *server.Server) {
	accounts, _ := st.AccountCount()
	users, _ := st.UserCount()
	log.Info("QuotaScan started",
		"version", version,
		"addr", cfg.Addr,
		"data_dir", cfg.DataDir,
		"accounts", accounts,
		"users", users,
		"master_key", secretbox.Fingerprint(key),
	)
	if generated {
		log.Warn("已生成新的主密钥并保存到 " + cfg.KeyPath() +
			"，请备份。丢失它会导致所有已保存的凭据无法解密")
	}
	if strings.HasPrefix(cfg.Addr, "0.0.0.0") || strings.HasPrefix(cfg.Addr, ":") {
		log.Warn("正在监听所有网卡，建议在前面加一层反向代理并启用 HTTPS")
		if !cfg.TrustProxy || len(cfg.TrustedProxies) == 0 {
			// Without TRUST_PROXY the server cannot tell an HTTPS request
			// from a plain one, so cookies lose the Secure flag and no HSTS
			// is sent. That is safe only on a trusted network.
			log.Warn("未配置可信代理且监听所有网卡：会话 Cookie 不会带 Secure，也不会发送 HSTS；" +
				"由反向代理终止 TLS 时请设置 QUOTASCAN_TRUST_PROXY=true 和 QUOTASCAN_TRUSTED_PROXIES")
		}
	}
	if cfg.AllowPrivateUpstream {
		log.Warn("QUOTASCAN_ALLOW_PRIVATE_UPSTREAM=true：允许抓取本机与内网地址，SSRF 防护已关闭")
	}
	if srv.FirstRun() {
		if cfg.SetupToken != "" {
			log.Info("首次运行：打开 /setup，用启动日志里的初始化令牌创建管理员")
		} else {
			log.Warn("首次运行：请在本机打开 /setup 创建管理员")
		}
	}
}
