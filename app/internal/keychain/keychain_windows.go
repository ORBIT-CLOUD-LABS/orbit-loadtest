//go:build windows

package keychain

import (
	"errors"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows 자격 증명 관리자(Credential Manager)의 일반 자격 증명으로 둔다.
// 대상 이름은 Mac 키체인의 서비스 이름과 같게 써서 어느 OS든 같은 이름으로 찾는다.
const (
	credTypeGeneric         = 1
	credPersistLocalMachine = 2
)

var (
	advapi32        = windows.NewLazySystemDLL("advapi32.dll")
	procCredReadW   = advapi32.NewProc("CredReadW")
	procCredWriteW  = advapi32.NewProc("CredWriteW")
	procCredDeleteW = advapi32.NewProc("CredDeleteW")
	procCredFree    = advapi32.NewProc("CredFree")
)

// credential은 Win32 CREDENTIALW다.
type credential struct {
	Flags              uint32
	Type               uint32
	TargetName         *uint16
	Comment            *uint16
	LastWritten        windows.Filetime
	CredentialBlobSize uint32
	CredentialBlob     *byte
	Persist            uint32
	AttributeCount     uint32
	Attributes         uintptr
	TargetAlias        *uint16
	UserName           *uint16
}

// Get은 저장된 토큰을 반환한다. 없으면 빈 문자열이다.
func (it Item) Get() (string, error) {
	target, err := windows.UTF16PtrFromString(it.service)
	if err != nil {
		return "", err
	}
	var c *credential
	r, _, callErr := procCredReadW.Call(uintptr(unsafe.Pointer(target)), credTypeGeneric, 0, uintptr(unsafe.Pointer(&c)))
	if r == 0 {
		if errors.Is(callErr, windows.ERROR_NOT_FOUND) {
			return "", nil
		}
		return "", fmt.Errorf("자격 증명 읽기: %w", callErr)
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(c)))
	if c.CredentialBlobSize == 0 {
		return "", nil
	}
	return string(unsafe.Slice(c.CredentialBlob, c.CredentialBlobSize)), nil
}

// Set은 토큰을 저장한다. 있으면 바꾼다.
func (it Item) Set(token string) error {
	if token == "" {
		return fmt.Errorf("토큰이 비어 있다")
	}
	target, err := windows.UTF16PtrFromString(it.service)
	if err != nil {
		return err
	}
	user, err := windows.UTF16PtrFromString(it.account)
	if err != nil {
		return err
	}
	blob := []byte(token)
	c := credential{
		Type:               credTypeGeneric,
		TargetName:         target,
		CredentialBlobSize: uint32(len(blob)),
		CredentialBlob:     &blob[0],
		Persist:            credPersistLocalMachine,
		UserName:           user,
	}
	if r, _, callErr := procCredWriteW.Call(uintptr(unsafe.Pointer(&c)), 0); r == 0 {
		return fmt.Errorf("자격 증명 저장: %w", callErr)
	}
	return nil
}

// Delete는 토큰을 지운다.
func (it Item) Delete() error {
	target, err := windows.UTF16PtrFromString(it.service)
	if err != nil {
		return err
	}
	if r, _, callErr := procCredDeleteW.Call(uintptr(unsafe.Pointer(target)), credTypeGeneric, 0); r == 0 && !errors.Is(callErr, windows.ERROR_NOT_FOUND) {
		return fmt.Errorf("자격 증명 지우기: %w", callErr)
	}
	return nil
}
