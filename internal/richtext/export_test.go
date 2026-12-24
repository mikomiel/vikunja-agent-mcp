package richtext

import (
	"testing"
	"time"
)

// NoTimeLimit makes the result of a conversion independent of the speed of the
// machine. A test that calls it must not be parallel.
func NoTimeLimit(t *testing.T) {
	before := maxTime
	maxTime = time.Hour
	t.Cleanup(func() { maxTime = before })
}
