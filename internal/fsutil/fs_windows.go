//go:build windows

package fsutil

import (
	"os"
	"path/filepath"
	"strings"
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
	abs, err := filepath.Abs(path)
	if err == nil {
		meta.DeviceID = strings.ToUpper(filepath.VolumeName(abs))
	}

	if !fi.IsDir() {
		const fileReadAttributes = 0x0080
		if ptr, err := syscall.UTF16PtrFromString(path); err == nil {
			h, err := syscall.CreateFile(
				ptr,
				fileReadAttributes,
				syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
				nil,
				syscall.OPEN_EXISTING,
				syscall.FILE_ATTRIBUTE_NORMAL,
				0,
			)
			if err == nil {
				defer syscall.CloseHandle(h)
				var info syscall.ByHandleFileInformation
				if err := syscall.GetFileInformationByHandle(h, &info); err == nil {
					meta.HardlinkCount = uint64(info.NumberOfLinks)
					if info.VolumeSerialNumber != 0 {
						meta.DeviceID = "win-vol-" + syscall.UTF16ToString([]uint16{}) + formatUint32(info.VolumeSerialNumber)
					}
				}
			}
		}
	}
	return meta, nil
}

func ApplyReadablePermissions(_ string) error {
	return nil
}

func formatUint32(v uint32) string {
	const hexDigits = "0123456789abcdef"
	buf := make([]byte, 8)
	for i := 7; i >= 0; i-- {
		buf[i] = hexDigits[v&0xf]
		v >>= 4
	}
	return string(buf)
}
