package main

import (
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/url"
	"strconv"
	"time"

	"marigold/internal/obs"
)

// The environment variables of LoadConfig, in the order in which it reports them.
const (
	envAddr          = "MARIGOLD_ADDR"
	envDatabaseURL   = "MARIGOLD_DATABASE_URL"
	envBlobDir       = "MARIGOLD_BLOB_DIR"
	envLogLevel      = "MARIGOLD_LOG_LEVEL"
	envLogFormat     = "MARIGOLD_LOG_FORMAT"
	envFactKey       = "MARIGOLD_FACT_KEY"
	envShutdownGrace = "MARIGOLD_SHUTDOWN_GRACE"
)

// factKeyLen is the length in bytes of the key that MARIGOLD_FACT_KEY encodes.
const factKeyLen = 32

// Config is the configuration of one marigold process, read from the environment.
type Config struct {
	Addr          string        // MARIGOLD_ADDR, default ":8080"
	DatabaseURL   obs.Secret    // MARIGOLD_DATABASE_URL
	BlobDir       string        // MARIGOLD_BLOB_DIR, default ".data/blobs"
	LogLevel      slog.Level    // MARIGOLD_LOG_LEVEL: debug|info|warn|error, default info
	LogFormat     string        // MARIGOLD_LOG_FORMAT: json|text, default json
	FactKey       obs.Secret    // MARIGOLD_FACT_KEY: base64 of exactly 32 bytes
	ShutdownGrace time.Duration // MARIGOLD_SHUTDOWN_GRACE, default 20s
}

// LoadConfig reads the seven MARIGOLD_* variables through getenv, validates all of
// them and returns either the configuration or one errors.Join error holding a
// *ConfigError for every invalid variable. It never echoes a value.
//
// An empty variable takes its default. On error the returned Config is the zero
// value.
func LoadConfig(getenv func(string) string) (Config, error) {
	cfg := Config{
		Addr:          ":8080",
		BlobDir:       ".data/blobs",
		LogLevel:      slog.LevelInfo,
		LogFormat:     "json",
		ShutdownGrace: 20 * time.Second,
	}
	// The errors of net, net/url, strconv, encoding/base64 and time quote
	// their input, so none of them is kept: a rejected variable is reported
	// by its name and a constant reason.
	var errs []error
	reject := func(name, reason string) {
		errs = append(errs, &ConfigError{Var: name, Reason: reason})
	}

	if v := getenv(envAddr); v != "" {
		if validAddr(v) {
			cfg.Addr = v
		} else {
			reject(envAddr, "must be host:port with a port from 0 to 65535")
		}
	}
	if v := getenv(envDatabaseURL); v != "" {
		if validDatabaseURL(v) {
			cfg.DatabaseURL = obs.Secret(v)
		} else {
			reject(envDatabaseURL, "must be a postgres:// or postgresql:// URL")
		}
	}
	if v := getenv(envBlobDir); v != "" {
		cfg.BlobDir = v
	}
	switch getenv(envLogLevel) {
	case "": // unset: the default stands
	case "debug":
		cfg.LogLevel = slog.LevelDebug
	case "info":
		cfg.LogLevel = slog.LevelInfo
	case "warn":
		cfg.LogLevel = slog.LevelWarn
	case "error":
		cfg.LogLevel = slog.LevelError
	default:
		reject(envLogLevel, "must be one of debug, info, warn, error")
	}
	switch v := getenv(envLogFormat); v {
	case "": // unset: the default stands
	case "json", "text":
		cfg.LogFormat = v
	default:
		reject(envLogFormat, "must be json or text")
	}
	if v := getenv(envFactKey); v != "" {
		if key, err := base64.StdEncoding.DecodeString(v); err == nil && len(key) == factKeyLen {
			cfg.FactKey = obs.Secret(v)
		} else {
			reject(envFactKey, "must be the standard base64 encoding of exactly 32 bytes")
		}
	}
	if v := getenv(envShutdownGrace); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			cfg.ShutdownGrace = d
		} else {
			reject(envShutdownGrace, "must be a positive duration")
		}
	}

	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return cfg, nil
}

// validAddr reports whether v is host:port with a decimal port from 0 to
// 65535. The host is not checked.
func validAddr(v string) bool {
	_, port, err := net.SplitHostPort(v)
	if err != nil {
		return false
	}
	_, err = strconv.ParseUint(port, 10, 16)
	return err == nil
}

// validDatabaseURL reports whether v is a URL with the scheme postgres or
// postgresql. url.Parse reports the scheme in lower case.
func validDatabaseURL(v string) bool {
	u, err := url.Parse(v)
	return err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql")
}

// ConfigError reports one environment variable that LoadConfig rejected. It
// carries the name of the variable and a constant reason, never the rejected value.
type ConfigError struct {
	Var    string // the variable, for example "MARIGOLD_LOG_LEVEL"
	Reason string // what the variable accepts: a constant text, the same for every rejected value
}

// Error returns "config: " + e.Var + ": " + e.Reason.
func (e *ConfigError) Error() string {
	return "config: " + e.Var + ": " + e.Reason
}
