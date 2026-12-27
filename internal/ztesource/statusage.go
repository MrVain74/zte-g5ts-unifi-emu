package ztesource

import "time"

// CacheAge reports how old the login-only field subset (the cache filled by readAll) is.
// ok is false before the first successful cached read. It is read-only: it only exposes an
// existing in-memory timestamp and performs no device I/O. Used by the agent's -status-file
// so a reader can tell the live fields from the cached ones.
func (u *UbusSource) CacheAge() (time.Duration, bool) {
	if u.cachedAt.IsZero() {
		return 0, false
	}
	return u.now().Sub(u.cachedAt), true
}
