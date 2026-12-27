package config

import (
	"path/filepath"
	"testing"
)

func TestAndroidEnvOverrides(t *testing.T) {
	tmp := t.TempDir()
	t.Setenv("PORTIX_MODE", ModeAndroid)
	t.Setenv("PORTIX_DATA_DIR", tmp)
	t.Setenv("PORTIX_CLOUDFLARED_BIN", "/data/lib/libcloudflared.so")
	t.Setenv("PORTIX_ADB_ADDR", "127.0.0.1:5555")

	cfg := DefaultConfig()
	if cfg.Mode != ModeAndroid {
		t.Fatalf("expected android mode, got %s", cfg.Mode)
	}
	if cfg.DataDir != tmp {
		t.Fatalf("expected data dir %s, got %s", tmp, cfg.DataDir)
	}
	if cfg.DBPath != filepath.Join(tmp, "panel.db") {
		t.Fatalf("unexpected db path: %s", cfg.DBPath)
	}
	if cfg.LogDir != filepath.Join(tmp, "logs") {
		t.Fatalf("unexpected log dir: %s", cfg.LogDir)
	}
	if cfg.CloudflaredBin != "/data/lib/libcloudflared.so" {
		t.Fatalf("unexpected cloudflared bin: %s", cfg.CloudflaredBin)
	}
	if cfg.DockerVMDir != filepath.Join(tmp, "docker-vm") {
		t.Fatalf("unexpected docker vm dir: %s", cfg.DockerVMDir)
	}
	if cfg.DockerVMRamMB != DefaultDockerVMRam || cfg.DockerVMCPUs != DefaultDockerVMCPUs {
		t.Fatalf("unexpected default VM resources: %d MB / %d CPUs", cfg.DockerVMRamMB, cfg.DockerVMCPUs)
	}
}

func TestEffectiveDockerHost(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")

	cfg := &Config{Mode: ModeLinux}
	if got := cfg.EffectiveDockerHost(); got != "unix:///var/run/docker.sock" {
		t.Fatalf("linux default: got %q", got)
	}

	cfg = &Config{Mode: ModeAndroid, DockerMode: "auto"}
	if got := cfg.EffectiveDockerHost(); got != "tcp://127.0.0.1:2375" {
		t.Fatalf("android auto: got %q", got)
	}

	cfg = &Config{Mode: ModeAndroid, DockerMode: "remote", DockerHost: "tcp://10.0.0.5:2375"}
	if got := cfg.EffectiveDockerHost(); got != "tcp://10.0.0.5:2375" {
		t.Fatalf("android remote: got %q", got)
	}

	cfg = &Config{Mode: ModeAndroid, DockerMode: "vm", DockerHost: "tcp://10.0.0.5:2375"}
	if got := cfg.EffectiveDockerHost(); got != "tcp://127.0.0.1:2375" {
		t.Fatalf("android vm override: got %q", got)
	}

	cfg = &Config{Mode: ModeAndroid, DockerMode: "disabled", DockerHost: "tcp://10.0.0.5:2375"}
	if got := cfg.EffectiveDockerHost(); got != "" {
		t.Fatalf("android disabled: got %q", got)
	}
}
