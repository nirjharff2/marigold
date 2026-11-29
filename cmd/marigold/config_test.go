package main

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The seven variables of this phase.
const (
	testVarAddr          = "MARIGOLD_ADDR"
	testVarDatabaseURL   = "MARIGOLD_DATABASE_URL"
	testVarBlobDir       = "MARIGOLD_BLOB_DIR"
	testVarLogLevel      = "MARIGOLD_LOG_LEVEL"
	testVarLogFormat     = "MARIGOLD_LOG_FORMAT"
	testVarFactKey       = "MARIGOLD_FACT_KEY"
	testVarShutdownGrace = "MARIGOLD_SHUTDOWN_GRACE"
)

// testConfigVars lists the variables in the order of the contract's table,
// which is the order in which LoadConfig reports them.
var testConfigVars = []string{
	testVarAddr,
	testVarDatabaseURL,
	testVarBlobDir,
	testVarLogLevel,
	testVarLogFormat,
	testVarFactKey,
	testVarShutdownGrace,
}

// testConfigReasons holds the constant Reason of each variable that can be
// rejected. MARIGOLD_BLOB_DIR accepts every value and has none.
var testConfigReasons = map[string]string{
	testVarAddr:          "must be host:port with a port from 0 to 65535",
	testVarDatabaseURL:   "must be a postgres:// or postgresql:// URL",
	testVarLogLevel:      "must be one of debug, info, warn, error",
	testVarLogFormat:     "must be json or text",
	testVarFactKey:       "must be the standard base64 encoding of exactly 32 bytes",
	testVarShutdownGrace: "must be a positive duration",
}

// testConfigErrorText returns the text of the error of LoadConfig when exactly
// the given variables, listed in table order, are invalid.
func testConfigErrorText(invalid ...string) string {
	lines := make([]string, len(invalid))
	for i, name := range invalid {
		lines[i] = "config: " + name + ": " + testConfigReasons[name]
	}
	return strings.Join(lines, "\n")
}

// testConfigFields holds the expected values of the seven fields of this
// phase. Tests compare field by field and never a whole Config: later phases
// may add fields to it.
type testConfigFields struct {
	addr          string
	databaseURL   string
	blobDir       string
	logLevel      slog.Level
	logFormat     string
	factKey       string
	shutdownGrace time.Duration
}

// testConfigDefaults returns the documented defaults.
func testConfigDefaults() testConfigFields {
	return testConfigFields{
		addr:          ":8080",
		databaseURL:   "",
		blobDir:       ".data/blobs",
		logLevel:      slog.LevelInfo,
		logFormat:     "json",
		factKey:       "",
		shutdownGrace: 20 * time.Second,
	}
}

// testCheckConfig compares the seven fields of cfg with want, one by one.
func testCheckConfig(t *testing.T, cfg Config, want testConfigFields) {
	t.Helper()
	if cfg.Addr != want.addr {
		t.Errorf("Addr = %q, want %q", cfg.Addr, want.addr)
	}
	if got := cfg.DatabaseURL.Reveal(); got != want.databaseURL {
		t.Errorf("DatabaseURL.Reveal() = %q, want %q", got, want.databaseURL)
	}
	if cfg.BlobDir != want.blobDir {
		t.Errorf("BlobDir = %q, want %q", cfg.BlobDir, want.blobDir)
	}
	if cfg.LogLevel != want.logLevel {
		t.Errorf("LogLevel = %v, want %v", cfg.LogLevel, want.logLevel)
	}
	if cfg.LogFormat != want.logFormat {
		t.Errorf("LogFormat = %q, want %q", cfg.LogFormat, want.logFormat)
	}
	if got := cfg.FactKey.Reveal(); got != want.factKey {
		t.Errorf("FactKey.Reveal() = %q, want %q", got, want.factKey)
	}
	if cfg.ShutdownGrace != want.shutdownGrace {
		t.Errorf("ShutdownGrace = %v, want %v", cfg.ShutdownGrace, want.shutdownGrace)
	}
}

