//go:build !darwin && !freebsd && !netbsd

package timeline

import "syscall"

func changeTime(st *syscall.Stat_t) (int64, int64) {
	return int64(st.Ctim.Sec), int64(st.Ctim.Nsec)
}
