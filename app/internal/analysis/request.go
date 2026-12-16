package analysis

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
)

// SocketPath는 실행 서버가 분석을 부르는 소켓이다(init/orbit-analysis.socket의 ListenStream).
const SocketPath = "/run/orbit-analysis.sock"

// Mode는 부르는 일이다.
type Mode string

const (
	// ModeAnalyze는 끝난 상시 시험 회차의 분석 → 판정 → 다음 회차 계획 → (필요하면) 목록 추가 요청이다.
	ModeAnalyze Mode = "analyze"
	// ModeRecover는 회차 뒤 잔잔해지지 않을 때 복구 목록에서 하나를 골라 복구 요청을 쓰는 일이다.
	ModeRecover Mode = "recover"
)

// Timeout은 한 번 부를 때 Claude에 주는 시간이다. 분석 계정 쪽(cmd/orbit-analysis)이 이 시간이 지나면
// Claude를 끝내고, 실행 서버는 여기에 여유를 더해 기다린다. 복구는 휴지 안에 끝나야 해 짧다.
func (m Mode) Timeout() time.Duration {
	if m == ModeRecover {
		return 10 * time.Minute
	}
	return 30 * time.Minute
}

// Request는 실행 서버가 소켓에 쓰는 요청 한 줄이다.
type Request struct {
	Mode  Mode   `json:"mode"`
	RunID string `json:"runId"`
	// JobID는 회차 작업 번호다. 보고서 폴더(/var/lib/orbit-runserver/<작업 ID>/) 이름이고 RUN_ID 끝과 같다.
	JobID int64 `json:"jobId"`
	// Situation은 복구 고르기에서만 쓴다.
	Situation *recovery.Situation `json:"situation,omitempty"`
}

// runIDPattern은 자동 회차 RUN_ID 형식(runserver.RunID)이다. 폴더 이름·프롬프트에 그대로 쓰므로 이 형식만 받는다.
var runIDPattern = regexp.MustCompile(`^[0-9]{8}T[0-9]{4}Z-job([0-9]{1,12})$`)

// JobOf는 RUN_ID 끝의 작업 번호다.
func JobOf(runID string) (int64, error) {
	m := runIDPattern.FindStringSubmatch(runID)
	if m == nil {
		return 0, fmt.Errorf("RUN_ID 형식이 아닙니다: %q", runID)
	}
	return strconv.ParseInt(m[1], 10, 64)
}

// Validate는 요청을 쓸 수 있는지 본다.
func (r Request) Validate() error {
	job, err := JobOf(r.RunID)
	if err != nil {
		return err
	}
	if r.JobID != job {
		return fmt.Errorf("작업 번호 %d가 RUN_ID %s와 맞지 않습니다", r.JobID, r.RunID)
	}
	switch r.Mode {
	case ModeAnalyze:
		if r.Situation != nil {
			return errors.New("회차 분석에는 복구 상황을 넣지 않습니다")
		}
	case ModeRecover:
		if r.Situation == nil {
			return errors.New("복구 고르기에 복구 상황이 없습니다")
		}
		if r.Situation.Round.RunID != r.RunID {
			return fmt.Errorf("복구 상황의 RUN_ID %s가 요청 %s와 다릅니다", r.Situation.Round.RunID, r.RunID)
		}
	default:
		return fmt.Errorf("모르는 일 %q", r.Mode)
	}
	return nil
}

// maxRequest는 요청 한 줄의 최대 크기다. 복구 상황(후보 목록)을 넣어도 넉넉하다.
const maxRequest = 64 << 10

// ReadRequest는 소켓에서 요청 한 줄을 읽는다. 모르는 필드가 있거나 형식이 틀리면 거부한다.
func ReadRequest(r io.Reader) (Request, error) {
	line, err := bufio.NewReader(io.LimitReader(r, maxRequest)).ReadBytes('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return Request{}, fmt.Errorf("요청 읽기: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	var req Request
	if err := dec.Decode(&req); err != nil {
		return Request{}, fmt.Errorf("요청 형식이 아닙니다: %w", err)
	}
	return req, req.Validate()
}

// WriteRequest는 요청을 한 줄로 쓴다.
func WriteRequest(w io.Writer, req Request) error {
	if err := req.Validate(); err != nil {
		return err
	}
	b, err := json.Marshal(req)
	if err != nil {
		return err
	}
	_, err = w.Write(append(b, '\n'))
	return err
}
