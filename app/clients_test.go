package main

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckClients(t *testing.T) {
	look := func(name string) (string, error) {
		if name == "ssh" {
			return `C:\Windows\System32\OpenSSH\ssh.exe`, nil
		}
		return "", errors.New("not found")
	}
	got := checkClients(look, func(string) string { return "OpenSSH_for_Windows_9.5p1" }, "windows")
	if len(got) != 2 || !got[0].OK || got[0].Version == "" || got[0].Hint != "" {
		t.Fatalf("ssh = %+v", got[0])
	}
	if got[1].OK || !strings.Contains(got[1].Hint, "OpenSSH 클라이언트") {
		t.Fatalf("ssh-keygen = %+v", got[1])
	}
}
