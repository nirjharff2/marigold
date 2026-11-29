package obs_test

import (
	"bytes"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/slogtest"
	"time"

	"marigold/internal/obs"
)

// AC-00-3: a logger in JSON format writes one parseable object per record,
// with time, level, msg, service, version and the trace id of the context
// passed to the logging call, and no source member.
func TestLoggerJSONLineHasTheStandardMembersAndTheTraceID(t *testing.T) {
	var buf bytes.Buffer
	log := obs.NewLogger(&buf, obs.Options{Format: "json", Service: "marigold", Version: "v1"})
	ctx := obs.WithTrace(t.Context(), "req-123")

	log.InfoContext(ctx, "card rendered", "pages", 2)
	log.InfoContext(ctx, "proof ready")

	docs := decodeLines(t, buf.Bytes())
	messages := []string{"card rendered", "proof ready"}
	if len(docs) != len(messages) {
		t.Fatalf("the logger wrote %d lines for %d records:\n%s", len(docs), len(messages), buf.Bytes())
	}
	for i, doc := range docs {
		stamp, ok := doc["time"].(string)
		if !ok {
			t.Fatalf("line %d: time is %#v, want a string", i+1, doc["time"])
		}
		if _, err := time.Parse(time.RFC3339Nano, stamp); err != nil {
			t.Errorf("line %d: time %q is not an RFC 3339 timestamp: %v", i+1, stamp, err)
		}
		checkMember(t, doc, "INFO", "level")
		checkMember(t, doc, messages[i], "msg")
		checkMember(t, doc, "marigold", "service")
		checkMember(t, doc, "v1", "version")
		checkMember(t, doc, "req-123", "trace_id")
	}
	checkMember(t, docs[0], float64(2), "pages")
	checkKeys(t, "line 1", docs[0], "time", "level", "msg", "service", "version", "trace_id", "pages")
	checkKeys(t, "line 2", docs[1], "time", "level", "msg", "service", "version", "trace_id")
}

