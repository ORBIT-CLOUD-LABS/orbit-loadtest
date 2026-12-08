// Package keychain은 Grafana 토큰과 OTA 관리자 토큰을 macOS 키체인에 둔다.
// macOS의 security 명령을 쓴다.
package keychain

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
)

// Item은 키체인 항목 하나다.
type Item struct{ service, account string }

var (
	// Grafana는 annotation을 쓰는 Grafana 서비스 계정 토큰이다.
	Grafana = Item{"orbit-loadtest-grafana", "grafana"}
	// OTAAdmin은 서버에서 차량을 지우는 OTA 서버 관리자 토큰이다.
	OTAAdmin = Item{"orbit-loadtest-ota-admin", "ota-admin"}
	// GitHubPAT는 orbit-infrastructure의 orbit-ssh-setup.sh가 넣는 GitHub PAT다.
	// Vault 토큰이 만료됐을 때 GitHub 로그인에 쓴다. 이 앱은 읽기만 한다.
	GitHubPAT = Item{"orbit-github-pat", ""}
)

// Get은 저장된 토큰을 반환한다. 없으면 빈 문자열이다.
func (it Item) Get() (string, error) {
	service, account := it.service, it.account
	args := []string{"find-generic-password", "-s", service}
	if account != "" {
		args = append(args, "-a", account)
	}
	out, err := exec.Command("security", append(args, "-w")...).Output()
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
func (it Item) Set(token string) error {
	service, account := it.service, it.account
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
func (it Item) Delete() error {
	service, account := it.service, it.account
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
