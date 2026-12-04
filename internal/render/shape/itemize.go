package shape

// ScriptCommon is the script of an item that holds no character of a real
// script: digits, spaces and punctuation only.
const ScriptCommon = "Zyyy"

// Item is one itemised stretch of a paragraph: one script at one bidi level.
type Item struct {
	Start  int // byte range in the text
	End    int
	Script string // ISO 15924, or ScriptCommon
	Dir    Direction
}

// Itemize splits text by bidi level (UAX #9) and by script, without any font,
// and returns the items in visual order. Common and inherited characters join
// the script before them, or the first real script when they lead the text. It
// fails with ErrInput for an invalid direction, a text longer than MaxTextBytes,
// invalid UTF-8, or a control character or line separator.
func Itemize(text string, dir Direction) ([]Item, error) {
	panic("harness:stub phase-06")
}
