package plan

import (
	"slices"
	"strings"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

// Order는 계획을 실행할 순서로 정렬한다. 사람이 쓴 계획을 Claude 계획보다 먼저 돌리고,
// 같은 작성자 안에서는 먼저 넣은 파일부터, 같은 시각이면 파일 이름 순으로 돌린다.
func Order(subs []Submission) {
	rank := func(a catalog.Author) int {
		if a == catalog.AuthorHuman {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(subs, func(a, b Submission) int {
		if d := rank(a.Author) - rank(b.Author); d != 0 {
			return d
		}
		if c := a.SubmittedAt.Compare(b.SubmittedAt); c != 0 {
			return c
		}
		return strings.Compare(a.File, b.File)
	})
}