// testCheckConfigError asserts that cfg and err are what LoadConfig returns
// when exactly the variables of invalid, given in table order, were rejected:
// the zero Config and an errors.Join of one *ConfigError per variable, whose
// text is built from the constant reasons alone.
func testCheckConfigError(t *testing.T, cfg Config, err error, invalid ...string) {
	t.Helper()
	if err == nil {
		t.Fatalf("LoadConfig returned a nil error, want one that rejects %q", invalid)
	}
	if !reflect.ValueOf(cfg).IsZero() {
		t.Errorf("LoadConfig returned an error together with a Config that is not the zero value: %+v", cfg)
	}
	joined, ok := err.(interface{ Unwrap() []error })
	if !ok {
		t.Fatalf("the error of LoadConfig is a %T without the method Unwrap() []error, want the result of errors.Join", err)
	}
	parts := joined.Unwrap()
	if len(parts) != len(invalid) {
		t.Fatalf("the error of LoadConfig holds %d errors, want %d for %q:\n%v", len(parts), len(invalid), invalid, err)
	}
	for i, part := range parts {
		ce, ok := part.(*ConfigError)
		if !ok {
			t.Errorf("error %d is a %T, want a *ConfigError", i, part)
			continue
		}
		if ce.Var != invalid[i] {
			t.Errorf("error %d names %q, want %q (table order)", i, ce.Var, invalid[i])
		}
		if want := testConfigReasons[invalid[i]]; ce.Reason != want {
			t.Errorf("error %d has the reason %q, want the constant %q", i, ce.Reason, want)
		}
	}
	if got, want := err.Error(), testConfigErrorText(invalid...); got != want {
		t.Errorf("error text = %q, want %q", got, want)
	}
}

// testKeyBytes returns n bytes of a fixed pattern.
func testKeyBytes(n int) []byte {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte(i*7 + 3)
	}
	return b
}

// testConfigValue is one value of one variable.
type testConfigValue struct {
	name     string
	variable string
	value    string
}

// testInvalidConfigValues returns the boundary values that the validation
// table rejects.
func testInvalidConfigValues() []testConfigValue {
	std := base64.StdEncoding
	return []testConfigValue{
		{"addr that is only a port number", testVarAddr, "8080"},
		{"addr that is only a host", testVarAddr, "localhost"},
		{"addr with port 65536", testVarAddr, ":65536"},
		{"addr with a service name as port", testVarAddr, ":http"},
		{"addr with an empty port", testVarAddr, "localhost:"},
		{"addr with a negative port", testVarAddr, ":-1"},
		{"addr with a bracketed host and no port", testVarAddr, "[::1]"},
		{"addr with an unbracketed IPv6 host", testVarAddr, "::1:8080"},
		{"addr with a hexadecimal port", testVarAddr, ":0x50"},
		{"addr with a signed port", testVarAddr, ":+80"},
		{"addr with a trailing space", testVarAddr, ":8080 "},

		{"url with another scheme", testVarDatabaseURL, "mysql://u:p@h/db"},
		{"keyword/value connection string", testVarDatabaseURL, "host=localhost user=marigold"},
		{"url without a scheme", testVarDatabaseURL, "//marigold:hunter2-zz91@db/marigold"},
		{"url with a scheme that only starts with postgres", testVarDatabaseURL, "postgresqls://u:p@h/db"},
		{"postgres url that does not parse", testVarDatabaseURL, "postgres://marigold:hunter2-zz91@db:port/marigold"},
		{"postgres url after a space", testVarDatabaseURL, " postgres://u:p@h/db"},

		{"level in upper case", testVarLogLevel, "INFO"},
		{"level capitalised", testVarLogLevel, "Warn"},
		{"level spelled out", testVarLogLevel, "warning"},
		{"level slog does not have", testVarLogLevel, "trace"},
		{"level with an offset", testVarLogLevel, "info+1"},
		{"level with a leading space", testVarLogLevel, " info"},
		{"level as a number", testVarLogLevel, "0"},

		{"format in upper case", testVarLogFormat, "JSON"},
		{"format capitalised", testVarLogFormat, "Text"},
		{"unknown format", testVarLogFormat, "yaml"},
		{"format with a trailing space", testVarLogFormat, "text "},

		{"key of 31 bytes", testVarFactKey, std.EncodeToString(testKeyBytes(31))},
		{"key of 33 bytes", testVarFactKey, std.EncodeToString(testKeyBytes(33))},
		{"key of 16 bytes", testVarFactKey, std.EncodeToString(testKeyBytes(16))},
		{"key without padding", testVarFactKey, base64.RawStdEncoding.EncodeToString(testKeyBytes(32))},
		{"key in the URL alphabet", testVarFactKey, base64.URLEncoding.EncodeToString(bytes.Repeat([]byte{0xff}, 32))},
		{"key in hexadecimal", testVarFactKey, hex.EncodeToString(testKeyBytes(32))},
		{"key with a trailing space", testVarFactKey, std.EncodeToString(testKeyBytes(32)) + " "},
		{"key that is not base64", testVarFactKey, "not base64!"},

		{"zero duration", testVarShutdownGrace, "0s"},
		{"zero without a unit", testVarShutdownGrace, "0"},
		{"negative duration", testVarShutdownGrace, "-5s"},
		{"smallest negative duration", testVarShutdownGrace, "-1ns"},
		{"number without a unit", testVarShutdownGrace, "20"},
		{"unknown unit", testVarShutdownGrace, "1d"},
		{"duration with a leading space", testVarShutdownGrace, " 20s"},
		{"word", testVarShutdownGrace, "soon"},
	}
}

