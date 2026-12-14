//go:build !windows

package main

import "errors"

func protect(b []byte) ([]byte, error) { return nil, errors.New("encrypted key storage needs Windows") }
func unprotect(b []byte) ([]byte, error) {
	return nil, errors.New("encrypted key storage needs Windows")
}
