//go:build !race

package fillerroom

// raceEnabled is true when the tests run under -race (race_on_test.go).
const raceEnabled = false