// testConfigAccepts reports whether the validation table of the contract
// accepts the non-empty value v of the variable. It restates the table with
// the standard library calls the table names.
func testConfigAccepts(variable, v string) bool {
	switch variable {
	case testVarAddr:
		_, port, err := net.SplitHostPort(v)
		if err != nil {
			return false
		}
		_, err = strconv.ParseUint(port, 10, 16)
		return err == nil
	case testVarDatabaseURL:
		u, err := url.Parse(v)
		return err == nil && (u.Scheme == "postgres" || u.Scheme == "postgresql")
	case testVarLogLevel:
		return v == "debug" || v == "info" || v == "warn" || v == "error"
	case testVarLogFormat:
		return v == "json" || v == "text"
	case testVarFactKey:
		key, err := base64.StdEncoding.DecodeString(v)
		return err == nil && len(key) == 32
	case testVarShutdownGrace:
		d, err := time.ParseDuration(v)
		return err == nil && d > 0
	}
	return true
}

// AC-00-2: with nothing set, LoadConfig returns a nil error and the documented
// default of every field.
func TestLoadConfigReturnsTheDefaultsWhenNothingIsSet(t *testing.T) {
	cfg, err := LoadConfig(testEnvEmpty)
	if err != nil {
		t.Fatalf("LoadConfig with an empty environment returned the error %v, want nil", err)
	}
	testCheckConfig(t, cfg, testConfigDefaults())
}

