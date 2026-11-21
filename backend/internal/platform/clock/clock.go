package clock

import "time"

// Clock abstracts time retrieval for deterministic testing of SLA and retry policies.
type Clock interface {
	Now() time.Time
}

// RealClock returns the current system time in UTC.
type RealClock struct{}

// Now returns time.Now().UTC().
func (RealClock) Now() time.Time {
	return time.Now().UTC()
}
