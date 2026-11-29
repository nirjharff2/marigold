package obs_test

import (
	"encoding/json/v2"
	"expvar"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"marigold/internal/obs"
)

// metricName returns a name for an expvar variable that is unique to the test
// and to the role the variable plays in it. The registry of expvar belongs to
// the process and never forgets a name, so no two tests may share one, and a
// test that runs twice in one process finds its variables from the first run.
func metricName(t *testing.T, role string) string {
	t.Helper()
	return "marigold_test_" + strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()) + "_" + role
}

// metricsDocument sends one request with the method to a handler obtained from
// MetricsHandler and decodes the body as one JSON object.
func metricsDocument(t *testing.T, h http.Handler, method string) (*httptest.ResponseRecorder, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, "/metrics", nil))
	var doc map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
		t.Fatalf("%s: the body of MetricsHandler is not one JSON object: %v\n%s", method, err, rec.Body.Bytes())
	}
	return rec, doc
}

// AC-00-6: NewCounter called twice with one name returns the same variable,
// which is the one published under that name; a new counter starts at 0.
func TestNewCounterReturnsTheSameVariableForOneName(t *testing.T) {
	name := metricName(t, "jobs_total")
	fresh := expvar.Get(name) == nil

	first := obs.NewCounter(name)
	if first == nil {
		t.Fatal("NewCounter returned nil")
	}
	if fresh && first.Value() != 0 {
		t.Errorf("a new counter has the value %d, want 0", first.Value())
	}
	second := obs.NewCounter(name)
	if first != second {
		t.Errorf("NewCounter(%q) returned two variables, %p and %p, want the same one", name, first, second)
	}
	if published, ok := expvar.Get(name).(*expvar.Int); !ok || published != first {
		t.Errorf("expvar.Get(%q) = %v, want the counter that NewCounter returned", name, expvar.Get(name))
	}

	before := first.Value()
	second.Add(3)
	if got := first.Value(); got != before+3 {
		t.Errorf("after Add(3) through the second result the first one reads %d, want %d", got, before+3)
	}

	if other := obs.NewCounter(metricName(t, "other_total")); other == first {
		t.Error("NewCounter returned the same variable for two names")
	}
}

// AC-00-6: NewCounter returns the *expvar.Int that other code published under
// the name instead of publishing a second one.
func TestNewCounterReturnsAVariablePublishedElsewhere(t *testing.T) {
	name := metricName(t, "published_elsewhere")
	if expvar.Get(name) == nil {
		expvar.NewInt(name)
	}
	published, ok := expvar.Get(name).(*expvar.Int)
	if !ok {
		t.Fatalf("test error: %q is published as %T", name, expvar.Get(name))
	}
	if got := obs.NewCounter(name); got != published {
		t.Errorf("NewCounter(%q) = %p, want the published variable %p", name, got, published)
	}
}

// AC-00-6: MetricsHandler answers 200 with the content type
// application/json; charset=utf-8 and one JSON object that has a member for
// every published variable; a counter is a number equal to its value at the
// time of the request, also when it was published after the handler was made.
func TestMetricsHandlerServesPublishedVariablesAsJSON(t *testing.T) {
	handler := obs.MetricsHandler()

	counterName, gaugeName := metricName(t, "jobs_total"), metricName(t, "queue_depth")
	counter := obs.NewCounter(counterName)
	before := counter.Value()
	counter.Add(3)
	obs.NewGauge(gaugeName).Set(1.5)

	rec, doc := metricsDocument(t, handler, http.MethodGet)
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
		t.Errorf("Content-Type = %q, want %q", got, "application/json; charset=utf-8")
	}
	if got, ok := doc[counterName].(float64); !ok || got != float64(before+3) {
		t.Errorf("member %q = %#v, want the number %d", counterName, doc[counterName], before+3)
	}
	if got, ok := doc[gaugeName].(float64); !ok || got != 1.5 {
		t.Errorf("member %q = %#v, want the number 1.5", gaugeName, doc[gaugeName])
	}
	expvar.Do(func(kv expvar.KeyValue) {
		if _, ok := doc[kv.Key]; !ok {
			t.Errorf("the document has no member for the published variable %q", kv.Key)
		}
	})
	for _, std := range []string{"cmdline", "memstats"} {
		if _, ok := doc[std]; !ok {
			t.Errorf("the document lacks %q, which the standard library always publishes", std)
		}
	}

	counter.Add(2)
	_, doc = metricsDocument(t, handler, http.MethodGet)
	if got, ok := doc[counterName].(float64); !ok || got != float64(before+5) {
		t.Errorf("after another Add(2) member %q = %#v, want the number %d", counterName, doc[counterName], before+5)
	}
}