// AC-00-2: for several invalid variables LoadConfig returns the zero Config and
// one error that holds a *ConfigError for each of them in table order, names
// each variable and contains none of the values, not even those the standard
// library quotes in its own errors.
func TestLoadConfigReportsEveryInvalidVariableWithoutItsValue(t *testing.T) {
	shortKey := base64.StdEncoding.EncodeToString(testKeyBytes(31))
	tests := []struct {
		name    string
		env     map[string]string
		invalid []string // in table order
		secrets []string // further texts that must not reach the error
	}{
		{
			name: "every variable that can be rejected",
			env: map[string]string{
				testVarAddr:          "zz-loud-7f3a",
				testVarDatabaseURL:   "qq-loud-91c4",
				testVarBlobDir:       "kk-quiet-55e0",
				testVarLogLevel:      "vv-loud-2b8d",
				testVarLogFormat:     "xx-loud-c61e",
				testVarFactKey:       "ww-loud-0d47",
				testVarShutdownGrace: "jj-loud-a3f9",
			},
			invalid: []string{testVarAddr, testVarDatabaseURL, testVarLogLevel, testVarLogFormat, testVarFactKey, testVarShutdownGrace},
			secrets: []string{"kk-quiet-55e0"},
		},
		{
			name: "four invalid among three valid",
			env: map[string]string{
				testVarAddr:          "zz-loud-7f3a",
				testVarDatabaseURL:   "postgres://marigold:hunter2-zz91@db:5432/marigold",
				testVarBlobDir:       "/srv/marigold/blobs",
				testVarLogLevel:      "vv-loud-2b8d",
				testVarLogFormat:     "text",
				testVarFactKey:       "ww-loud-0d47",
				testVarShutdownGrace: "jj-loud-a3f9",
			},
			invalid: []string{testVarAddr, testVarLogLevel, testVarFactKey, testVarShutdownGrace},
			secrets: []string{"hunter2-zz91", "/srv/marigold/blobs"},
		},
		{
			name: "the first and the last of the table",
			env: map[string]string{
				testVarAddr:          "zz-loud-7f3a:99999",
				testVarShutdownGrace: "5 jj-loud-a3f9",
			},
			invalid: []string{testVarAddr, testVarShutdownGrace},
			secrets: []string{"zz-loud-7f3a", "99999", "jj-loud-a3f9"},
		},
		{
			name: "the two secrets",
			env: map[string]string{
				testVarAddr:        ":8080",
				testVarDatabaseURL: "postgres://marigold:hunter2-zz91@db:port/marigold",
				testVarLogLevel:    "warn",
				testVarFactKey:     shortKey,
			},
			invalid: []string{testVarDatabaseURL, testVarFactKey},
			secrets: []string{"hunter2-zz91", "db:port", shortKey},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := LoadConfig(testEnvMap(tc.env))
			testCheckConfigError(t, cfg, err, tc.invalid...)

			text := err.Error()
			for _, name := range tc.invalid {
				if !strings.Contains(text, name) {
					t.Errorf("error text does not name %s: %q", name, text)
				}
				if strings.Contains(text, tc.env[name]) {
					t.Errorf("error text contains the rejected value of %s: %q", name, text)
				}
			}
			for _, secret := range tc.secrets {
				if strings.Contains(text, secret) {
					t.Errorf("error text contains %q, a part of the environment: %q", secret, text)
				}
			}

			var first *ConfigError
			if !errors.As(err, &first) {
				t.Fatalf("errors.As finds no *ConfigError in %T", err)
			}
			if first.Var != tc.invalid[0] {
				t.Errorf("errors.As found the *ConfigError of %q, want the first of the table, %q", first.Var, tc.invalid[0])
			}
		})
	}
}

// AC-00-2: ConfigError.Error returns "config: " + Var + ": " + Reason.
func TestConfigErrorTextIsTheVariableAndTheReason(t *testing.T) {
	tests := []struct {
		name string
		err  ConfigError
		want string
	}{
		{"a variable of the table", ConfigError{Var: testVarLogLevel, Reason: testConfigReasons[testVarLogLevel]}, "config: MARIGOLD_LOG_LEVEL: must be one of debug, info, warn, error"},
		{"any variable and reason", ConfigError{Var: "MARIGOLD_EXAMPLE", Reason: "must be an example"}, "config: MARIGOLD_EXAMPLE: must be an example"},
		{"the zero value", ConfigError{}, "config: : "},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var err error = &tc.err
			if got := err.Error(); got != tc.want {
				t.Errorf("Error() = %q, want %q", got, tc.want)
			}
		})
	}
}

// AC-00-12: when each of the seven variables is set validly, LoadConfig returns
// all seven values; the two secrets are read with Reveal and never printed.
func TestLoadConfigReturnsTheValuesOfAllSevenVariables(t *testing.T) {
	const dsn = "postgres://marigold:hunter2@127.0.0.1:55432/marigold?sslmode=disable"
	key := base64.StdEncoding.EncodeToString(testKeyBytes(32))
	cfg, err := LoadConfig(testEnvMap(map[string]string{
		testVarAddr:          "127.0.0.1:0",
		testVarDatabaseURL:   dsn,
		testVarBlobDir:       "/var/lib/marigold/blobs",
		testVarLogLevel:      "debug",
		testVarLogFormat:     "text",
		testVarFactKey:       key,
		testVarShutdownGrace: "1m30s",
	}))
	if err != nil {
		t.Fatalf("LoadConfig with seven valid variables returned the error %v, want nil", err)
	}
	testCheckConfig(t, cfg, testConfigFields{
		addr:          "127.0.0.1:0",
		databaseURL:   dsn,
		blobDir:       "/var/lib/marigold/blobs",
		logLevel:      slog.LevelDebug,
		logFormat:     "text",
		factKey:       key,
		shutdownGrace: 90 * time.Second,
	})

	printed := fmt.Sprintf("%v %+v", cfg, cfg)
	for _, secret := range []string{"hunter2", key} {
		if strings.Contains(printed, secret) {
			t.Errorf("a printed Config shows the secret %q: %s", secret, printed)
		}
	}
}

