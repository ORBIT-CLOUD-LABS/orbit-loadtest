package analysis

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// ErrViolation은 Claude가 허용 밖 도구(바꾸는 명령, 쓰기 폴더 밖 쓰기, 웹 요청 등)를 실행한 것이다.
// 다시 부르지 않고 사람을 부른다.
var ErrViolation = errors.New("허용 밖 도구 사용")

// Attempts는 한 번 실패하면 한 번 더 부르는 횟수다.
const Attempts = 2

// retryPause는 다시 부르기 전에 쉬는 시간이다. 앞 회의 분석 유닛이 끝나 소켓(MaxConnections=1)이 다음
// 연결을 받을 때까지 기다린다.
const retryPause = 10 * time.Second

// waitMargin은 분석 계정 쪽 제한 시간(Mode.Timeout)에 더해 기다리는 여유다. 그쪽이 Claude를 끝내고
// 끝 줄을 쓸 시간이다.
const waitMargin = 2 * time.Minute

// Client는 실행 서버가 분석 소켓으로 분석 계정의 Claude를 부르는 쪽이다.
type Client struct {
	// Socket은 분석 소켓(SocketPath)이다.
	Socket string
	Dirs   Dirs
	// timeout은 시험에서 기다리는 시간을 줄일 때 쓴다. nil이면 Mode.Timeout + waitMargin이다.
	timeout func(Mode) time.Duration
	// pause는 시험에서 다시 부르기 전 쉬는 시간을 줄일 때 쓴다. 0이면 retryPause다.
	pause time.Duration
}

// Call은 req로 Claude를 부르고 check로 결과 파일을 검사한다. 부르기나 검사가 실패하면 한 번 더 부른다.
// 다시 부르기 전에 discard(nil이 아니면)로 실패한 회가 남긴 파일을 치운다(두 회가 쓴 계획이 함께 남지 않게).
// 허용 밖 도구 사용(ErrViolation)과 ctx 끝은 다시 부르지 않는다. 부를 때마다 Claude 기록을
// Dirs.Logs()/<RUN_ID>-<mode>-<회>.jsonl에 남긴다.
func (c Client) Call(ctx context.Context, req Request, check func() error, discard func()) error {
	var errs []error
	for i := 1; i <= Attempts; i++ {
		if i > 1 {
			if err := c.wait(ctx); err != nil {
				errs = append(errs, err)
				break
			}
			if discard != nil {
				discard()
			}
		}
		log := filepath.Join(c.Dirs.Logs(), fmt.Sprintf("%s-%s-%d.jsonl", req.RunID, req.Mode, i))
		err := c.once(ctx, req, log)
		if err == nil {
			err = check()
		}
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("%d회(기록 %s): %w", i, log, err))
		if errors.Is(err, ErrViolation) || ctx.Err() != nil {
			break
		}
	}
	return errors.Join(errs...)
}

// wait는 다시 부르기 전에 쉰다.
func (c Client) wait(ctx context.Context) error {
	d := c.pause
	if d == 0 {
		d = retryPause
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

// once는 한 번 부른다.
func (c Client) once(ctx context.Context, req Request, logPath string) error {
	wait := req.Mode.Timeout() + waitMargin
	if c.timeout != nil {
		wait = c.timeout(req.Mode)
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", c.Socket)
	if err != nil {
		return fmt.Errorf("분석 소켓 %s에 붙지 못함(orbit-analysis.socket): %w", c.Socket, err)
	}
	defer conn.Close()
	// ctx가 끝나면 읽기를 끊는다(제한 시간, 서버 종료).
	defer context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })()
	if err := WriteRequest(conn, req); err != nil {
		return fmt.Errorf("요청 보내기: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(logPath), 0o750); err != nil {
		return err
	}
	f, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o640)
	if err != nil {
		return err
	}
	t, rerr := ReadTranscript(conn, f)
	if err := errors.Join(rerr, f.Close()); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("%s 안에 끝나지 않음: %w", wait, ctx.Err())
		}
		return err
	}
	if err := t.Err(); err != nil {
		return err
	}
	if v := t.Violations(c.Dirs); len(v) > 0 {
		return fmt.Errorf("%w: %s", ErrViolation, strings.Join(v, "; "))
	}
	return nil
}
