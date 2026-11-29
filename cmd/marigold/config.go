package main

import (
	"log/slog"
	"time"

	"marigold/internal/obs"
)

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
	panic("harness:stub phase-00")
}

// ConfigError reports one environment variable that LoadConfig rejected. It
// carries the name of the variable and a constant reason, never the rejected value.
type ConfigError struct {
	Var    string // the variable, for example "MARIGOLD_LOG_LEVEL"
	Reason string // what the variable accepts: a constant text, the same for every rejected value
}

// Error returns "config: " + e.Var + ": " + e.Reason.
func (e *ConfigError) Error() string {
	panic("harness:stub phase-00")
}
