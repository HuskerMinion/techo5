package speaker

// tone renders a note with the board's cap as though it applied (the cap's own math); whether it
// applies now is Player.toneCapAt's, tested apart.
func tone(n Note, level float64) []int16 { return toneCapped(n, level, tonePeakCap()) }