// AC-00-3: the time member is the time of the record, and a record whose time
// is zero is written without it.
func TestLoggerWritesTheTimeOfTheRecordUnlessItIsZero(t *testing.T) {
	at := time.Date(2026, time.November, 30, 0, 6, 43, 614235800, time.FixedZone("", 6*60*60))

	t.Run("json", func(t *testing.T) {
		var buf bytes.Buffer
		h := obs.NewLogger(&buf, obs.Options{Format: "json"}).Handler()
		if err := h.Handle(t.Context(), slog.NewRecord(at, slog.LevelInfo, "sign-in", 0)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		if err := h.Handle(t.Context(), slog.NewRecord(time.Time{}, slog.LevelWarn, "no time", 0)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		docs := decodeLines(t, buf.Bytes())
		if len(docs) != 2 {
			t.Fatalf("the logger wrote %d lines for 2 records:\n%s", len(docs), buf.Bytes())
		}

		stamp, _ := docs[0]["time"].(string)
		got, err := time.Parse(time.RFC3339Nano, stamp)
		if err != nil {
			t.Fatalf("time %q is not an RFC 3339 timestamp: %v", stamp, err)
		}
		// The number of fractional digits is not fixed, so allow for a
		// timestamp that was cut to a coarser unit.
		if d := got.Sub(at); d <= -time.Second || d >= time.Second {
			t.Errorf("time = %v, want the time of the record, %v", got, at)
		}

		checkKeys(t, "the line of a record without time", docs[1], "level", "msg", "service", "version")
		checkMember(t, docs[1], "WARN", "level")
		checkMember(t, docs[1], "no time", "msg")
	})

	t.Run("text", func(t *testing.T) {
		var buf bytes.Buffer
		h := obs.NewLogger(&buf, obs.Options{Format: "text", Service: "marigold", Version: "v1"}).Handler()
		if err := h.Handle(t.Context(), slog.NewRecord(time.Time{}, slog.LevelWarn, "untimed", 0)); err != nil {
			t.Fatalf("Handle: %v", err)
		}
		fields := textFields(t, buf.String())
		if _, ok := fields["time"]; ok {
			t.Errorf("a record with the zero time was written with a time key: %q", buf.String())
		}
		for key, want := range map[string]string{"level": "WARN", "msg": "untimed", "service": "marigold", "version": "v1"} {
			if fields[key] != want {
				t.Errorf("%s=%q, want %q: %q", key, fields[key], want, buf.String())
			}
		}
	})
}

// AC-00-3, AC-00-14: the worked example of the contract. Three calls give
// three lines whose members are those of the example: the redacted
// Authorization, Secret and Cookie, the fact reference, and service, version
// and trace_id at the top level of a logger derived with With and WithGroup.
func TestLoggerWorkedExample(t *testing.T) {
	const (
		traceID = "01a22874-754d-7262-86eb-1654ef8115be"
		dsn     = "postgres://marigold:hunter2@db:5432/marigold"
	)
	logAll := func(log *slog.Logger) {
		ctx := obs.WithTrace(t.Context(), traceID)
		db := obs.Secret(dsn)
		log.InfoContext(ctx, "sign-in",
			"Authorization", "Bearer abc",
			"db", db,
			slog.Group("req", slog.Group("headers", slog.String("Cookie", "mg_session=abc"), slog.String("accept", "text/html"))),
			obs.FactRef("bride"),
		)
		log.With("worker", "w1").WithGroup("job").WarnContext(ctx, "retrying", "attempt", 2, "token", "abc")
		log.Info("no trace")
	}
	forbidden := []string{dsn, "hunter2", "Bearer", "mg_session"}

	t.Run("json", func(t *testing.T) {
		var buf bytes.Buffer
		logAll(obs.NewLogger(&buf, obs.Options{Format: "json", Service: "marigold", Version: "v0.1.0"}))
		docs := decodeLines(t, buf.Bytes())
		if len(docs) != 3 {
			t.Fatalf("the logger wrote %d lines for 3 records:\n%s", len(docs), buf.Bytes())
		}
		for _, doc := range docs {
			checkMember(t, doc, "marigold", "service")
			checkMember(t, doc, "v0.1.0", "version")
		}

		first := docs[0]
		checkKeys(t, "line 1", first, "time", "level", "msg", "service", "version", "trace_id", "Authorization", "db", "req", "fact")
		checkMember(t, first, "INFO", "level")
		checkMember(t, first, "sign-in", "msg")
		checkMember(t, first, traceID, "trace_id")
		checkMember(t, first, redacted, "Authorization")
		checkMember(t, first, redacted, "db")
		checkKeys(t, "line 1, req", object(t, first, "req"), "headers")
		checkKeys(t, "line 1, req.headers", object(t, first, "req", "headers"), "Cookie", "accept")
		checkMember(t, first, redacted, "req", "headers", "Cookie")
		checkMember(t, first, "text/html", "req", "headers", "accept")
		checkMember(t, first, "fact:bride", "fact")

		second := docs[1]
		checkKeys(t, "line 2", second, "time", "level", "msg", "service", "version", "worker", "trace_id", "job")
		checkMember(t, second, "WARN", "level")
		checkMember(t, second, "retrying", "msg")
		checkMember(t, second, "w1", "worker")
		checkMember(t, second, traceID, "trace_id")
		checkKeys(t, "line 2, job", object(t, second, "job"), "attempt", "token")
		checkMember(t, second, float64(2), "job", "attempt")
		checkMember(t, second, redacted, "job", "token")

		third := docs[2]
		checkKeys(t, "line 3", third, "time", "level", "msg", "service", "version")
		checkMember(t, third, "INFO", "level")
		checkMember(t, third, "no trace", "msg")

		for _, text := range forbidden {
			if bytes.Contains(buf.Bytes(), []byte(text)) {
				t.Errorf("the output contains %q:\n%s", text, buf.Bytes())
			}
		}
	})

	t.Run("text", func(t *testing.T) {
		var buf bytes.Buffer
		logAll(obs.NewLogger(&buf, obs.Options{Format: "text", Service: "marigold", Version: "v0.1.0"}))
		lines := strings.SplitAfter(buf.String(), "\n")
		if len(lines) != 4 || lines[3] != "" {
			t.Fatalf("the logger wrote %q, want three lines", buf.String())
		}
		fields := textFields(t, lines[1])
		want := map[string]string{
			"level":       "WARN",
			"msg":         "retrying",
			"service":     "marigold",
			"version":     "v0.1.0",
			"worker":      "w1",
			"trace_id":    traceID,
			"job.attempt": "2",
			"job.token":   redacted,
		}
		for key, value := range want {
			if got, ok := fields[key]; !ok || got != value {
				t.Errorf("line 2: %s=%q (present: %v), want %q: %q", key, got, ok, value, lines[1])
			}
		}
		if _, err := time.Parse(time.RFC3339Nano, fields["time"]); err != nil {
			t.Errorf("line 2: time=%q is not an RFC 3339 timestamp: %v", fields["time"], err)
		}
		if len(fields) != len(want)+1 {
			t.Errorf("line 2 has %d keys, want time and %d others: %q", len(fields), len(want), lines[1])
		}
		for _, text := range forbidden {
			if strings.Contains(buf.String(), text) {
				t.Errorf("the output contains %q:\n%s", text, buf.String())
			}
		}
	})
}

// AC-00-13: a record is written exactly when its level is at least
// Options.Level, which is info when nil; loggers derived with With and
// WithGroup keep the threshold.
func TestLoggerDropsRecordsBelowTheLevel(t *testing.T) {
	tests := []struct {
		name      string
		threshold slog.Leveler
		level     slog.Level
		written   bool
	}{
		{"nil level drops debug", nil, slog.LevelDebug, false},
		{"nil level drops the level just below info", nil, slog.LevelInfo - 1, false},
		{"nil level keeps info", nil, slog.LevelInfo, true},
		{"nil level keeps error", nil, slog.LevelError, true},
		{"debug keeps debug", slog.LevelDebug, slog.LevelDebug, true},
		{"debug drops the level just below debug", slog.LevelDebug, slog.LevelDebug - 1, false},
		{"warn drops info", slog.LevelWarn, slog.LevelInfo, false},
		{"warn keeps warn", slog.LevelWarn, slog.LevelWarn, true},
		{"error drops warn", slog.LevelError, slog.LevelWarn, false},
		{"error keeps error", slog.LevelError, slog.LevelError, true},
		{"a level above error drops error", slog.LevelError + 4, slog.LevelError, false},
	}
	for _, format := range []string{"json", "text"} {
		for _, tc := range tests {
			t.Run(format+"/"+tc.name, func(t *testing.T) {
				var buf bytes.Buffer
				log := obs.NewLogger(&buf, obs.Options{Level: tc.threshold, Format: format})
				log.Log(t.Context(), tc.level, "direct")
				log.With("worker", "w1").WithGroup("job").Log(t.Context(), tc.level, "derived", "attempt", 1)

				want := 0
				if tc.written {
					want = 2
				}
				if got := strings.Count(buf.String(), "\n"); got != want {
					t.Fatalf("the logger wrote %d lines, want %d:\n%s", got, want, buf.String())
				}
				if format == "json" {
					for _, doc := range decodeLines(t, buf.Bytes()) {
						checkMember(t, doc, tc.level.String(), "level")
					}
				}
			})
		}
	}
}

// AC-00-13: the level is read again on every call, so a change of a
// *slog.LevelVar takes effect at once, also for loggers derived earlier.
func TestLoggerReadsTheLevelOnEveryCall(t *testing.T) {
	var level slog.LevelVar
	level.Set(slog.LevelError)
	var buf bytes.Buffer
	log := obs.NewLogger(&buf, obs.Options{Level: &level})
	derived := log.With("worker", "w1").WithGroup("job")

	log.Warn("dropped")
	derived.Warn("dropped", "attempt", 1)
	if buf.Len() != 0 {
		t.Fatalf("level error: a warn record was written:\n%s", buf.String())
	}

	level.Set(slog.LevelDebug)
	log.Debug("kept")
	derived.Debug("kept", "attempt", 2)
	docs := decodeLines(t, buf.Bytes())
	if len(docs) != 2 {
		t.Fatalf("after Set(debug) the logger wrote %d lines for 2 debug records:\n%s", len(docs), buf.String())
	}
	for _, doc := range docs {
		checkMember(t, doc, "DEBUG", "level")
		checkMember(t, doc, "kept", "msg")
	}

	level.Set(slog.LevelWarn)
	log.Info("dropped again")
	derived.Info("dropped again", "attempt", 3)
	if got := len(decodeLines(t, buf.Bytes())); got != 2 {
		t.Errorf("after Set(warn) the output holds %d lines, want still 2:\n%s", got, buf.String())
	}
}

// AC-00-13: every line has the service and version members, written even when
// they are empty, in JSON and in text format.
func TestLoggerWritesServiceAndVersionOnEveryLine(t *testing.T) {
	tests := []struct {
		name    string
		opts    obs.Options
		service string
		version string
	}{
		{"zero options", obs.Options{}, "", ""},
		{"both set", obs.Options{Service: "marigold", Version: "v1"}, "marigold", "v1"},
		{"service only", obs.Options{Service: "worker"}, "worker", ""},
		{"version only", obs.Options{Version: "v0.1.0"}, "", "v0.1.0"},
	}
	for _, tc := range tests {
		t.Run("json/"+tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			log := obs.NewLogger(&buf, tc.opts)
			log.Info("plain")
			log.With("worker", "w1").Warn("with")
			log.WithGroup("job").Error("grouped", "attempt", 1)
			docs := decodeLines(t, buf.Bytes())
			if len(docs) != 3 {
				t.Fatalf("the logger wrote %d lines for 3 records:\n%s", len(docs), buf.String())
			}
			for _, doc := range docs {
				checkMember(t, doc, tc.service, "service")
				checkMember(t, doc, tc.version, "version")
			}
		})
		t.Run("text/"+tc.name, func(t *testing.T) {
			opts := tc.opts
			opts.Format = "text"
			var buf bytes.Buffer
			obs.NewLogger(&buf, opts).Info("plain")
			fields := textFields(t, buf.String())
			// The text syntax of slog writes an empty string as "".
			quote := func(s string) string {
				if s == "" {
					return `""`
				}
				return s
			}
			if got, ok := fields["service"]; !ok || got != quote(tc.service) {
				t.Errorf("service=%s (present: %v), want %s: %q", got, ok, quote(tc.service), buf.String())
			}
			if got, ok := fields["version"]; !ok || got != quote(tc.version) {
				t.Errorf("version=%s (present: %v), want %s: %q", got, ok, quote(tc.version), buf.String())
			}
		})
	}
}

// AC-00-13: only the exact format "text" gives key=value lines; every other
// format, the empty one and unknown ones included, gives JSON.
func TestLoggerFormatIsTextOnlyForTheExactString(t *testing.T) {
	tests := []struct {
		format string
		text   bool
	}{
		{"text", true},
		{"json", false},
		{"", false},
		{"yaml", false},
		{"TEXT", false},
		{"Text", false},
		{" text", false},
		{"logfmt", false},
	}
	for _, tc := range tests {
		t.Run(fmt.Sprintf("%q", tc.format), func(t *testing.T) {
			var buf bytes.Buffer
			log := obs.NewLogger(&buf, obs.Options{Format: tc.format, Service: "marigold", Version: "v1"})
			log.Info("rendered", "pages", 2)

			if !tc.text {
				doc := decodeLine(t, buf.Bytes())
				checkKeys(t, "the line", doc, "time", "level", "msg", "service", "version", "pages")
				checkMember(t, doc, "INFO", "level")
				checkMember(t, doc, "rendered", "msg")
				checkMember(t, doc, "marigold", "service")
				checkMember(t, doc, "v1", "version")
				checkMember(t, doc, float64(2), "pages")
				return
			}

			line := buf.String()
			for _, want := range []string{"level=INFO", "msg=", "service=marigold", "version=v1"} {
				if !strings.Contains(line, want) {
					t.Errorf("the text line lacks %q: %q", want, line)
				}
			}
			fields := textFields(t, line)
			keys := slices.Sorted(maps.Keys(fields))
			if want := []string{"level", "msg", "pages", "service", "time", "version"}; !slices.Equal(keys, want) {
				t.Errorf("the text line has the keys %q, want %q: %q", keys, want, line)
			}
			if fields["msg"] != "rendered" || fields["pages"] != "2" {
				t.Errorf("the text line has msg=%s pages=%s, want msg=rendered pages=2: %q", fields["msg"], fields["pages"], line)
			}
			var doc map[string]any
			if err := json.Unmarshal(buf.Bytes(), &doc); err == nil {
				t.Errorf("the format %q wrote JSON, want key=value pairs: %q", tc.format, line)
			}
		})
	}
}

// AC-00-14: trace_id is absent when the context of the call carries no trace
// id: a call without a context, a context without one, and an empty id.
func TestLoggerOmitsTraceIDWhenTheContextCarriesNone(t *testing.T) {
	tests := []struct {
		name string
		log  func(t *testing.T, log *slog.Logger)
	}{
		{"Info without a context", func(t *testing.T, log *slog.Logger) {
			log.Info("m")
		}},
		{"InfoContext with a context that has no trace id", func(t *testing.T, log *slog.Logger) {
			log.InfoContext(t.Context(), "m")
		}},
		{"InfoContext with an empty trace id", func(t *testing.T, log *slog.Logger) {
			log.InfoContext(obs.WithTrace(t.Context(), ""), "m")
		}},
		{"an empty trace id inside a traced context", func(t *testing.T, log *slog.Logger) {
			log.InfoContext(obs.WithTrace(obs.WithTrace(t.Context(), "outer"), ""), "m")
		}},
		{"Handle with a context that has no trace id", func(t *testing.T, log *slog.Logger) {
			if err := log.Handler().Handle(t.Context(), slog.NewRecord(time.Now(), slog.LevelInfo, "m", 0)); err != nil {
				t.Fatalf("Handle: %v", err)
			}
		}},
		{"a derived logger", func(t *testing.T, log *slog.Logger) {
			log.With("a", 1).WithGroup("g").Info("m", "c", 3)
		}},
	}
	for _, tc := range tests {
		t.Run("json/"+tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			tc.log(t, obs.NewLogger(&buf, obs.Options{Format: "json"}))
			doc := decodeLine(t, buf.Bytes())
			if v, ok := doc["trace_id"]; ok {
				t.Errorf("the line has trace_id=%#v without a trace id in the context: %s", v, buf.Bytes())
			}
			if bytes.Contains(buf.Bytes(), []byte("trace_id")) {
				t.Errorf("the line mentions trace_id without a trace id in the context: %s", buf.Bytes())
			}
		})
		t.Run("text/"+tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			tc.log(t, obs.NewLogger(&buf, obs.Options{Format: "text"}))
			if strings.Contains(buf.String(), "trace_id") {
				t.Errorf("the line mentions trace_id without a trace id in the context: %q", buf.String())
			}
			if strings.Count(buf.String(), "\n") != 1 {
				t.Errorf("the logger wrote %q, want one line", buf.String())
			}
		})
	}
}

