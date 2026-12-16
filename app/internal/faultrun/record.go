// Package faultrun은 실행 서버가 인프라 장애 하나를 넣고 끝까지 책임지는 흐름이다. 넣기 전 감지 신호
// (VIP 주인·파드 수)를 적어 두고, 넣은 뒤 신호가 바뀐 때(감지), 정해 둔 길이가 지나 복구 짝을 부른 때
// (복구 시작), 신호가 넣기 전으로 돌아온 때(복구 끝)를 기록하고 같은 시각에 Grafana 핀을 남긴다.
// 기록은 파일에 남겨 실행 서버가 다시 떠도 복구 타이머를 이어 간다. 복구가 실패하면 다음 장애를 막는다.
package faultrun

import (
	"fmt"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/runreport"
)

// State는 장애 하나의 진행 단계다.
type State string

const (
	// StateInjecting은 장애 스크립트를 부르는 중이다. 이 단계에서 서버가 꺼지면 들어갔는지 몰라 다시 뜰 때 복구를 부른다.
	StateInjecting State = "injecting"
	// StateInjected는 장애가 들어가 길이가 지나기를 기다리는 중이다. 이때 감지를 본다.
	StateInjected State = "injected"
	// StateRecovering은 복구 짝을 부르는 중이다.
	StateRecovering State = "recovering"
	// StateSettling은 복구 짝이 끝나 감지 신호가 넣기 전으로 돌아오기를 기다리는 중이다.
	StateSettling State = "settling"
	// StateDone은 원래대로 돌아온 장애다.
	StateDone State = "done"
	// StateFailed는 복구가 실패했거나 정한 시간 안에 원래대로 돌아오지 않은 장애다. 확인(Dismiss)할 때까지 다음 장애를 막는다.
	StateFailed State = "failed"
	// StateRejected는 장애 스크립트가 넣기 전에 거부한 장애다. 들어가지 않았으므로 되돌릴 것이 없다.
	StateRejected State = "rejected"
)

// Finished는 더 할 일이 없는 단계인지다.
func (s State) Finished() bool {
	return s == StateDone || s == StateFailed || s == StateRejected
}

// Record는 장애 하나의 기록이다. 시각이 비면(zero) 그 단계가 없었다.
type Record struct {
	ID int64 `json:"id"`
	// RunID는 넣을 때 돌던 실행 서버 작업 ID다. 회차 밖이면 0이다.
	RunID int64 `json:"runId,omitempty"`
	// Owner는 장애를 넣은 사람·흐름이다(앱 이름, 일정).
	Owner string `json:"owner,omitempty"`
	// Part·Recovery는 장애·복구 부품 ID, Kind는 장애 부품 이름, Target은 대상 이름이다.
	Part        string `json:"part"`
	Recovery    string `json:"recovery"`
	Kind        string `json:"kind"`
	Target      string `json:"target"`
	Label       string `json:"label"`
	DurationSec int    `json:"durationSec"`
	State       State  `json:"state"`
	// Called는 장애 스크립트를 부르기 직전에 참이 된다. 넣는 중(StateInjecting)에 꺼졌을 때 이것이 거짓이면
	// 스크립트를 부르지 않은 것이라 되돌리지 않는다(다른 호출이 넣은 장애를 되돌리지 않게).
	Called bool `json:"called,omitempty"`

	Injected        time.Time `json:"injected,omitzero"`
	Detected        time.Time `json:"detected,omitzero"`
	RecoveryStarted time.Time `json:"recoveryStarted,omitzero"`
	Recovered       time.Time `json:"recovered,omitzero"`
	// RecoverAt은 복구 짝을 부를 시각(넣은 시각 + 길이)이다. 다시 떠도 이 시각에 부른다.
	RecoverAt time.Time `json:"recoverAt,omitzero"`

	// Baseline은 넣기 전 감지 신호다. 읽지 못했으면 nil이고, 그때는 감지·복구 끝을 신호로 재지 않는다.
	Baseline *Snapshot `json:"baseline,omitempty"`
	// Output·RecoveryOutput은 장애 스크립트가 남긴 줄이다.
	Output         string `json:"output,omitempty"`
	RecoveryOutput string `json:"recoveryOutput,omitempty"`
	// Note는 기록지 비고(감지 신호 없음 등), Error는 실패 이유다.
	Note  string `json:"note,omitempty"`
	Error string `json:"error,omitempty"`
	// Dismissed는 실패를 사람이 확인해 다음 장애를 다시 받는지다.
	Dismissed bool `json:"dismissed,omitempty"`
}

// Blocking은 이 기록 때문에 다음 장애를 받지 않는지다.
func (r Record) Blocking() bool { return r.State == StateFailed && !r.Dismissed }

// Sheet는 기록지 표 한 줄이다.
func (r Record) Sheet() runreport.FaultRecord {
	note := r.Note
	if r.Error != "" {
		note = joinNote(note, r.Error)
	}
	return runreport.FaultRecord{
		RunID: r.RunID, Name: r.Label, Kind: r.Kind, Target: r.Target,
		Injected: r.Injected, Detected: r.Detected, RecoveryStarted: r.RecoveryStarted, Recovered: r.Recovered,
		RecoverAt: r.RecoverAt,
		Note:      note,
	}
}

func joinNote(a, b string) string {
	if a == "" {
		return b
	}
	return a + "; " + b
}

// pinText는 핀 글이다. 회차 안이면 회차 번호를, note가 있으면 그 말을 붙인다.
func (r Record) pinText(step, note string) string {
	s := fmt.Sprintf("인프라 %s %s", step, r.Label)
	if r.RunID > 0 {
		s += fmt.Sprintf(" (회차 %d)", r.RunID)
	}
	if note != "" {
		s += " · " + note
	}
	return s
}
