//go:build !windows

package main

import "errors"

func protectKey(key string) ([]byte, error) {
	return nil, errors.New("preview mode does not persist keys")
}
func unprotectKey(data []byte) (string, error) {
	return "", errors.New("preview mode does not persist keys")
}