// AC-00-14: the trace_id of a line is that of the context passed to the call
// that wrote it, whether through a logging method or through Handle, and the
// innermost WithTrace wins.
func TestLoggerTakesTheTraceIDFromTheContextOfEachCall(t *testing.T) {
	var buf bytes.Buffer
	log := obs.NewLogger(&buf, obs.Options{})
	derived := log.With("worker", "w1")
	ctx := t.Context()

	log.InfoContext(obs.WithTrace(ctx, "trace-a"), "one")
	derived.WarnContext(obs.WithTrace(ctx, "trace-b"), "two")
	log.Info("three")
	if err := log.Handler().Handle(obs.WithTrace(ctx, "trace-c"), slog.NewRecord(time.Now(), slog.LevelInfo, "four", 0)); err != nil {
		t.Fatalf("Handle: %v", err)
	}
	log.ErrorContext(obs.WithTrace(obs.WithTrace(ctx, "outer"), "inner"), "five")
	derived.InfoContext(ctx, "six")

	docs := decodeLines(t, buf.Bytes())
	want := []string{"trace-a", "trace-b", "", "trace-c", "inner", ""}
	if len(docs) != len(want) {
		t.Fatalf("the logger wrote %d lines for %d records:\n%s", len(docs), len(want), buf.String())
	}
	for i, doc := range docs {
		got, ok := doc["trace_id"]
		switch {
		case want[i] == "" && ok:
			t.Errorf("line %d has trace_id=%#v, want none", i+1, got)
		case want[i] != "" && got != want[i]:
			t.Errorf("line %d has trace_id=%#v, want %q", i+1, got, want[i])
		}
	}
}

