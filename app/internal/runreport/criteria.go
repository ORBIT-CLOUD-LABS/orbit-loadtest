// Package runreport는 실행 서버 회차 하나의 판정 보고서다. 측정값(복구 시간, 오류율, 응답 시간
// p95·p99, 유실 건수)을 합격 기준과 맞춰 합격·불합격을 정하고, 시험 조건과 장애 기록지를 함께 적는다.
// 측정은 Grafana 데이터 소스 프록시(Prometheus)와 OTA 캠페인 통계 API를 읽는다.
package runreport

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
)

// Metric은 합격 기준을 두는 측정 항목이다.
type Metric string

// 판정에 쓰는 측정 항목이다. 보고서 표에 이 순서로 적는다.
const (
	MetricRecovery  Metric = "recovery"
	MetricErrorRate Metric = "errorRate"
	MetricP95       Metric = "latencyP95"
	MetricP99       Metric = "latencyP99"
	MetricLost      Metric = "lostUpdates"
)

// Metrics는 판정 항목 순서다.
var Metrics = []Metric{MetricRecovery, MetricErrorRate, MetricP95, MetricP99, MetricLost}

// Label은 보고서·알림에 쓰는 항목 이름이다.
func (m Metric) Label() string {
	switch m {
	case MetricRecovery:
		return "복구 시간"
	case MetricErrorRate:
		return "오류율"
	case MetricP95:
		return "응답 시간 p95"
	case MetricP99:
		return "응답 시간 p99"
	case MetricLost:
		return "유실 건수"
	}
	return string(m)
}

// Format은 항목 단위에 맞춰 값을 적는다.
func (m Metric) Format(v float64) string {
	switch m {
	case MetricRecovery:
		return formatSeconds(v)
	case MetricErrorRate:
		return fmt.Sprintf("%.2f%%", v)
	case MetricP95, MetricP99:
		if v < 1 {
			return fmt.Sprintf("%.0fms", v*1000)
		}
		return fmt.Sprintf("%.2f초", v)
	case MetricLost:
		return fmt.Sprintf("%.0f건", v)
	}
	return fmt.Sprint(v)
}

// Criteria는 합격 기준(항목별 상한)이다. 값은 기준 시험을 돌려 본 뒤 정하므로(#105) 코드에 두지 않고
// 설정 파일로 받는다. 비어 있는(nil) 항목은 기준 미정이라 판정하지 않는다.
type Criteria struct {
	// RecoverySeconds는 장애 뒤 복구까지 걸린 시간 상한(초)이다.
	RecoverySeconds *float64 `json:"recoverySeconds,omitempty"`
	// ErrorRatePercent는 차량 API 5xx 비율 상한(%)이다.
	ErrorRatePercent *float64 `json:"errorRatePercent,omitempty"`
	// LatencyP95Seconds·LatencyP99Seconds는 차량 API 응답 시간 상한(초)이다.
	LatencyP95Seconds *float64 `json:"latencyP95Seconds,omitempty"`
	LatencyP99Seconds *float64 `json:"latencyP99Seconds,omitempty"`
	// LostUpdates는 업데이트 결과 유실 건수 상한이다.
	LostUpdates *float64 `json:"lostUpdates,omitempty"`
}

// Limit은 항목의 상한이다. 기준 미정이면 거짓이다.
func (c Criteria) Limit(m Metric) (float64, bool) {
	var p *float64
	switch m {
	case MetricRecovery:
		p = c.RecoverySeconds
	case MetricErrorRate:
		p = c.ErrorRatePercent
	case MetricP95:
		p = c.LatencyP95Seconds
	case MetricP99:
		p = c.LatencyP99Seconds
	case MetricLost:
		p = c.LostUpdates
	}
	if p == nil {
		return 0, false
	}
	return *p, true
}

