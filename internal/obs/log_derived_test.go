package obs_test

import (
	"bytes"
	"strconv"
	"sync"
	"testing"

	"marigold/internal/obs"
)

// AC-00-14: loggers derived from one logger keep their own attributes. What
// With adds to one of them under an open group shows up neither in the lines
// of its siblings nor in those of the logger they were derived from.
func TestLoggerDerivedLoggersUnderAGroupKeepTheirOwnAttributes(t *testing.T) {
	var buf bytes.Buffer
	log := obs.NewLogger(&buf, obs.Options{})
	// Three With calls in a row: a handler that appended to a shared slice
	// would by now hold spare capacity, which the siblings below would share.
	parent := log.With("a", 1).WithGroup("g").With("b1", 1).With("b2", 2).With("b3", 3)
	left := parent.With("side", "left")
	right := parent.With("side", "right")
	deeper := left.WithGroup("h").With("deep", true)

	left.Info("left")
	right.Info("right")
	parent.Info("parent", "c", 3)
	deeper.Info("deeper", "e", 5)
	left.Info("left again")

	docs := decodeLines(t, buf.Bytes())
	if len(docs) != 5 {
		t.Fatalf("the loggers wrote %d lines for 5 records:\n%s", len(docs), buf.Bytes())
	}
	checkKeys(t, "left: the group g", object(t, docs[0], "g"), "b1", "b2", "b3", "side")
	checkMember(t, docs[0], "left", "g", "side")
	checkKeys(t, "right: the group g", object(t, docs[1], "g"), "b1", "b2", "b3", "side")
	checkMember(t, docs[1], "right", "g", "side")
	checkKeys(t, "parent: the group g", object(t, docs[2], "g"), "b1", "b2", "b3", "c")
	checkKeys(t, "deeper: the group g", object(t, docs[3], "g"), "b1", "b2", "b3", "side", "h")
	checkMember(t, docs[3], "left", "g", "side")
	checkKeys(t, "deeper: the group g.h", object(t, docs[3], "g", "h"), "deep", "e")
	checkKeys(t, "left again: the group g", object(t, docs[4], "g"), "b1", "b2", "b3", "side")
	checkMember(t, docs[4], "left", "g", "side")
	for i, doc := range docs {
		checkKeys(t, "line "+strconv.Itoa(i+1), doc, "time", "level", "msg", "service", "version", "a", "g")
	}
}

// AC-00-14: goroutines that derive loggers from one logger with an open group
// at the same time each get their own attributes on their own lines.
func TestLoggerDerivesUnderAGroupFromManyGoroutines(t *testing.T) {
	const goroutines, records = 16, 25
	w := &recordingWriter{}
	shared := obs.NewLogger(w, obs.Options{}).WithGroup("job").With("b1", 1).With("b2", 2).With("b3", 3)

	start := make(chan struct{})
	var wg sync.WaitGroup
	for g := range goroutines {
		wg.Go(func() {
			<-start
			for i := range records {
				shared.With("goroutine", g).Info("tick", "i", i)
			}
		})
	}
	close(start)
	wg.Wait()

	writes := w.Writes()
	if len(writes) != goroutines*records {
		t.Fatalf("the writer received %d lines, want %d", len(writes), goroutines*records)
	}
	seen := map[[2]int]bool{}
	for _, p := range writes {
		doc := decodeLine(t, p)
		checkKeys(t, "the group job", object(t, doc, "job"), "b1", "b2", "b3", "goroutine", "i")
		g, gok := member(t, doc, "job", "goroutine").(float64)
		i, iok := member(t, doc, "job", "i").(float64)
		if !gok || !iok {
			t.Fatalf("a line lacks the numbers job.goroutine and job.i: %s", p)
		}
		seen[[2]int{int(g), int(i)}] = true
	}
	if len(seen) != goroutines*records {
		t.Errorf("the writer received %d distinct records, want %d", len(seen), goroutines*records)
	}
}
