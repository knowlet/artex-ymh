//go:build windows

package server

import (
	"encoding/binary"
	"errors"

	"golang.org/x/sys/windows"
)

func windowsReparseTag(handle windows.Handle) (uint32, error) {
	buf := make([]byte, windows.MAXIMUM_REPARSE_DATA_BUFFER_SIZE)
	var n uint32
	err := windows.DeviceIoControl(handle, windows.FSCTL_GET_REPARSE_POINT, nil, 0, &buf[0], uint32(len(buf)), &n, nil)
	if err != nil {
		return 0, err
	}
	if n < 4 {
		return 0, errors.New("task archive reparse point is truncated")
	}
	return binary.LittleEndian.Uint32(buf[:4]), nil
}
