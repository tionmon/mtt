//go:build unix

package fsutil

import (
	"fmt"
	"os"
	"syscall"
)

func StatMeta(path string) (FileMeta, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return FileMeta{}, err
	}
	meta := FileMeta{
		Size:          fi.Size(),
		ModTime:       fi.ModTime(),
		HardlinkCount: 1,
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && st != nil {
		meta.HardlinkCount = uint64(st.Nlink)
		meta.DeviceID = fmt.Sprintf("unix-dev-%d", st.Dev)
	}
	return meta, nil
}

func ApplyReadablePermissions(path string) error {
	return os.Chmod(path, 0o644)
}