// AC-00-14: for loggers derived with With and WithGroup, service, version and
// trace_id stay top-level members of the JSON object; the attributes of the
// call follow the groups.
func TestLoggerKeepsServiceVersionAndTraceIDTopLevelInDerivedLoggers(t *testing.T) {
	var buf bytes.Buffer
	log := obs.NewLogger(&buf, obs.Options{Service: "marigold", Version: "v1"})
	ctx := obs.WithTrace(t.Context(), "run-42")

	log.With("a", 1).WithGroup("g").With("b", 2).WithGroup("h").InfoContext(ctx, "m", "c", 3)

	doc := decodeLine(t, buf.Bytes())
	checkKeys(t, "the line", doc, "time", "level", "msg", "service", "version", "trace_id", "a", "g")
	checkMember(t, doc, "run-42", "trace_id")
	checkMember(t, doc, "marigold", "service")
	checkMember(t, doc, "v1", "version")
	checkMember(t, doc, float64(1), "a")
	checkKeys(t, "the group g", object(t, doc, "g"), "b", "h")
	checkMember(t, doc, float64(2), "g", "b")
	checkKeys(t, "the group g.h", object(t, doc, "g", "h"), "c")
	checkMember(t, doc, float64(3), "g", "h", "c")
}

// AC-00-14: in text format the keys of service, version and trace_id carry no
// group prefix for loggers derived with With and WithGroup.
func TestLoggerTextKeysOfStandardMembersCarryNoGroupPrefix(t *testing.T) {
	var buf bytes.Buffer
	log := obs.NewLogger(&buf, obs.Options{Format: "text", Service: "marigold", Version: "v1"})
	ctx := obs.WithTrace(t.Context(), "run-42")

	log.With("a", 1).WithGroup("g").With("b", 2).WithGroup("h").InfoContext(ctx, "m", "c", 3)

	line := buf.String()
	if !strings.Contains(line, "trace_id=run-42") {
		t.Errorf("the text line lacks trace_id=run-42: %q", line)
	}
	if strings.Contains(line, "g.trace_id") {
		t.Errorf("the text line has trace_id under a group prefix: %q", line)
	}
	fields := textFields(t, line)
	want := map[string]string{
		"level":    "INFO",
		"msg":      "m",
		"service":  "marigold",
		"version":  "v1",
		"trace_id": "run-42",
		"a":        "1",
		"g.b":      "2",
		"g.h.c":    "3",
	}
	for key, value := range want {
		if got, ok := fields[key]; !ok || got != value {
			t.Errorf("%s=%q (present: %v), want %q: %q", key, got, ok, value, line)
		}
	}
	if len(fields) != len(want)+1 {
		t.Errorf("the text line has %d keys, want time and %d others: %q", len(fields), len(want), line)
	}
}

