package main

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/user"
	"strconv"
)

// socketMode는 API 소켓 권한이다. 유닉스 소켓은 쓰기 권한이 있어야 붙으므로 소유자(실행 서버)와
// 그룹만 붙는다. API에 인증이 없어 같은 io의 다른 계정(분석 계정 등)이 작업을 넣지 못하게 한다.
const socketMode fs.FileMode = 0o660

// listenSocket은 path에 API 유닉스 소켓을 열고 그룹을 group으로, 권한을 socketMode로 둔다.
// group이 비면 실행 서버 계정의 그룹 그대로다. 지난 실행이 남긴 소켓 파일은 지우고 다시 연다.
// 소켓이 아닌 파일이 그 자리에 있으면 지우지 않고 오류다.
func listenSocket(path, group string) (net.Listener, error) {
	gid := -1
	if group != "" {
		g, err := user.LookupGroup(group)
		if err != nil {
			return nil, fmt.Errorf("-socket-group %q: %w", group, err)
		}
		if gid, err = strconv.Atoi(g.Gid); err != nil {
			return nil, fmt.Errorf("-socket-group %q: %w", group, err)
		}
	}
	if st, err := os.Lstat(path); err == nil {
		if st.Mode().Type() != fs.ModeSocket {
			return nil, fmt.Errorf("-socket %s: 소켓이 아닌 파일이 있습니다", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	// 만든 직후 권한은 umask를 따른다(systemd 기본 0022 → 0755, 그룹·다른 계정은 쓰기가 없어 붙지 못함).
	// 그룹을 먼저 바꾼 뒤 그룹 쓰기를 연다.
	if err := os.Chown(path, -1, gid); err != nil {
		ln.Close()
		return nil, fmt.Errorf("-socket %s 그룹 바꾸기: %w", path, err)
	}
	if err := os.Chmod(path, socketMode); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}
