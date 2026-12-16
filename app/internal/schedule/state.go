package schedule

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/recovery"
)

// Track은 일정이 넣는 시험 갈래다.
type Track string

const (
	// TrackBaseline은 기준 시험(고정 루프)이다. Claude 없이 돌므로 Claude 문제로 멈추지 않는다.
	TrackBaseline Track = "baseline"
	// TrackStanding은 상시 시험(계획 파일)이다.
	TrackStanding Track = "standing"
)

// historyLimit은 연속 상한 검사에 남기는 지난 조합 수다.
const historyLimit = 50

// State는 다시 떠도 이어 가도록 남기는 일정 상태다.
type State struct {
	// Baseline·Standing은 그 갈래가 켜져 있는지다.
	Baseline bool `json:"baseline"`
	Standing bool `json:"standing"`
	// Held는 상시 시험이 멈춰 기다리는 이유다. 비면 멈추지 않았다.
	// HeldUntilPlan이면 계획 파일이 새로 생기면 이어 가고, 아니면 사람이 다시 켤 때까지 기다린다.
	Held          string    `json:"held,omitempty"`
	HeldUntilPlan bool      `json:"heldUntilPlan,omitempty"`
	HeldAt        time.Time `json:"heldAt,omitzero"`
	// BaselineNext는 다음에 돌 기준 시험 회차 번호다.
	BaselineNext int `json:"baselineNext"`
	// Last는 마지막으로 넣은 갈래다. 둘 다 켜져 있으면 번갈아 넣는다.
	Last Track `json:"last,omitempty"`
	// History는 지난 상시 시험 회차 조합(오래된 것부터)이다.
	History []plan.Combo `json:"history,omitempty"`
	// Current는 일정이 넣고 아직 끝나지 않은 작업이다.
	Current *Current `json:"current,omitempty"`
	// NextAt 전에는 새 회차를 넣지 않는다(점검에 걸린 뒤 다시 볼 때 등).
	NextAt time.Time `json:"nextAt,omitzero"`
	// Blocked는 지금 새 회차를 넣지 못하는 이유(중지 파일, 점검, 묶음 전환)다. 같은 이유는 한 번만 알린다.
	Blocked string `json:"blocked,omitempty"`
}

// Current는 일정이 넣은 작업 하나다.
type Current struct {
	JobID int64  `json:"jobId"`
	Track Track  `json:"track"`
	RunID string `json:"runId"`
	Title string `json:"title"`
	// Plan은 상시 시험 회차의 계획이다(기준 시험이면 nil). Recovery는 복구 흐름이 쓰는 회차다.
	Plan     *plan.Run       `json:"plan,omitempty"`
	Recovery *recovery.Round `json:"recovery,omitempty"`
	// PlanPath는 돌린 계획 파일 경로다. 끝나면 done 폴더로 옮긴다.
	PlanPath string `json:"planPath,omitempty"`
	// CalledHuman은 회차 뒤 복구 흐름이 사람을 불렀는지다(신규 항목 결과에 쓴다).
	CalledHuman bool `json:"calledHuman,omitempty"`
	// RecoveryStatus는 휴지 동안의 복구 흐름 결과다(조합 표의 자동 복구 칸). 복구 흐름을 타지 않았으면 비어 있다.
	RecoveryStatus recovery.Status `json:"recoveryStatus,omitempty"`
}

// Enabled는 켜진 갈래가 하나라도 있는지다.
func (s State) Enabled() bool { return s.Baseline || s.Standing }

// on은 갈래 t가 지금 회차를 넣을 수 있게 켜져 있는지다. 상시 시험은 사람을 기다리며 멈췄으면 꺼진 것으로 본다.
func (s State) on(t Track) bool {
	if t == TrackBaseline {
		return s.Baseline
	}
	return s.Standing && (s.Held == "" || s.HeldUntilPlan)
}

// unhold는 상시 시험 멈춤을 푼다.
func (s *State) unhold() { s.Held, s.HeldUntilPlan, s.HeldAt = "", false, time.Time{} }

func (s *State) remember(c plan.Combo) {
	s.History = append(s.History, c)
	if n := len(s.History); n > historyLimit {
		s.History = s.History[n-historyLimit:]
	}
}

const stateFile = "state.json"

// loadState는 dir의 일정 상태를 읽는다. 없으면 빈 상태(모두 꺼짐)다.
func loadState(dir string) (State, error) {
	var s State
	b, err := os.ReadFile(filepath.Join(dir, stateFile))
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	return s, json.Unmarshal(b, &s)
}

// saveState는 일정 상태를 남긴다. 쓰다 꺼져도 앞 상태가 남도록 임시 파일에 쓴 뒤 바꾼다.
func saveState(dir string, s State) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, stateFile+".tmp")
	if err := os.WriteFile(tmp, b, 0o640); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, stateFile))
}