// AC-00-14: records logged from several goroutines through loggers derived
// with With and WithGroup arrive as one Write call per record, each argument
// one complete line, and the calls never overlap.
func TestLoggerWritesOneCompleteLinePerRecordFromManyGoroutines(t *testing.T) {
	const goroutines, records = 16, 25
	w := &recordingWriter{}
	base := obs.NewLogger(w, obs.Options{Service: "marigold", Version: "v1"})

	start := make(chan struct{})
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Go(func() {
			<-start
			ctx := obs.WithTrace(t.Context(), fmt.Sprintf("trace-%d", g))
			log := base.With("goroutine", g).WithGroup("job")
			for i := range records {
				log.InfoContext(ctx, "tick", "i", i, "token", fmt.Sprintf("tok-%d-%d", g, i))
			}
		})
	}
	close(start)
	wg.Wait()

	writes := w.Writes()
	if len(writes) != goroutines*records {
		t.Fatalf("the writer received %d Write calls, want %d: one per record", len(writes), goroutines*records)
	}
	if w.Overlapped() {
		t.Error("two Write calls overlapped: the logger must serialise them")
	}
	seen := map[[2]int]bool{}
	for _, p := range writes {
		if !bytes.HasSuffix(p, []byte("\n")) || bytes.Count(p, []byte("\n")) != 1 {
			t.Fatalf("a Write argument is not exactly one line ending in a newline: %q", p)
		}
		doc := decodeLine(t, p)
		g, gok := doc["goroutine"].(float64)
		i, iok := member(t, doc, "job", "i").(float64)
		if !gok || !iok {
			t.Fatalf("a line lacks the numbers goroutine and job.i: %s", p)
		}
		seen[[2]int{int(g), int(i)}] = true
		checkMember(t, doc, fmt.Sprintf("trace-%d", int(g)), "trace_id")
		checkMember(t, doc, "marigold", "service")
		checkMember(t, doc, redacted, "job", "token")
		if bytes.Contains(p, []byte("tok-")) {
			t.Errorf("a line contains the value of a deny-listed key: %s", p)
		}
	}
	if len(seen) != goroutines*records {
		t.Errorf("the writer received %d distinct records, want %d", len(seen), goroutines*records)
	}
}

