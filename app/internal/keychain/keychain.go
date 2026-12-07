// Package keychain은 Grafana 토큰을 macOS 키체인에 둔다. macOS의 security
// 명령을 쓴다.
package keychain

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

const (
	service = "orbit-loadtest-grafana"
	account = "grafana"
)

// Get은 저장된 토큰을 반환한다. 없으면 빈 문자열이다.
func Get() (string, error) {
	out, err := exec.Command("security", "find-generic-password", "-s", service, "-a", account, "-w").Output()
	if err != nil {
		var ee *exec.ExitError
		if asExit(err, &ee) && ee.ExitCode() == 44 { // errSecItemNotFound
			return "", nil
		}
		return "", fmt.Errorf("키체인 읽기: %w", err)
	}
	return strings.TrimRight(string(out), "\n"), nil
}

// Set은 토큰을 저장한다. 있으면 바꾼다. security는 터미널이 없으면 -w 값을
// 물을 수 없어 인자로 넘긴다. 실행되는 잠깐 동안 이 Mac의 프로세스 목록에만
// 보인다.
func Set(token string) error {
	if token == "" {
		return fmt.Errorf("토큰이 비어 있다")
	}
	cmd := exec.Command("security", "add-generic-password", "-U", "-s", service, "-a", account, "-w", token)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("키체인 저장: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return nil
}

// Delete는 토큰을 지운다.
func Delete() error {
	err := exec.Command("security", "delete-generic-password", "-s", service, "-a", account).Run()
	var ee *exec.ExitError
	if err != nil && asExit(err, &ee) && ee.ExitCode() == 44 {
		return nil
	}
	return err
}

func asExit(err error, target **exec.ExitError) bool {
	e, ok := err.(*exec.ExitError)
	if ok {
		*target = e
	}
	return ok
}
