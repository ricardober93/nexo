// Package clock provides the system clock used by the composition root.
package clock

import "time"

// System is a clock backed by the operating system clock in UTC.
type System struct{}

// Now returns the current time in UTC.
func (System) Now() time.Time {
	return time.Now().UTC()
}
