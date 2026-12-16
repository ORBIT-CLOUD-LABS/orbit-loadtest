// Package settle은 앞 회차가 잔잔해졌는지 본다. 받는 중인 차량이 없고, 잔잔함 규칙(파드 수 최소 개수,
// VIP 제자리, DB 연결 평소 수준 등 Prometheus 조회)이 모두 기준 안이며, 활성 · 일시 중지 캠페인이
// 없어야 잔잔하다. 실행 서버의 일정(#105)이 회차 사이 휴지와 실행 전 점검에 쓰고, 계획 검사(plan.State)와
// 복구 흐름(recovery.Cluster)도 같은 Checker로 채운다.
//
// 규칙의 조회식과 기준 값은 기준 시험을 몇 번 돌린 뒤 정하므로 코드에 두지 않고 일정 설정 파일로 받는다.
package settle

import (
	"errors"
	"fmt"
	"strings"
)

// Rule은 잔잔함 규칙 하나다. Query의 즉시 조회 결과가 모든 줄에서 Min 이상 Max 이하여야 잔잔하다.
// 결과가 한 줄도 없으면 대상이 사라진 것일 수 있어 잔잔하지 않은 것으로 본다.
type Rule struct {
	// Name은 알림에 쓰는 이름이다(예: "ota 파드 수", "fw VIP 주인", "DB 연결").
	Name  string `json:"name"`
	Query string `json:"query"`
	// Min·Max는 기준 값이다. 없으면 그쪽은 보지 않는다.
	Min *float64 `json:"min,omitempty"`
	Max *float64 `json:"max,omitempty"`
}

// Validate는 규칙이 쓸 수 있는지 본다.
func (r Rule) Validate() error {
	var p []string
	if strings.TrimSpace(r.Name) == "" {
		p = append(p, "이름이 없습니다")
	}
	if strings.TrimSpace(r.Query) == "" {
		p = append(p, "조회식이 없습니다")
	}
	switch {
	case r.Min == nil && r.Max == nil:
		p = append(p, "기준 값(min, max)이 없습니다")
	case r.Min != nil && r.Max != nil && *r.Min > *r.Max:
		p = append(p, fmt.Sprintf("min %g가 max %g보다 큽니다", *r.Min, *r.Max))
	}
	if len(p) > 0 {
		return fmt.Errorf("잔잔함 규칙 %q: %s", r.Name, strings.Join(p, ", "))
	}
	return nil
}

// ValidateRules는 규칙 목록 전체를 본다. 이름이 겹치면 알림에서 구분되지 않아 거부한다.
func ValidateRules(rules []Rule) error {
	var errs []error
	seen := map[string]bool{}
	for _, r := range rules {
		if err := r.Validate(); err != nil {
			errs = append(errs, err)
		}
		if seen[r.Name] {
			errs = append(errs, fmt.Errorf("잔잔함 규칙 %q가 두 번 있습니다", r.Name))
		}
		seen[r.Name] = true
	}
	return errors.Join(errs...)
}

// outside는 v가 기준 밖이면 그 이유다. 안이면 빈 문자열이다.
func (r Rule) outside(v float64) string {
	switch {
	case r.Min != nil && v < *r.Min:
		return fmt.Sprintf("%g < 최소 %g", v, *r.Min)
	case r.Max != nil && v > *r.Max:
		return fmt.Sprintf("%g > 최대 %g", v, *r.Max)
	}
	return ""
}
