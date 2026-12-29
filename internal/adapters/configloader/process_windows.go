package configloader

import (
	"os"
	"syscall"
)

const (
	// Why: package syscall does not name these two values of the Windows API.
	errLockHeld    = syscall.Errno(32)
	createNoWindow = 0x08000000
)

func openLocked(path string, mode lockMode) (*os.File, error) {
	name, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	// Why: Windows refuses an open that the share mode of another handle does not allow, which makes the open the lock.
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
