package storage

import (
	"errors"
	"os"
	"syscall"
)

func claimGuard(path string) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path + ".claim")
	if err != nil {
		return nil, err
	}
	const deleteOnClose = 0x04000000
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL|deleteOnClose, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

func ownerGone(pid int) bool {
	const queryLimitedInformation = 0x1000
	const invalidParameter = syscall.Errno(87)
	const stillActive = 259
	handle, err := syscall.OpenProcess(queryLimitedInformation, false, uint32(pid))
	if err != nil {
		return errors.Is(err, invalidParameter)
	}
	defer syscall.CloseHandle(handle)
	var exitCode uint32
	return syscall.GetExitCodeProcess(handle, &exitCode) == nil && exitCode != stillActive
}
