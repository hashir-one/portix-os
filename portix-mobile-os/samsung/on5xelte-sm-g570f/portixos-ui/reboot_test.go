//go:build linux

package main

import (
	"bytes"
	"testing"
)

func TestPrepareRebootArg(t *testing.T) {
	buf, err := prepareRebootArg("recovery")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	want := []byte("recovery\x00")
	if !bytes.Equal(buf, want) {
		t.Fatalf("got %q, want %q", buf, want)
	}
	if _, err := prepareRebootArg("   "); err == nil {
		t.Fatalf("expected error on empty reboot arg")
	}
}

func TestRebootWithArgCallsHook(t *testing.T) {
	orig := rebootSyscallFn
	defer func() { rebootSyscallFn = orig }()

	var got []byte
	rebootSyscallFn = func(argBuf []byte) error {
		got = append([]byte(nil), argBuf...)
		return nil
	}
	if err := rebootWithArg("recovery"); err != nil {
		t.Fatalf("rebootWithArg failed: %v", err)
	}
	if !bytes.Equal(got, []byte("recovery\x00")) {
		t.Fatalf("got %q, want %q", got, []byte("recovery\x00"))
	}
}
