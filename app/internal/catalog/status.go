package catalog

import (
	"fmt"
	"strings"
	"time"
)

// RecordTrial은 `신규` 항목의 첫 실행 결과를 남긴다. 사람을 부르지 않고 끝났으면 `검증됨`,
// 사람을 불렀으면 `사용 안 함`이 된다. 신규가 아닌 항목은 바꾸지 않고 오류를 돌려준다.
func (c *Catalog) RecordTrial(id string, calledHuman bool, note string, now time.Time) (Event, error) {
	it, ok := c.Find(id)
	if !ok {
		return Event{}, fmt.Errorf("목록에 없는 항목 %s", id)
	}
	if it.Status != StatusNew {
		return Event{}, fmt.Errorf("항목 %s는 %s라 신규 실행 결과를 남기지 않습니다", id, it.Status.Label())
	}
	to := StatusVerified
	if calledHuman {
		to = StatusDisabled
	}
	return c.setStatus(it, to, note, now), nil
}

// Disable은 사람이 항목을 `사용 안 함`으로 바꾼다. 이 항목을 쓰는 계획은 실행되지 않는다(Usable).
func (c *Catalog) Disable(id, note string, now time.Time) (Event, error) {
	it, ok := c.Find(id)
	if !ok {
		return Event{}, fmt.Errorf("목록에 없는 항목 %s", id)
	}
	if strings.TrimSpace(note) == "" {
		return Event{}, fmt.Errorf("항목 %s를 끄는 이유가 없습니다", id)
	}
	if it.Status == StatusDisabled {
		return Event{}, fmt.Errorf("항목 %s는 이미 %s입니다", id, it.Status.Label())
	}
	return c.setStatus(it, StatusDisabled, note, now), nil
}

func (c *Catalog) setStatus(it *Item, to Status, note string, now time.Time) Event {
	from := it.Status
	it.Status, it.StatusNote, it.StatusChangedAt = to, note, now
	return Event{Kind: EventStatusChanged, ItemID: it.ID, Reason: it.Reason, From: from, To: to, Note: note, At: now}
}
