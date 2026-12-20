//go:build unix

package fileperm

import (
	"os"
	"syscall"
)

func fileOwnedByCurrentUser(_ string, info os.FileInfo) (bool, error) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok {
		return true, nil
	}
	return uint32(st.Uid) == uint32(os.Geteuid()), nil
}