// AC-00-12: every valid boundary value of the validation table is accepted on
// its own and stored verbatim: nothing is trimmed, case-folded, cleaned or
// decoded, and the other fields keep their defaults.
func TestLoadConfigAcceptsEachValidBoundaryValue(t *testing.T) {
	addr := func(f *testConfigFields, v string) { f.addr = v }
	dsn := func(f *testConfigFields, v string) { f.databaseURL = v }
	blobDir := func(f *testConfigFields, v string) { f.blobDir = v }
	format := func(f *testConfigFields, v string) { f.logFormat = v }
	key := func(f *testConfigFields, v string) { f.factKey = v }
	level := func(l slog.Level) func(*testConfigFields, string) {
		return func(f *testConfigFields, _ string) { f.logLevel = l }
	}
	grace := func(d time.Duration) func(*testConfigFields, string) {
		return func(f *testConfigFields, _ string) { f.shutdownGrace = d }
	}
	std := base64.StdEncoding

	tests := []struct {
		name     string
		variable string
		value    string
		set      func(f *testConfigFields, value string)
	}{
		{"addr on every interface", testVarAddr, ":8080", addr},
		{"addr with a bracketed IPv6 host", testVarAddr, "[::1]:8443", addr},
		{"addr with the largest port", testVarAddr, "localhost:65535", addr},
		{"addr with port 0", testVarAddr, "127.0.0.1:0", addr},
		{"addr with a host that is not checked", testVarAddr, "no such host.invalid:80", addr},

		{"url with the scheme postgresql", testVarDatabaseURL, "postgresql://u:p@h/db", dsn},
		{"url with the scheme postgres", testVarDatabaseURL, "postgres://marigold:hunter2@127.0.0.1:55432/marigold?sslmode=disable", dsn},
		{"url with the scheme in upper case keeps its spelling", testVarDatabaseURL, "POSTGRES://U:P@H/DB", dsn},

		{"blob dir that is the parent directory", testVarBlobDir, "..", blobDir},
		{"blob dir that is a single space", testVarBlobDir, " ", blobDir},
		{"blob dir that is not cleaned", testVarBlobDir, "/var/lib/marigold/../blobs/", blobDir},
		{"blob dir with backslashes", testVarBlobDir, `C:\marigold\blobs`, blobDir},

		{"level debug", testVarLogLevel, "debug", level(slog.LevelDebug)},
		{"level info", testVarLogLevel, "info", level(slog.LevelInfo)},
		{"level warn", testVarLogLevel, "warn", level(slog.LevelWarn)},
		{"level error", testVarLogLevel, "error", level(slog.LevelError)},

		{"format json", testVarLogFormat, "json", format},
		{"format text", testVarLogFormat, "text", format},

		{"key of 32 bytes", testVarFactKey, std.EncodeToString(testKeyBytes(32)), key},
		{"key of 32 bytes that needs the standard alphabet", testVarFactKey, std.EncodeToString(bytes.Repeat([]byte{0xff}, 32)), key},

		{"duration of one millisecond", testVarShutdownGrace, "1ms", grace(time.Millisecond)},
		{"smallest positive duration", testVarShutdownGrace, "1ns", grace(time.Nanosecond)},
		{"fractional duration", testVarShutdownGrace, "1.5s", grace(1500 * time.Millisecond)},
		{"duration with two units", testVarShutdownGrace, "2h45m", grace(2*time.Hour + 45*time.Minute)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if !testConfigAccepts(tc.variable, tc.value) {
				t.Fatalf("test table error: the validation table rejects %s=%q", tc.variable, tc.value)
			}
			cfg, err := LoadConfig(testEnvMap(map[string]string{tc.variable: tc.value}))
			if err != nil {
				t.Fatalf("LoadConfig rejected %s=%q: %v", tc.variable, tc.value, err)
			}
			want := testConfigDefaults()
			tc.set(&want, tc.value)
			testCheckConfig(t, cfg, want)
		})
	}
}

