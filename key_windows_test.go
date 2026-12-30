//go:build windows

package main

import (
	"bytes"
	"testing"
)

func TestWindowsDPAPIRoundTrip(t *testing.T) {
	plain := "test-only-key"
	cipher, e := protectKey(plain)
	if e != nil {
		t.Fatal(e)
	}
	if bytes.Contains(cipher, []byte(plain)) {
		t.Fatal("plaintext in cipher")
	}
	actual, e := unprotectKey(cipher)
	if e != nil || actual != plain {
		t.Fatal(e)
	}
}
