// Package config loads runtime configuration from environment variables and
// mounted secret files.
package config

import (
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/caarlos0/env/v11"
)

type Config struct {
	ListenAddr  string `env:"LISTEN_ADDR" envDefault:":8080"`
	MetricsAddr string `env:"METRICS_ADDR" envDefault:":9090"`
	PublicURL   string `env:"PUBLIC_URL" envDefault:""`
	LogLevel    string `env:"LOG_LEVEL" envDefault:"info"`
	// Header holding the real client IP (e.g. X-Forwarded-For set by Traefik,
	// or CF-Connecting-IP behind Cloudflare). For X-Forwarded-For the
	// right-most entry (added by the closest proxy) is used.
	ClientIPHeader string `env:"CLIENT_IP_HEADER" envDefault:"X-Forwarded-For"`

	// Database. DATABASE_URL wins when set; otherwise the DSN is built from the
	// discrete DB_* variables, so moving PostgreSQL to another VM only needs
	// DB_HOST (and friends) changed in the Deployment.
	DatabaseURL      string `env:"DATABASE_URL"`
	DatabaseURLFile  string `env:"DATABASE_URL_FILE"`
	DBHost           string `env:"DB_HOST" envDefault:"localhost"`
	DBPort           int    `env:"DB_PORT" envDefault:"5432"`
	DBName           string `env:"DB_NAME" envDefault:"devconsole"`
	DBUser           string `env:"DB_USER" envDefault:"devconsole"`
	DBPassword       string `env:"DB_PASSWORD"`
	DBPasswordFile   string `env:"DB_PASSWORD_FILE"`
	DBSSLMode        string `env:"DB_SSLMODE" envDefault:"require"`
	DBSSLRootCert    string `env:"DB_SSLROOTCERT"`
	DBMaxConns       int32  `env:"DB_MAX_CONNS" envDefault:"10"`
	DBConnectTimeout int    `env:"DB_CONNECT_TIMEOUT" envDefault:"10"`

	RedisURL     string `env:"REDIS_URL"`
	RedisURLFile string `env:"REDIS_URL_FILE"`

	KEKFile        string `env:"KEK_FILE" envDefault:"/etc/devconsole/kek/keys.json"`
	SessionKeyFile string `env:"SESSION_KEY_FILE" envDefault:"/etc/devconsole/session/key"`

	CookieSecure     bool          `env:"COOKIE_SECURE" envDefault:"true"`
	SessionIdle      time.Duration `env:"SESSION_IDLE_TIMEOUT" envDefault:"30m"`
	SessionAbsolute  time.Duration `env:"SESSION_ABSOLUTE_TIMEOUT" envDefault:"8h"`
	TrustedDeviceTTL time.Duration `env:"TRUSTED_DEVICE_TTL" envDefault:"720h"`
	TOTPIssuer       string        `env:"TOTP_ISSUER" envDefault:"Dev Console"`

	JenkinsURL          string        `env:"JENKINS_URL"`
	JenkinsUser         string        `env:"JENKINS_USER"`
	JenkinsAPIToken     string        `env:"JENKINS_API_TOKEN"`
	JenkinsAPITokenFile string        `env:"JENKINS_API_TOKEN_FILE" envDefault:"/etc/devconsole/jenkins/token"`
	JenkinsCAFile       string        `env:"JENKINS_CA_FILE"`
	JenkinsCacheTTL     time.Duration `env:"JENKINS_CACHE_TTL" envDefault:"12s"`

	ExecIdleTimeout   time.Duration `env:"EXEC_IDLE_TIMEOUT" envDefault:"15m"`
	ExecMaxDuration   time.Duration `env:"EXEC_MAX_DURATION" envDefault:"2h"`
	ExecMaxPerUser    int           `env:"EXEC_MAX_PER_USER" envDefault:"3"`
	LogsMaxPerUser    int           `env:"LOGS_MAX_STREAMS_PER_USER" envDefault:"5"`
	ExecBlockCommands []string      `env:"EXEC_BLOCK_COMMANDS_PRODUCTION" envSeparator:"," envDefault:"rm -rf /,mkfs,shutdown,reboot"`
}

func Load() (*Config, error) {
	var c Config
	if err := env.Parse(&c); err != nil {
		return nil, err
	}
	var err error
	if c.DatabaseURL == "" && c.DatabaseURLFile != "" {
		if c.DatabaseURL, err = readSecret(c.DatabaseURLFile); err != nil {
			return nil, fmt.Errorf("DATABASE_URL_FILE: %w", err)
		}
	}
	if c.DBPassword == "" && c.DBPasswordFile != "" {
		if c.DBPassword, err = readSecret(c.DBPasswordFile); err != nil {
			return nil, fmt.Errorf("DB_PASSWORD_FILE: %w", err)
		}
	}
	if c.RedisURL == "" && c.RedisURLFile != "" {
		if c.RedisURL, err = readSecret(c.RedisURLFile); err != nil {
			return nil, fmt.Errorf("REDIS_URL_FILE: %w", err)
		}
	}
	if c.JenkinsAPIToken == "" && c.JenkinsURL != "" && c.JenkinsAPITokenFile != "" {
		if c.JenkinsAPIToken, err = readSecret(c.JenkinsAPITokenFile); err != nil {
			return nil, fmt.Errorf("JENKINS_API_TOKEN_FILE: %w", err)
		}
	}
	return &c, nil
}

// DSN returns the PostgreSQL connection string.
func (c *Config) DSN() string {
	if c.DatabaseURL != "" {
		return c.DatabaseURL
	}
	u := url.URL{
		Scheme: "postgres",
		User:   url.UserPassword(c.DBUser, c.DBPassword),
		Host:   fmt.Sprintf("%s:%d", c.DBHost, c.DBPort),
		Path:   "/" + c.DBName,
	}
	q := url.Values{}
	q.Set("sslmode", c.DBSSLMode)
	if c.DBSSLRootCert != "" {
		q.Set("sslrootcert", c.DBSSLRootCert)
	}
	q.Set("connect_timeout", fmt.Sprint(c.DBConnectTimeout))
	q.Set("application_name", "devconsole")
	u.RawQuery = q.Encode()
	return u.String()
}

// DBTarget is a password-free description of the database for logs.
func (c *Config) DBTarget() string {
	if c.DatabaseURL != "" {
		if u, err := url.Parse(c.DatabaseURL); err == nil {
			return u.Host + u.Path
		}
		return "(DATABASE_URL)"
	}
	return fmt.Sprintf("%s:%d/%s sslmode=%s", c.DBHost, c.DBPort, c.DBName, c.DBSSLMode)
}

func readSecret(path string) (string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(b)), nil
}

// ReadFileOptional returns the trimmed content of a file, or "" if it does not exist.
func ReadFileOptional(path string) (string, error) {
	s, err := readSecret(path)
	if os.IsNotExist(err) {
		return "", nil
	}
	return s, err
}
