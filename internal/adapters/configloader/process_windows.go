package configloader

import (
	"os"
	"syscall"
)

const (
	errorSharingViolation = syscall.Errno(32)
	errLockHeld           = errorSharingViolation
	createNoWindow        = 0x08000000
)

func openLocked(path string, mode lockMode) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Share mode as a lock: https://learn.microsoft.com/en-us/windows/win32/api/fileapi/nf-fileapi-createfilew
	share := uint32(syscall.FILE_SHARE_READ)
	if mode == lockExclusive {
		share = 0
	}
	handle, err := syscall.CreateFile(name, syscall.GENERIC_READ, share, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(handle), path), nil
}

func detachedProcess() *syscall.SysProcAttr {
	return &syscall.SysProcAttr{CreationFlags: createNoWindow | syscall.CREATE_NEW_PROCESS_GROUP}
}
