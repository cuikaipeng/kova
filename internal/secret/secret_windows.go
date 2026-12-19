//go:build windows

package secret

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	credTypeGeneric         = 1
	credPersistLocalMachine = 2
)

type winCredential struct {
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

var (
	advapi32       = windows.NewLazySystemDLL("advapi32.dll")
	procCredReadW  = advapi32.NewProc("CredReadW")
	procCredWriteW = advapi32.NewProc("CredWriteW")
	procCredDelete = advapi32.NewProc("CredDeleteW")
	procCredFree   = advapi32.NewProc("CredFree")
)

type windowsStore struct{ service string }

func platformStore() Store { return &windowsStore{service: Service} }

func (s *windowsStore) target(key string) string { return s.service + "/" + key }

func (s *windowsStore) Get(key string) (string, error) {
	if key == "" {
		return "", fmt.Errorf("credential manager: empty key")
	}
	target, err := windows.UTF16PtrFromString(s.target(key))
	if err != nil {
		return "", err
	}
	var cred *winCredential
	r1, _, e1 := procCredReadW.Call(
		uintptr(unsafe.Pointer(target)),
		uintptr(credTypeGeneric),
		0,
		uintptr(unsafe.Pointer(&cred)),
	)
	if r1 == 0 {
		if errors.Is(e1, syscall.Errno(windows.ERROR_NOT_FOUND)) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("credential manager get: %w", e1)
	}
	defer procCredFree.Call(uintptr(unsafe.Pointer(cred)))
	if cred.CredentialBlob == nil || cred.CredentialBlobSize == 0 {
		return "", nil
	}
	blob := unsafe.Slice(cred.CredentialBlob, cred.CredentialBlobSize)
	return string(blob), nil
}

func (s *windowsStore) Set(key, value string) error {
	if key == "" {
		return fmt.Errorf("credential manager: empty key")
	}
	target, err := windows.UTF16PtrFromString(s.target(key))
	if err != nil {
		return err
	}
	user, err := windows.UTF16PtrFromString(key)
	if err != nil {
		return err
	}
	blob := []byte(value)
	var blobPtr *byte
	if len(blob) > 0 {
		blobPtr = &blob[0]
	}
	cred := winCredential{
		Type:               credTypeGeneric,
		TargetName:         target,
		CredentialBlobSize: uint32(len(blob)),
		CredentialBlob:     blobPtr,
		Persist:            credPersistLocalMachine,
		UserName:           user,
	}
	r1, _, e1 := procCredWriteW.Call(uintptr(unsafe.Pointer(&cred)), 0)
	if r1 == 0 {
		return fmt.Errorf("credential manager set: %w", e1)
	}
	return nil
}

func (s *windowsStore) Delete(key string) error {
	if key == "" {
		return fmt.Errorf("credential manager: empty key")
	}
	target, err := windows.UTF16PtrFromString(s.target(key))
	if err != nil {
		return err
	}
	r1, _, e1 := procCredDelete.Call(
		uintptr(unsafe.Pointer(target)),
		uintptr(credTypeGeneric),
		0,
	)
	if r1 == 0 {
		if errors.Is(e1, syscall.Errno(windows.ERROR_NOT_FOUND)) {
			return ErrNotFound
		}
		return fmt.Errorf("credential manager delete: %w", e1)
	}
	return nil
}
