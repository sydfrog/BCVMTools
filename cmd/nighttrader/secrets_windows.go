//go:build windows

package main

import (
	"errors"
	"syscall"
	"unsafe"
)

// Windows DPAPI: the data can only be decrypted by the same Windows user on the same machine.
var (
	crypt32       = syscall.NewLazyDLL("crypt32.dll")
	kernel32      = syscall.NewLazyDLL("kernel32.dll")
	procProtect   = crypt32.NewProc("CryptProtectData")
	procUnprotect = crypt32.NewProc("CryptUnprotectData")
	procLocalFree = kernel32.NewProc("LocalFree")
)

type dataBlob struct {
	cb   uint32
	data *byte
}

func blobOf(b []byte) dataBlob {
	if len(b) == 0 {
		return dataBlob{}
	}
	return dataBlob{cb: uint32(len(b)), data: &b[0]}
}

func dpapi(proc *syscall.LazyProc, in []byte) ([]byte, error) {
	src := blobOf(in)
	var out dataBlob
	r, _, err := proc.Call(uintptr(unsafe.Pointer(&src)), 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return nil, errors.New("Windows data protection failed: " + err.Error())
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.data)))
	res := make([]byte, out.cb)
	copy(res, unsafe.Slice(out.data, out.cb))
	return res, nil
}

func protect(b []byte) ([]byte, error)   { return dpapi(procProtect, b) }
func unprotect(b []byte) ([]byte, error) { return dpapi(procUnprotect, b) }
