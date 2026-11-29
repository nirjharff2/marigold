package obs_test

import (
	"bytes"
	"log/slog"
	"strconv"
	"strings"
	"testing"

	"marigold/internal/obs"
)

// AC-00-15: an extra deny key matches as a whole and without regard to ASCII
// case whatever its length, also when it is longer than every built-in key; a
// key that is one byte longer or shorter is left alone.
func TestRedactMatchesExtraDenyKeysOfAnyLength(t *testing.T) {
	// "authorization", the longest built-in key, has 13 bytes.
	for _, n := range []int{2, 13, 14, 31, 32, 33, 64, 300} {
		t.Run(strconv.Itoa(n)+" bytes", func(t *testing.T) {
			key := "x" + strings.Repeat("k", n-1)
			upper := strings.ToUpper(key)
			longer, shorter := key+"k", key[:n-1]

			var buf bytes.Buffer
			log := slog.New(obs.NewRedactor(slog.NewJSONHandler(&buf, nil), key))
			log.Info("m",
				upper, leak,
				slog.Group("g", slog.String(key, leak)),
				longer, "kept-longer",
				shorter, "kept-shorter",
			)

			doc := decodeLine(t, buf.Bytes())
			checkMember(t, doc, redacted, upper)
			checkMember(t, doc, redacted, "g", key)
			checkMember(t, doc, "kept-longer", longer)
			checkMember(t, doc, "kept-shorter", shorter)
			checkNoLeak(t, buf.Bytes(), leak)
		})
	}
}
