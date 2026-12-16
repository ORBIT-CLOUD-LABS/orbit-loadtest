package catalog

import (
	"fmt"
	"strings"
	"time"
)

// EventKind는 목록에 일어난 일의 갈래다.
type EventKind string

const (
	EventAdded         EventKind = "added"
	EventRejected      EventKind = "rejected"
	EventStatusChanged EventKind = "status-changed"
)

// Event는 목록 추가·거부·상태 변경 하나다. 실행 서버가 Discord 알림과 기록에 쓴다.
type Event struct {
	Kind   EventKind `json:"kind"`
	ItemID string    `json:"itemId"`
	// Reason은 항목을 만든(요청한) 이유다.
	Reason string `json:"reason,omitempty"`
	// Problems는 거부한 이유다.
	Problems []string `json:"problems,omitempty"`
	From     Status   `json:"from,omitempty"`
	To       Status   `json:"to,omitempty"`
	// Note는 상태를 바꾼 이유다.
	Note string    `json:"note,omitempty"`
	At   time.Time `json:"at"`
}

// Message는 알림에 보낼 글이다.
func (e Event) Message() string {
	var b strings.Builder
	switch e.Kind {
	case EventAdded:
		fmt.Fprintf(&b, "상시 시험 목록 추가: %s (%s)\n추가한 이유: %s", e.ItemID, StatusNew.Label(), e.Reason)
	case EventRejected:
		fmt.Fprintf(&b, "상시 시험 목록 추가 거부: %s", e.ItemID)
		for _, p := range e.Problems {
			b.WriteString("\n- " + p)
		}
		if e.Reason != "" {
			fmt.Fprintf(&b, "\n요청한 이유: %s", e.Reason)
		}
	case EventStatusChanged:
		fmt.Fprintf(&b, "상시 시험 목록 상태 변경: %s %s → %s", e.ItemID, e.From.Label(), e.To.Label())
		if e.Note != "" {
			fmt.Fprintf(&b, "\n이유: %s", e.Note)
		}
		if e.Reason != "" {
			fmt.Fprintf(&b, "\n추가한 이유: %s", e.Reason)
		}
	}
	return b.String()
}
