package platform

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"os"
	"github.com/QiuXiaoye1112/xrayctl/internal/config"
)

type fakeRunner struct {
	handler func(name string, args ...string) (CmdResult, error)
}

func (f fakeRunner) Run(_ context.Context, name string, args ...string) (CmdResult, error) {
	return f.handler(name, args...)
}

func (f fakeRunner) LookPath(file string) (string, error) { return "/usr/bin/" + file, nil }

func TestInitSystemAndServiceCalls(t *testing.T) {
	initDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(initDir, "xray"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	paths := &config.Paths{
		ServiceName:      "xray",
		OpenRCInitDir:    initDir,
		OpenRCService:    filepath.Join(initDir, "xray"),
		PlatformOverride: "openrc",
		Testing:          true,
	}
	var calls []string
	fake := fakeRunner{
		handler: func(name string, args ...string) (CmdResult, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			if name == "rc-service" && len(args) >= 2 && args[1] == "status" {
				return CmdResult{Stdout: " * status: started\n"}, nil
			}
			return CmdResult{}, nil
		},
	}
	m := New(paths, fake)
	if m.DetectInitSystem() != InitOpenRC {
		t.Fatalf("DetectInitSystem = %v, want openrc", m.DetectInitSystem())
	}
	if !m.ServiceIsActive("xray") {
		t.Fatal("expected openrc service to be reported active")
	}
	if err := m.ServiceEnable("xray"); err != nil {
		t.Fatalf("ServiceEnable: %v", err)
	}
	if len(calls) < 2 {
		t.Fatalf("expected recorded calls, got %v", calls)
	}
}

func TestFileLockExclusivity(t *testing.T) {
	lockPath := filepath.Join(t.TempDir(), "test.lock")
	l1, err := AcquireLock(lockPath, 1, 10)
	if err != nil {
		t.Fatalf("first AcquireLock failed: %v", err)
	}
	if _, err := AcquireLock(lockPath, 0, 10); err == nil {
		l1.Release()
		t.Fatal("expected second AcquireLock to fail while held")
	}
	l1.Release()
	l2, err := AcquireLock(lockPath, 1, 10)
	if err != nil {
		t.Fatalf("AcquireLock after Release failed: %v", err)
	}
	l2.Release()
}

func TestParseSockets(t *testing.T) {
	ssOut := "tcp LISTEN 0 4096 0.0.0.0:443 0.0.0.0:*\nudp UNCONN 0 0 [::]:8443 [::]:*\n"
	socks := parseSSOutput(ssOut)
	if len(socks) != 2 {
		t.Fatalf("parseSSOutput len = %d, want 2: %+v", len(socks), socks)
	}
	if socks[0].Proto != "tcp" || socks[0].Port != 443 {
		t.Fatalf("unexpected first socket: %+v", socks[0])
	}
	if socks[1].Proto != "udp" || socks[1].Port != 8443 {
		t.Fatalf("unexpected second socket: %+v", socks[1])
	}
	if ip := decodeProcHexIP("0100007F", false); ip != "127.0.0.1" {
		t.Fatalf("decodeProcHexIP v4 = %q", ip)
	}
	if ip := decodeProcHexIP("00000000000000000000000001000000", true); ip != "::1" {
		t.Fatalf("decodeProcHexIP v6 = %q", ip)
	}
}
