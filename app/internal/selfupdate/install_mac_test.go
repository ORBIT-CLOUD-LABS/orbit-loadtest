//go:build !windows

package selfupdate

import (
	"strings"
	"testing"
)

func TestBundlePath(t *testing.T) {
	p, err := BundlePath("/Applications/ORBIT Load Test.app/Contents/MacOS/orbit-loadtest")
	if err != nil || p != "/Applications/ORBIT Load Test.app" {
		t.Fatalf("got %q %v", p, err)
	}
	if _, err := BundlePath("/tmp/orbit-loadtest"); err == nil {
		t.Fatal("want error outside .app")
	}
}

func TestSwapScriptQuotes(t *testing.T) {
	s := SwapScript(42, "/Applications/ORBIT Load Test.app", "/tmp/x/ORBIT Load Test.app")
	for _, want := range []string{"kill -0 42", "'/Applications/ORBIT Load Test.app'", "xattr -dr com.apple.quarantine", "open '/Applications/ORBIT Load Test.app'"} {
		if !strings.Contains(s, want) {
			t.Errorf("script missing %q:\n%s", want, s)
		}
	}
}
