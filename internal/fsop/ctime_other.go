//go:build !linux

package fsop

import "syscall"

// ctimeOf is not available under one name outside Linux, the platform this app
// ships on. The other fields of a stamp still apply.
func ctimeOf(*syscall.Stat_t) int64 { return 0 }
