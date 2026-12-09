// Package sshkey는 Mac의 SSH 공개 키를 io의 authorized_keys에 넣는다.
// 키는 ssh가 그 호스트에 쓰는 IdentityFile 가운데 있는 것을 쓰고, 없으면
// ~/.ssh/id_ed25519를 새로 만든다. 키로 못 붙으면 비밀번호로 한 번 붙어 넣는다.
package sshkey

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/proc"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/remote"
)

// Key는 공개 키 파일과 그 한 줄 내용이다.
type Key struct {
	Path string
	Line string
}

// IdentityFiles는 `ssh -G` 출력에서 IdentityFile 경로를 차례대로 꺼낸다. ~는 home으로 푼다.
func IdentityFiles(sshG, home string) []string {
	var out []string
	for _, line := range strings.Split(sshG, "\n") {
		p, ok := strings.CutPrefix(strings.TrimSpace(line), "identityfile ")
		if !ok {
			continue
		}
		p = strings.TrimSpace(p)
		if rest, ok := strings.CutPrefix(p, "~/"); ok {
			p = filepath.Join(home, rest)
		}
		out = append(out, p)
	}
	return out
}

// Find는 host에 쓰는 IdentityFile 가운데 .pub가 있는 첫 키를 찾는다. 없으면 ok가 false다.
func Find(ctx context.Context, host string) (Key, bool, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Key{}, false, err
	}
	out, err := proc.CommandContext(ctx, "ssh", "-G", host).Output()
	if err != nil {
		return Key{}, false, fmt.Errorf("ssh -G %s: %w", host, err)
	}
	for _, priv := range IdentityFiles(string(out), home) {
		b, err := os.ReadFile(priv + ".pub")
		if err != nil {
			continue
		}
		line := strings.TrimSpace(string(b))
		if line != "" {
			return Key{Path: priv + ".pub", Line: line}, true, nil
		}
	}
	return Key{}, false, nil
}

// Create는 ~/.ssh/id_ed25519를 비밀 문구 없이 만든다. 이미 있으면 덮어쓰지 않고 실패한다.
func Create(ctx context.Context) (Key, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Key{}, err
	}
	dir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Key{}, err
	}
	priv := filepath.Join(dir, "id_ed25519")
	if _, err := os.Stat(priv); err == nil {
		return Key{}, fmt.Errorf("%s가 있지만 .pub가 없습니다. ssh-keygen -y로 공개 키를 다시 만들어 주십시오", priv)
	}
	cmd := proc.CommandContext(ctx, "ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-C", "orbit-loadtest", "-f", priv)
	if out, err := cmd.CombinedOutput(); err != nil {
		return Key{}, fmt.Errorf("ssh-keygen: %w: %s", err, strings.TrimSpace(string(out)))
	}
	b, err := os.ReadFile(priv + ".pub")
	if err != nil {
		return Key{}, err
	}
	return Key{Path: priv + ".pub", Line: strings.TrimSpace(string(b))}, nil
}

// CheckScript는 키가 이미 authorized_keys에 있으면 yes, 없으면 no를 찍는다.
func CheckScript(line string) string {
	return fmt.Sprintf("grep -qxF %s ~/.ssh/authorized_keys 2>/dev/null && echo yes || echo no\n", remote.Quote(line))
}

// AppendScript는 키가 없을 때만 authorized_keys 끝에 한 줄 더한다.
func AppendScript(line string) string {
	q := remote.Quote(line)
	return "umask 077; mkdir -p ~/.ssh && touch ~/.ssh/authorized_keys && " +
		fmt.Sprintf("{ grep -qxF %s ~/.ssh/authorized_keys || printf '%%s\\n' %s >> ~/.ssh/authorized_keys; } && echo ok\n", q, q)
}

// askpassScript는 ssh가 비밀번호를 물을 때 환경 변수의 값을 돌려주는 도우미다.
// 비밀번호를 파일에 쓰지 않으려고 값은 환경 변수로만 넘긴다.
const askpassScript = "#!/bin/sh\nprintf '%s\\n' \"$ORBIT_LOADTEST_PW\"\n"

// AppendWithPassword는 비밀번호로 host에 붙어 키를 넣는다. 공유 연결·키 인증은 쓰지 않는다.
func AppendWithPassword(ctx context.Context, host, password string, key Key) error {
	f, err := os.CreateTemp("", "orbit-askpass-*.sh")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.WriteString(askpassScript); err != nil {
		f.Close()
		return err
	}
	f.Close()
	if err := os.Chmod(f.Name(), 0o700); err != nil {
		return err
	}
	cmd := proc.CommandContext(ctx, "ssh", "-T",
		"-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "PubkeyAuthentication=no", "-o", "PreferredAuthentications=keyboard-interactive,password",
		"-o", "NumberOfPasswordPrompts=1", "-o", "ConnectTimeout=10",
		"-o", "StrictHostKeyChecking=accept-new",
		host, "sh", "-s")
	cmd.Env = append(os.Environ(),
		"SSH_ASKPASS="+f.Name(), "SSH_ASKPASS_REQUIRE=force", "DISPLAY=none", "ORBIT_LOADTEST_PW="+password)
	cmd.Stdin = strings.NewReader(AppendScript(key.Line))
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if strings.Contains(msg, "Permission denied") {
			return fmt.Errorf("비밀번호가 맞지 않거나 io가 비밀번호 로그인을 막았습니다")
		}
		return fmt.Errorf("ssh %s: %w: %s", host, err, msg)
	}
	if !strings.Contains(stdout.String(), "ok") {
		return fmt.Errorf("등록 결과를 확인하지 못했습니다: %s", strings.TrimSpace(stdout.String()))
	}
	return nil
}
