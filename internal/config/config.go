// Package config loads the process-level settings that cannot be changed at
// runtime. Everything the dashboard can edit lives in the database instead.
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Config holds environment-provided settings.
type Config struct {
	// Addr is the listen address, for example "127.0.0.1:8080".
	Addr string
	// DataDir holds the SQLite database and, when no master key is provided,
	// the generated key file.
	DataDir string
	// MasterKey encrypts every stored credential. Empty means generate one
	// and keep it in DataDir.
	MasterKey string
	// AdminUsername and AdminPassword bootstrap the first administrator when
	// the database has no user yet.
	AdminUsername string
	AdminPassword string
	// SetupToken authorizes creating the first administrator from a
	// non-loopback address. Empty means remote setup is refused.
	SetupToken string
	// TrustProxy makes the server read the client IP and the original scheme
	// from forwarding headers, but only for requests that arrive from one of
	// TrustedProxies.
	TrustProxy bool
	// TrustedProxies lists the addresses or CIDR blocks of the reverse
	// proxies in front of the server. A forwarding header is only believed
	// when the request arrived from one of them, so a client cannot forge
	// X-Forwarded-For to change its address or claim HTTPS.
	TrustedProxies []*net.IPNet
	// CookieSecure is "auto", "true" or "false".
	CookieSecure string
	// PublicURL is the externally reachable base URL, used in notifications.
	PublicURL string
	// UserAgent is sent to upstream sites.
	UserAgent string
	// AllowPrivateUpstream permits account and channel URLs that point at
	// the machine itself or at a private network. Off by default: such a URL
	// turns the dashboard into a reader for internal services.
	AllowPrivateUpstream bool
	// Debug enables verbose logging.
	Debug bool
}

const defaultUserAgent = "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 " +
	"(KHTML, like Gecko) Chrome/126.0.0.0 Safari/537.36 QuotaScan/1.0"

// Load reads the configuration from the environment.
func Load() (*Config, error) {
	c := &Config{
		Addr:                 env("QUOTASCAN_ADDR", "127.0.0.1:8080"),
		DataDir:              env("QUOTASCAN_DATA_DIR", "./data"),
		MasterKey:            strings.TrimSpace(os.Getenv("QUOTASCAN_MASTER_KEY")),
		AdminUsername:        env("QUOTASCAN_ADMIN_USERNAME", "admin"),
		AdminPassword:        os.Getenv("QUOTASCAN_ADMIN_PASSWORD"),
		SetupToken:           strings.TrimSpace(os.Getenv("QUOTASCAN_SETUP_TOKEN")),
		TrustProxy:           envBool("QUOTASCAN_TRUST_PROXY", false),
		CookieSecure:         strings.ToLower(env("QUOTASCAN_COOKIE_SECURE", "auto")),
		PublicURL:            strings.TrimRight(strings.TrimSpace(os.Getenv("QUOTASCAN_PUBLIC_URL")), "/"),
		UserAgent:            env("QUOTASCAN_USER_AGENT", defaultUserAgent),
		AllowPrivateUpstream: envBool("QUOTASCAN_ALLOW_PRIVATE_UPSTREAM", false),
		Debug:                envBool("QUOTASCAN_DEBUG", false),
	}
	switch c.CookieSecure {
	case "auto", "true", "false":
	default:
		return nil, fmt.Errorf("QUOTASCAN_COOKIE_SECURE must be auto, true or false, got %q", c.CookieSecure)
	}
	nets, err := parseCIDRs(env("QUOTASCAN_TRUSTED_PROXIES", ""))
	if err != nil {
		return nil, fmt.Errorf("QUOTASCAN_TRUSTED_PROXIES: %w", err)
	}
	c.TrustedProxies = nets
	abs, err := filepath.Abs(c.DataDir)
	if err != nil {
		return nil, fmt.Errorf("resolve QUOTASCAN_DATA_DIR: %w", err)
	}
	c.DataDir = abs
	return c, nil
}

// DBPath returns the SQLite database path.
func (c *Config) DBPath() string {
	return filepath.Join(c.DataDir, "quotascan.db")
}

// KeyPath returns the generated master key path.
func (c *Config) KeyPath() string {
	return filepath.Join(c.DataDir, "master.key")
}

func env(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envBool(key string, fallback bool) bool {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return b
}

// parseCIDRs turns a comma or space separated list of addresses and CIDR
// blocks into networks. A bare address becomes a single-host network.
func parseCIDRs(list string) ([]*net.IPNet, error) {
	var out []*net.IPNet
	for _, item := range strings.FieldsFunc(list, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n'
	}) {
		item = strings.TrimSpace(item)
		if item == "" {
			continue
		}
		if strings.Contains(item, "/") {
			_, n, err := net.ParseCIDR(item)
			if err != nil {
				return nil, fmt.Errorf("invalid CIDR %q", item)
			}
			out = append(out, n)
			continue
		}
		ip := net.ParseIP(item)
		if ip == nil {
			return nil, fmt.Errorf("invalid address %q", item)
		}
		bits := 32
		if ip.To4() == nil {
			bits = 128
		}
		out = append(out, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
	}
	return out, nil
}
