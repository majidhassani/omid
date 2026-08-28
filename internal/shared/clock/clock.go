// Package clock carries the time source the application layer shares. Domain
// constructors take an explicit instant instead of reading the wall clock, so
// a test can pin "now" for the whole request path and behaviour never depends
// on the calendar date the suite happens to run on.
package clock

import "time"

// Clock reports the current instant. Production uses System; tests pin it.
type Clock func() time.Time

// System is the production clock.
func System() time.Time { return time.Now() }

// Fixed returns a clock that always reports the same instant.
func Fixed(at time.Time) Clock {
	return func() time.Time { return at }
}

// Now falls back to the wall clock so a zero-valued service still works.
func (c Clock) Now() time.Time {
	if c == nil {
		return time.Now()
	}
	return c()
}

// UTC is Now in UTC, which is what every stored timestamp uses.
func (c Clock) UTC() time.Time { return c.Now().UTC() }

// Or returns the receiver, or the fallback when the receiver is unset.
func (c Clock) Or(fallback Clock) Clock {
	if c != nil {
		return c
	}
	if fallback != nil {
		return fallback
	}
	return System
}