// AC-00-12: every invalid boundary value of the validation table is rejected
// on its own with a *ConfigError that names exactly that variable, together
// with the zero Config.
func TestLoadConfigRejectsEachInvalidBoundaryValue(t *testing.T) {
	for _, tc := range testInvalidConfigValues() {
		t.Run(tc.name, func(t *testing.T) {
			if testConfigAccepts(tc.variable, tc.value) {
				t.Fatalf("test table error: the validation table accepts %s=%q", tc.variable, tc.value)
			}
			cfg, err := LoadConfig(testEnvMap(map[string]string{tc.variable: tc.value}))
			testCheckConfigError(t, cfg, err, tc.variable)

			var ce *ConfigError
			if !errors.As(err, &ce) {
				t.Fatalf("errors.As finds no *ConfigError in %T", err)
			}
			if ce.Var != tc.variable {
				t.Errorf("the *ConfigError names %q, want %q", ce.Var, tc.variable)
			}
		})
	}
}

// AC-00-12: the text of the error depends only on which variables are invalid:
// different invalid values of the same variables give equal texts.
func TestLoadConfigErrorTextDoesNotDependOnTheRejectedValue(t *testing.T) {
	shortKey := base64.StdEncoding.EncodeToString(testKeyBytes(31))
	tests := []struct {
		variable string
		first    string
		second   string
	}{
		{testVarAddr, "zz-loud-7f3a", ":65536"},
		{testVarDatabaseURL, "mysql://u:hunter2-zz91@h/db", "postgres://u:hunter2-zz91@h:port/db"},
		{testVarLogLevel, "INFO", "zz-loud-7f3a"},
		{testVarLogFormat, "JSON", "zz-loud-7f3a"},
		{testVarFactKey, "not base64!", shortKey},
		{testVarShutdownGrace, "0s", "zz-loud-7f3a"},
	}
	for _, tc := range tests {
		t.Run(tc.variable, func(t *testing.T) {
			_, first := LoadConfig(testEnvMap(map[string]string{tc.variable: tc.first}))
			_, second := LoadConfig(testEnvMap(map[string]string{tc.variable: tc.second}))
			if first == nil || second == nil {
				t.Fatalf("LoadConfig accepted an invalid value of %s: errors %v and %v", tc.variable, first, second)
			}
			want := "config: " + tc.variable + ": " + testConfigReasons[tc.variable]
			if first.Error() != want {
				t.Errorf("error text for %q = %q, want %q", tc.first, first.Error(), want)
			}
			if second.Error() != want {
				t.Errorf("error text for %q = %q, want %q", tc.second, second.Error(), want)
			}
		})
	}

	t.Run("several variables", func(t *testing.T) {
		firstEnv, secondEnv := map[string]string{}, map[string]string{}
		var invalid []string
		for _, tc := range tests {
			firstEnv[tc.variable] = tc.first
			secondEnv[tc.variable] = tc.second
			invalid = append(invalid, tc.variable)
		}
		cfg, first := LoadConfig(testEnvMap(firstEnv))
		testCheckConfigError(t, cfg, first, invalid...)
		cfg, second := LoadConfig(testEnvMap(secondEnv))
		testCheckConfigError(t, cfg, second, invalid...)
		if first.Error() != second.Error() {
			t.Errorf("error texts differ for different invalid values of the same variables:\n%q\n%q", first.Error(), second.Error())
		}
	})
}

// AC-00-12: LoadConfig learns the environment through getenv only. The process
// environment does not reach it, and equal answers give equal results.
func TestLoadConfigReadsTheEnvironmentOnlyThroughGetenv(t *testing.T) {
	for _, name := range testConfigVars {
		t.Setenv(name, "zz-invalid")
	}

	cfg, err := LoadConfig(testEnvEmpty)
	if err != nil {
		t.Fatalf("LoadConfig with an empty getenv returned %v: it must not read the process environment", err)
	}
	testCheckConfig(t, cfg, testConfigDefaults())

	env := map[string]string{
		testVarAddr:          "[::1]:8443",
		testVarBlobDir:       "blobs",
		testVarLogLevel:      "error",
		testVarShutdownGrace: "45s",
	}
	want := testConfigDefaults()
	want.addr, want.blobDir, want.logLevel, want.shutdownGrace = "[::1]:8443", "blobs", slog.LevelError, 45*time.Second
	for range 2 {
		cfg, err := LoadConfig(testEnvMap(env))
		if err != nil {
			t.Fatalf("LoadConfig returned %v, want nil", err)
		}
		testCheckConfig(t, cfg, want)
	}
}

