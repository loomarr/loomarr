//go:build race

package fillerroom

// raceEnabled is true when the tests run under -race. CI runs this package twice, with and without
// it (scripts/go-race-policy.sh RACE_AND_PLAIN): the simulated month runs in the plain run only.
const raceEnabled = true