// LoadCriteria는 합격 기준 파일(JSON)을 읽는다. path가 비면 모든 항목이 기준 미정이다.
// 오타로 기준이 빠지지 않게 모르는 키는 거부한다.
func LoadCriteria(path string) (Criteria, error) {
	var c Criteria
	if path == "" {
		return c, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return c, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return c, fmt.Errorf("합격 기준 파일 %s: %w", path, err)
	}
	for _, m := range Metrics {
		if v, ok := c.Limit(m); ok && v < 0 {
			return c, fmt.Errorf("합격 기준 파일 %s: %s 기준이 음수입니다", path, m.Label())
		}
	}
	return c, nil
}

// Value는 측정값 하나다. Err가 비어 있지 않으면 재지 못한 것이고 그 이유다.
type Value struct {
	V float64 `json:"value"`
	// Open은 값이 V보다 크지만 얼마인지 모른다는 뜻이다. 복구 시간이면 구간이 끝날 때까지 복구되지 않았고
	// V는 그때까지 걸린 시간이다. 응답 시간이면 가장 큰 histogram bucket을 넘었다(V는 0).
	Open bool   `json:"open,omitempty"`
	Err  string `json:"error,omitempty"`
	// Note는 값의 출처·대상이다(예: 가장 오래 걸린 알림).
	Note string `json:"note,omitempty"`
}

// failed는 재지 못한 이유로 값을 만든다.
func failed(format string, a ...any) Value { return Value{Err: fmt.Sprintf(format, a...)} }

// Measurements는 회차 하나의 측정값이다.
type Measurements map[Metric]Value

// Outcome은 회차 판정이다.
type Outcome string

// 판정 결과다. 기준을 넘은 항목이 하나라도 있으면 불합격이고, 넘은 항목 없이 기준 미정·측정 실패가
// 있으면 판정 보류다.
const (
	Pass Outcome = "합격"
	Fail Outcome = "불합격"
	Hold Outcome = "판정 보류"
)

// Status는 항목 하나의 판정이다.
type Status string

// 항목 판정이다.
const (
	StatusPass       Status = "통과"
	StatusFail       Status = "넘음"
	StatusUnset      Status = "기준 미정"
	StatusUnmeasured Status = "재지 못함"
)

// Check는 항목 하나를 기준과 맞춘 결과다.
type Check struct {
	Metric Metric   `json:"metric"`
	Limit  *float64 `json:"limit,omitempty"`
	Value  Value    `json:"value"`
	Status Status   `json:"status"`
}

// Verdict는 회차 판정과 항목별 결과다.
type Verdict struct {
	Outcome Outcome `json:"outcome"`
	Checks  []Check `json:"checks"`
}

// Failed는 기준을 넘은 항목이다.
func (v Verdict) Failed() []Check {
	var out []Check
	for _, c := range v.Checks {
		if c.Status == StatusFail {
			out = append(out, c)
		}
	}
	return out
}

// Judge는 측정값을 기준과 맞춘다. 상한을 모르는 값(Open)은 기준이 있으면 넘은 것으로 본다.
func Judge(c Criteria, m Measurements) Verdict {
	v := Verdict{Outcome: Pass}
	for _, metric := range Metrics {
		ck := Check{Metric: metric, Value: m[metric]}
		limit, ok := c.Limit(metric)
		switch {
		case ck.Value.Err != "":
			ck.Status = StatusUnmeasured
		case !ok:
			ck.Status = StatusUnset
		case ck.Value.Open || ck.Value.V > limit:
			ck.Status = StatusFail
		default:
			ck.Status = StatusPass
		}
		if ok {
			ck.Limit = &limit
		}
		switch {
		case ck.Status == StatusFail:
			v.Outcome = Fail
		case ck.Status != StatusPass && v.Outcome == Pass:
			v.Outcome = Hold
		}
		v.Checks = append(v.Checks, ck)
	}
	return v
}

func formatSeconds(v float64) string {
	s := int64(v + 0.5)
	if s < 60 {
		return fmt.Sprintf("%d초", s)
	}
	if s%60 == 0 {
		return fmt.Sprintf("%d분", s/60)
	}
	return fmt.Sprintf("%d분 %d초", s/60, s%60)
}
