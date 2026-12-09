//go:build windows

package remote

// muxOpts는 비어 있다. Windows의 OpenSSH는 연결 나눠 쓰기(ControlMaster)를 지원하지
// 않아, 켜면 접속마다 실패한다. 호출마다 새로 접속한다.
var muxOpts []string