// AC-00-6: MetricsHandler behaves as expvar.Handler for every method: 200,
// the JSON content type and the document.
func TestMetricsHandlerAnswersEveryMethod(t *testing.T) {
	name := metricName(t, "requests_total")
	counter := obs.NewCounter(name)
	counter.Add(1)
	want := float64(counter.Value())

	methods := []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete, http.MethodOptions}
	for _, method := range methods {
		t.Run(method, func(t *testing.T) {
			rec, doc := metricsDocument(t, obs.MetricsHandler(), method)
			if rec.Code != http.StatusOK {
				t.Errorf("status = %d, want 200", rec.Code)
			}
			if got := rec.Header().Get("Content-Type"); got != "application/json; charset=utf-8" {
				t.Errorf("Content-Type = %q, want %q", got, "application/json; charset=utf-8")
			}
			if got, ok := doc[name].(float64); !ok || got != want {
				t.Errorf("member %q = %#v, want the number %v", name, doc[name], want)
			}
		})
	}
}

// AC-00-20: NewGauge returns the same variable for one name, which is the one
// published under that name; a new gauge starts at 0.
func TestNewGaugeReturnsTheSameVariableForOneName(t *testing.T) {
	name := metricName(t, "queue_depth")
	fresh := expvar.Get(name) == nil

	first := obs.NewGauge(name)
	if first == nil {
		t.Fatal("NewGauge returned nil")
	}
	if fresh && first.Value() != 0 {
		t.Errorf("a new gauge has the value %v, want 0", first.Value())
	}
	second := obs.NewGauge(name)
	if first != second {
		t.Errorf("NewGauge(%q) returned two variables, %p and %p, want the same one", name, first, second)
	}
	if published, ok := expvar.Get(name).(*expvar.Float); !ok || published != first {
		t.Errorf("expvar.Get(%q) = %v, want the gauge that NewGauge returned", name, expvar.Get(name))
	}
	second.Set(2.5)
	if got := first.Value(); got != 2.5 {
		t.Errorf("after Set(2.5) through the second result the first one reads %v, want 2.5", got)
	}

	if other := obs.NewGauge(metricName(t, "other_depth")); other == first {
		t.Error("NewGauge returned the same variable for two names")
	}
}

// AC-00-20: on a name that is published as a counter, NewGauge returns a
// working gauge that is not published and leaves the counter in place.
func TestNewGaugeOnACounterNameReturnsAnUnpublishedGauge(t *testing.T) {
	name := metricName(t, "taken")
	counter := obs.NewCounter(name)
	counter.Add(4)
	before := counter.Value()

	gauge := obs.NewGauge(name)
	if gauge == nil {
		t.Fatal("NewGauge returned nil for a name that is published as a counter")
	}
	gauge.Set(9)
	if got := gauge.Value(); got != 9 {
		t.Errorf("the unpublished gauge reads %v after Set(9), want 9", got)
	}
	if published, ok := expvar.Get(name).(*expvar.Int); !ok || published != counter {
		t.Errorf("expvar.Get(%q) = %v, want it to be still the counter", name, expvar.Get(name))
	}
	if got := counter.Value(); got != before {
		t.Errorf("the published counter changed from %d to %d", before, got)
	}
	if again := obs.NewCounter(name); again != counter {
		t.Error("NewCounter no longer returns the published counter after NewGauge with its name")
	}
	if _, doc := metricsDocument(t, obs.MetricsHandler(), http.MethodGet); doc[name] != float64(before) {
		t.Errorf("the metrics document has %q = %#v, want the value of the published counter, %d", name, doc[name], before)
	}
}

// AC-00-20: on a name that is published as a gauge, NewCounter returns a
// working counter that is not published and leaves the gauge in place.
func TestNewCounterOnAGaugeNameReturnsAnUnpublishedCounter(t *testing.T) {
	name := metricName(t, "taken")
	gauge := obs.NewGauge(name)
	gauge.Set(0.5)

	counter := obs.NewCounter(name)
	if counter == nil {
		t.Fatal("NewCounter returned nil for a name that is published as a gauge")
	}
	before := counter.Value()
	counter.Add(7)
	if got := counter.Value(); got != before+7 {
		t.Errorf("the unpublished counter reads %d after Add(7), want %d", got, before+7)
	}
	if published, ok := expvar.Get(name).(*expvar.Float); !ok || published != gauge {
		t.Errorf("expvar.Get(%q) = %v, want it to be still the gauge", name, expvar.Get(name))
	}
	if got := gauge.Value(); got != 0.5 {
		t.Errorf("the published gauge changed from 0.5 to %v", got)
	}
	if again := obs.NewGauge(name); again != gauge {
		t.Error("NewGauge no longer returns the published gauge after NewCounter with its name")
	}
}