// plainWriter is an io.Writer without any synchronisation of its own: it
// counts its calls and bytes in plain fields. Two Write calls that are not
// serialised by the caller are a data race on those fields, which the race
// detector reports, and nothing worse.
type plainWriter struct {
	calls int
	bytes int
}

func (w *plainWriter) Write(p []byte) (int, error) {
	w.calls++
	w.bytes += len(p)
	return len(p), nil
}

// AC-00-14: Write calls never overlap, so the writer needs no locking of its
// own: a writer without synchronisation, shared by loggers that many
// goroutines derive with With and WithGroup, sees every record once and no
// data race.
func TestLoggerSerialisesWritesToAnUnsynchronisedWriter(t *testing.T) {
	for _, format := range []string{"json", "text"} {
		t.Run(format, func(t *testing.T) {
			const goroutines, records = 8, 50
			w := &plainWriter{}
			base := obs.NewLogger(w, obs.Options{Format: format})

			start := make(chan struct{})
			var wg sync.WaitGroup
			for g := range goroutines {
				wg.Go(func() {
					<-start
					ctx := obs.WithTrace(t.Context(), fmt.Sprintf("trace-%d", g))
					for i := range records {
						// Derive inside the loop: handlers made by With and
						// WithGroup must share the serialisation of their parent.
						base.With("goroutine", g).WithGroup("job").InfoContext(ctx, "tick", "i", i)
					}
				})
			}
			close(start)
			wg.Wait()

			if w.calls != goroutines*records {
				t.Errorf("the writer counted %d Write calls, want %d: one per record, none lost to a race", w.calls, goroutines*records)
			}
			if w.bytes == 0 {
				t.Error("the writer received no bytes")
			}
		})
	}
}

// AC-00-15: the handler of NewLogger satisfies testing/slogtest.TestHandler.
func TestLoggerHandlerPassesSlogtest(t *testing.T) {
	var buf bytes.Buffer
	h := obs.NewLogger(&buf, obs.Options{}).Handler()
	results := func() []map[string]any { return decodeLines(t, buf.Bytes()) }
	if err := slogtest.TestHandler(h, results); err != nil {
		t.Errorf("slogtest.TestHandler reports:\n%v", err)
	}
}
