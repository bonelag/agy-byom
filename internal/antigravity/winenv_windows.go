//go:build windows

package antigravity

import (
	"fmt"
	"syscall"
	"unsafe"
)

const (
	hkeyCurrentUser = uintptr(0x80000001)
	keyQueryValue   = 0x0001
	keySetValue     = 0x0002
	regSZ           = 1
	errFileNotFound = syscall.Errno(2)

	hwndBroadcast   = uintptr(0xffff)
	wmSettingChange = 0x001A
	smtoAbortIfHung = 0x0002
)

var (
	advapi32            = syscall.NewLazyDLL("advapi32.dll")
	procRegOpenKeyExW   = advapi32.NewProc("RegOpenKeyExW")
	procRegQueryValueEx = advapi32.NewProc("RegQueryValueExW")
	procRegSetValueEx   = advapi32.NewProc("RegSetValueExW")
	procRegDeleteValue  = advapi32.NewProc("RegDeleteValueW")
	procRegCloseKey     = advapi32.NewProc("RegCloseKey")

	user32                  = syscall.NewLazyDLL("user32.dll")
	procSendMessageTimeoutW = user32.NewProc("SendMessageTimeoutW")
)

type registryWindowsEnvStore struct{}

func defaultWindowsEnvStore() windowsEnvStore {
	return registryWindowsEnvStore{}
}

func openUserEnvKey(access uint32) (syscall.Handle, error) {
	subKey, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return 0, err
	}
	var hKey syscall.Handle
	r1, _, _ := procRegOpenKeyExW.Call(
		hkeyCurrentUser,
		uintptr(unsafe.Pointer(subKey)),
		0,
		uintptr(access),
		uintptr(unsafe.Pointer(&hKey)),
	)
	if r1 != 0 {
		return 0, fmt.Errorf("RegOpenKeyExW(HKCU\\Environment): %w", syscall.Errno(r1))
	}
	return hKey, nil
}

func (registryWindowsEnvStore) Get(name string) (string, bool, error) {
	hKey, err := openUserEnvKey(keyQueryValue)
	if err != nil {
		return "", false, err
	}
	defer procRegCloseKey.Call(uintptr(hKey))

	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return "", false, err
	}
	var valType uint32
	var dataLen uint32
	r1, _, _ := procRegQueryValueEx.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&valType)),
		0,
		uintptr(unsafe.Pointer(&dataLen)),
	)
	if syscall.Errno(r1) == errFileNotFound {
		return "", false, nil
	}
	if r1 != 0 {
		return "", false, fmt.Errorf("RegQueryValueExW(%s): %w", name, syscall.Errno(r1))
	}
	if dataLen == 0 {
		return "", true, nil
	}
	buf := make([]uint16, (dataLen+1)/2)
	r1, _, _ = procRegQueryValueEx.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		uintptr(unsafe.Pointer(&valType)),
		uintptr(unsafe.Pointer(&buf[0])),
		uintptr(unsafe.Pointer(&dataLen)),
	)
	if r1 != 0 {
		return "", false, fmt.Errorf("RegQueryValueExW(%s) read: %w", name, syscall.Errno(r1))
	}
	return syscall.UTF16ToString(buf), true, nil
}

func (registryWindowsEnvStore) Set(name, value string) error {
	hKey, err := openUserEnvKey(keySetValue)
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(uintptr(hKey))

	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	u16, err := syscall.UTF16FromString(value)
	if err != nil {
		return err
	}
	byteLen := uint32(len(u16) * 2)
	r1, _, _ := procRegSetValueEx.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(namePtr)),
		0,
		regSZ,
		uintptr(unsafe.Pointer(&u16[0])),
		uintptr(byteLen),
	)
	if r1 != 0 {
		return fmt.Errorf("RegSetValueExW(%s): %w", name, syscall.Errno(r1))
	}
	return nil
}

func (registryWindowsEnvStore) Delete(name string) error {
	hKey, err := openUserEnvKey(keySetValue)
	if err != nil {
		return err
	}
	defer procRegCloseKey.Call(uintptr(hKey))

	namePtr, err := syscall.UTF16PtrFromString(name)
	if err != nil {
		return err
	}
	r1, _, _ := procRegDeleteValue.Call(
		uintptr(hKey),
		uintptr(unsafe.Pointer(namePtr)),
	)
	if syscall.Errno(r1) == errFileNotFound {
		return nil
	}
	if r1 != 0 {
		return fmt.Errorf("RegDeleteValueW(%s): %w", name, syscall.Errno(r1))
	}
	return nil
}

func (registryWindowsEnvStore) Broadcast() error {
	envPtr, err := syscall.UTF16PtrFromString("Environment")
	if err != nil {
		return err
	}
	var res uintptr
	procSendMessageTimeoutW.Call(
		hwndBroadcast,
		wmSettingChange,
		0,
		uintptr(unsafe.Pointer(envPtr)),
		smtoAbortIfHung,
		2000,
		uintptr(unsafe.Pointer(&res)),
	)
	return nil
}
