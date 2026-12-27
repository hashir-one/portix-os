package svc

import (
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestProcessSupervisorLifecycle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell test runs on Linux/Android")
	}
	dir := t.TempDir()
	sup := NewProcessSupervisor(filepath.Join(dir, "logs"), filepath.Join(dir, "pids"))
	defer sup.Shutdown()

	sup.Register(ServiceSpec{
		Name:    "test-echo",
		Command: "/bin/sh",
		Args:    []string{"-c", "echo boot-ok; sleep 30"},
	})

	if err := sup.Start("test-echo"); err != nil {
		t.Fatalf("start failed: %v", err)
	}
	active, status := sup.IsActive("test-echo")
	if !active || status != "active" {
		t.Fatalf("expected active, got active=%v status=%s", active, status)
	}
	time.Sleep(300 * time.Millisecond)

	logs, err := sup.TailLogs("test-echo", 10)
	if err != nil {
		t.Fatalf("tail logs failed: %v", err)
	}
	if !strings.Contains(logs, "boot-ok") {
		t.Fatalf("expected boot-ok in logs, got %q", logs)
	}

	if err := sup.Stop("test-echo"); err != nil {
		t.Fatalf("stop failed: %v", err)
	}
	active, _ = sup.IsActive("test-echo")
	if active {
		t.Fatalf("expected inactive after stop")
	}
}

func TestRegisterAndUnknownService(t *testing.T) {
	dir := t.TempDir()
	sup := NewProcessSupervisor(filepath.Join(dir, "logs"), filepath.Join(dir, "pids"))
	if err := sup.Start("missing"); err == nil {
		t.Fatal("expected error for unregistered service")
	}
	if active, status := sup.IsActive("missing"); active || status != "not-registered" {
		t.Fatalf("unexpected status: %v %s", active, status)
	}
}
