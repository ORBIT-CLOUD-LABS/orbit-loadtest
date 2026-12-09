//go:build !windows

package remote

// muxOpts는 연결 하나를 여러 호출이 나눠 쓰게 한다.
var muxOpts = []string{
	"-o", "ControlMaster=auto",
	"-o", "ControlPath=~/.ssh/orbit-loadtest-%C",
	"-o", "ControlPersist=120",
}
