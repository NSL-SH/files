package fsop

import "syscall"

// ctimeOf is when the inode last changed. Unlike the modification time, no program
// can set it back.
func ctimeOf(st *syscall.Stat_t) int64 { return st.Ctim.Nano() }