// AC-00-12: LoadConfig performs no I/O: a blob directory that does not exist is
// accepted as it is and is not created.
func TestLoadConfigDoesNotTouchTheBlobDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "not", "created")
	cfg, err := LoadConfig(testEnvMap(map[string]string{testVarBlobDir: dir}))
	if err != nil {
		t.Fatalf("LoadConfig rejected a blob directory that does not exist: %v", err)
	}
	if cfg.BlobDir != dir {
		t.Errorf("BlobDir = %q, want %q", cfg.BlobDir, dir)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("os.Stat(%q) returned %v after LoadConfig, want fs.ErrNotExist: LoadConfig must not create the directory", dir, err)
	}
}

// AC-00-12: FuzzLoadConfig feeds LoadConfig seven arbitrary strings, one per
// variable. It never panics. An environment that the validation table accepts
// gives a nil error and the values or defaults; any other gives the zero
// Config and one *ConfigError per rejected variable, in table order, whose
// texts are the constant reasons joined by "\n".
func FuzzLoadConfig(f *testing.F) {
	f.Add("", "", "", "", "", "", "")
	f.Add("127.0.0.1:0", "postgres://marigold:hunter2@127.0.0.1:55432/marigold?sslmode=disable",
		"/var/lib/marigold/blobs", "debug", "text", base64.StdEncoding.EncodeToString(testKeyBytes(32)), "1m30s")
	f.Add("zz-loud-7f3a", "qq-loud-91c4", "kk-quiet-55e0", "vv-loud-2b8d", "xx-loud-c61e", "ww-loud-0d47", "jj-loud-a3f9")
	for _, tc := range testInvalidConfigValues() {
		seed := map[string]string{tc.variable: tc.value}
		f.Add(seed[testVarAddr], seed[testVarDatabaseURL], seed[testVarBlobDir], seed[testVarLogLevel],
			seed[testVarLogFormat], seed[testVarFactKey], seed[testVarShutdownGrace])
	}

	levels := map[string]slog.Level{
		"debug": slog.LevelDebug,
		"info":  slog.LevelInfo,
		"warn":  slog.LevelWarn,
		"error": slog.LevelError,
	}

	f.Fuzz(func(t *testing.T, addr, dsn, blobDir, level, format, key, grace string) {
		env := map[string]string{
			testVarAddr:          addr,
			testVarDatabaseURL:   dsn,
			testVarBlobDir:       blobDir,
			testVarLogLevel:      level,
			testVarLogFormat:     format,
			testVarFactKey:       key,
			testVarShutdownGrace: grace,
		}
		var invalid []string
		for _, name := range testConfigVars {
			if v := env[name]; v != "" && !testConfigAccepts(name, v) {
				invalid = append(invalid, name)
			}
		}

		cfg, err := LoadConfig(testEnvMap(env))
		again, errAgain := LoadConfig(testEnvMap(env))

		if len(invalid) > 0 {
			testCheckConfigError(t, cfg, err, invalid...)
			testCheckConfigError(t, again, errAgain, invalid...)
			return
		}

		if err != nil || errAgain != nil {
			t.Fatalf("LoadConfig rejected an environment that the validation table accepts: %v", errors.Join(err, errAgain))
		}
		want := testConfigDefaults()
		if addr != "" {
			want.addr = addr
		}
		if dsn != "" {
			want.databaseURL = dsn
		}
		if blobDir != "" {
			want.blobDir = blobDir
		}
		if level != "" {
			want.logLevel = levels[level]
		}
		if format != "" {
			want.logFormat = format
		}
		if key != "" {
			want.factKey = key
		}
		if grace != "" {
			d, err := time.ParseDuration(grace)
			if err != nil {
				t.Fatalf("test error: the oracle accepted the duration %q: %v", grace, err)
			}
			want.shutdownGrace = d
		}
		testCheckConfig(t, cfg, want)
		testCheckConfig(t, again, want)
		if cfg.ShutdownGrace <= 0 {
			t.Errorf("ShutdownGrace = %v, want a positive duration", cfg.ShutdownGrace)
		}
		if cfg.LogFormat != "json" && cfg.LogFormat != "text" {
			t.Errorf("LogFormat = %q, want json or text", cfg.LogFormat)
		}
	})
}
