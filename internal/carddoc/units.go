package carddoc

// MMToPt converts millimetres to PostScript points: mm * 72 / 25.4.
func MMToPt(mm float64) float64 {
	return mm * 72 / 25.4
}

// PtToMM converts PostScript points to millimetres: pt * 25.4 / 72.
func PtToMM(pt float64) float64 {
	return pt * 25.4 / 72
}