// AC-00-20: a name that is published with a type that is neither a counter
// nor a gauge yields working, unpublished variables from both functions, and
// neither panics.
func TestNewCounterAndNewGaugeOnANameOfAnotherTypeDoNotPanic(t *testing.T) {
	name := metricName(t, "label")
	if expvar.Get(name) == nil {
		expvar.NewString(name).Set("gold")
	}
	published, ok := expvar.Get(name).(*expvar.String)
	if !ok {
		t.Fatalf("test error: %q is published as %T", name, expvar.Get(name))
	}

	counter := obs.NewCounter(name)
	if counter == nil {
		t.Fatal("NewCounter returned nil for a name that is published as a string")
	}
	before := counter.Value()
	counter.Add(2)
	if got := counter.Value(); got != before+2 {
		t.Errorf("the unpublished counter reads %d after Add(2), want %d", got, before+2)
	}
	gauge := obs.NewGauge(name)
	if gauge == nil {
		t.Fatal("NewGauge returned nil for a name that is published as a string")
	}
	gauge.Set(2.5)
	if got := gauge.Value(); got != 2.5 {
		t.Errorf("the unpublished gauge reads %v after Set(2.5), want 2.5", got)
	}

	if still, ok := expvar.Get(name).(*expvar.String); !ok || still != published || still.Value() != "gold" {
		t.Errorf("expvar.Get(%q) = %v, want it to be still the string variable", name, expvar.Get(name))
	}
}

// AC-00-20: concurrent NewCounter calls with one new name return one variable,
// and so do concurrent NewGauge calls; calls of both functions that race for
// one new name never panic and leave one published variable.
//
// Publishing a name is a check followed by an act, and the window between the
// two is short. Every round therefore races thirty-two goroutines for a name
// that nobody has published yet.
func TestNewCounterAndNewGaugeConcurrentCallsReturnOneVariable(t *testing.T) {
	const goroutines, rounds = 32, 50

	t.Run("NewCounter", func(t *testing.T) {
		for round := range rounds {
			name := metricName(t, "total_"+strconv.Itoa(round))
			var before int64
			if existing, ok := expvar.Get(name).(*expvar.Int); ok {
				before = existing.Value()
			}
			results := make([]*expvar.Int, goroutines)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range goroutines {
				wg.Go(func() {
					<-start
					results[i] = obs.NewCounter(name)
					results[i].Add(1)
				})
			}
			close(start)
			wg.Wait()

			for i, got := range results {
				if got == nil || got != results[0] {
					t.Fatalf("round %d: call %d returned %p, call 0 returned %p: want one variable for one name", round, i, got, results[0])
				}
			}
			if published, ok := expvar.Get(name).(*expvar.Int); !ok || published != results[0] {
				t.Fatalf("round %d: expvar.Get(%q) = %v, want the variable that every call returned", round, name, expvar.Get(name))
			}
			if got := results[0].Value(); got != before+goroutines {
				t.Fatalf("round %d: the counter reads %d after %d goroutines added 1, want %d", round, got, goroutines, before+goroutines)
			}
		}
	})

	t.Run("NewGauge", func(t *testing.T) {
		for round := range rounds {
			name := metricName(t, "depth_"+strconv.Itoa(round))
			results := make([]*expvar.Float, goroutines)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range goroutines {
				wg.Go(func() {
					<-start
					results[i] = obs.NewGauge(name)
					results[i].Set(1.5)
				})
			}
			close(start)
			wg.Wait()

			for i, got := range results {
				if got == nil || got != results[0] {
					t.Fatalf("round %d: call %d returned %p, call 0 returned %p: want one variable for one name", round, i, got, results[0])
				}
			}
			if published, ok := expvar.Get(name).(*expvar.Float); !ok || published != results[0] {
				t.Fatalf("round %d: expvar.Get(%q) = %v, want the variable that every call returned", round, name, expvar.Get(name))
			}
		}
	})

	t.Run("NewCounter and NewGauge with one name", func(t *testing.T) {
		for round := range rounds {
			name := metricName(t, "contested_"+strconv.Itoa(round))
			counters := make([]*expvar.Int, goroutines)
			gauges := make([]*expvar.Float, goroutines)
			start := make(chan struct{})
			var wg sync.WaitGroup
			for i := range goroutines {
				wg.Go(func() {
					<-start
					counters[i] = obs.NewCounter(name)
					counters[i].Add(1)
				})
				wg.Go(func() {
					<-start
					gauges[i] = obs.NewGauge(name)
					gauges[i].Set(1.5)
				})
			}
			close(start)
			wg.Wait()

			// Whichever type was published first owns the name: every call
			// of its function returned that variable, and the calls of the
			// other function returned working variables that are not
			// published.
			switch published := expvar.Get(name).(type) {
			case *expvar.Int:
				for i, got := range counters {
					if got != published {
						t.Fatalf("round %d: the name is published as a counter, but NewCounter call %d returned another variable", round, i)
					}
				}
			case *expvar.Float:
				for i, got := range gauges {
					if got != published {
						t.Fatalf("round %d: the name is published as a gauge, but NewGauge call %d returned another variable", round, i)
					}
				}
			default:
				t.Fatalf("round %d: expvar.Get(%q) = %T, want a counter or a gauge", round, name, published)
			}
		}
	})
}
