package runreport

import (
	"context"
	"fmt"
	"math"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/rangereport"
)

// vehicleAPI는 차량 API 요청이다. 알림 규칙(VehicleApiErrorRateHigh·VehicleApiLatencyP95High)과 같은
// 범위를 본다. health probe·/actuator는 빠진다.
const vehicleAPI = `job="orbit-server",uri=~"/api/v1/vehicles/[{]vehicleId[}]/.*"`

// FaultRecord는 장애 기록지 한 줄(주입·감지·복구)이다. 시각이 비면(zero) 그 단계가 없었다.
// 장애 기록지는 #98이 채운다. 없으면 복구 시간을 알림으로 잰다.
type FaultRecord struct {
	Name      string    `json:"name"`
	Injected  time.Time `json:"injected"`
	Detected  time.Time `json:"detected,omitzero"`
	Recovered time.Time `json:"recovered,omitzero"`
}

// Measure는 구간의 복구 시간·오류율·응답 시간 p95·p99를 잰다. 유실 건수는 Loss가 잰다.
// 조회 하나가 실패해도 그 항목만 재지 못함으로 두고 나머지를 잰다.
func Measure(ctx context.Context, src rangereport.Source, r rangereport.Range, faults []FaultRecord) Measurements {
	dur := rangereport.PromDuration(r.To.Sub(r.From))
	m := Measurements{}
	if len(faults) > 0 {
		m[MetricRecovery] = faultRecovery(faults, r.To)
	} else {
		m[MetricRecovery] = alertRecovery(ctx, src, r)
	}
	m[MetricErrorRate] = errorRate(ctx, src, r.To, dur)
	m[MetricP95] = latency(ctx, src, r.To, dur, 0.95)
	m[MetricP99] = latency(ctx, src, r.To, dur, 0.99)
	return m
}

// faultRecovery는 장애 기록지에서 주입부터 복구까지 가장 오래 걸린 장애의 시간이다.
// 복구하지 못한 장애는 구간 끝까지 잰 Open 값이다.
func faultRecovery(faults []FaultRecord, end time.Time) Value {
	var worst Value
	for i, f := range faults {
		v := Value{Note: f.Name + " 주입~복구 (장애 기록지)"}
		if f.Recovered.IsZero() {
			v.V, v.Open = end.Sub(f.Injected).Seconds(), true
		} else {
			v.V = f.Recovered.Sub(f.Injected).Seconds()
		}
		if i == 0 || worse(v, worst) {
			worst = v
		}
	}
	return worst
}

// worse는 복구 시간 a가 b보다 나쁜지다. 복구 안 됨(Open)이 가장 나쁘고, 그다음은 긴 쪽이다.
func worse(a, b Value) bool {
	return a.Open && !b.Open || a.Open == b.Open && a.V > b.V
}

// alertRecovery는 구간 안에서 울린 알림 중 감지(울리기 시작)부터 해제까지 가장 오래 걸린 시간이다.
// 구간 전부터 울리던 알림은 이 회차가 만든 것이 아니라 뺀다. 울린 알림이 없으면 0이다.
// rangereport.Alerts는 구간 안에서 꺼졌다 다시 울린 알림을 한 줄(첫 감지~마지막 울림)로 묶으므로
// 그런 알림은 실제 복구 시간보다 길게 잡힌다. 장애 기록지(#98)가 들어오면 그쪽 값을 쓴다.
func alertRecovery(ctx context.Context, src rangereport.Source, r rangereport.Range) Value {
	alerts, err := rangereport.Alerts(ctx, src, r)
	if err != nil {
		return failed("알림을 읽지 못함: %v", err)
	}
	worst := Value{Note: "울린 알림 없음 (장애 기록지 없음, 알림 기준)"}
	found := false
	for _, a := range alerts {
		if a.FiringAtStart {
			continue
		}
		v := Value{V: a.End.Sub(a.Start).Seconds(), Note: a.Name + " 첫 감지~마지막 울림 (장애 기록지 없음, 알림 기준)"}
		if a.FiringAtEnd {
			v.V, v.Open = r.To.Sub(a.Start).Seconds(), true
		}
		if !found || worse(v, worst) {
			worst, found = v, true
		}
	}
	return worst
}

func errorRate(ctx context.Context, src rangereport.Source, at time.Time, dur string) Value {
	total, err := promSum(ctx, src, `sum(increase(http_server_requests_seconds_count{`+vehicleAPI+`}[`+dur+`]))`, at)
	if err != nil {
		return failed("지표를 읽지 못함: %v", err)
	}
	if total <= 0 {
		return failed("차량 API 요청 없음")
	}
	errs, err := promSum(ctx, src, `sum(increase(http_server_requests_seconds_count{`+vehicleAPI+`,status=~"5.."}[`+dur+`]))`, at)
	if err != nil {
		return failed("지표를 읽지 못함: %v", err)
	}
	return Value{V: errs * 100 / total, Note: fmt.Sprintf("차량 API 5xx %.0f / %.0f건", errs, total)}
}

func latency(ctx context.Context, src rangereport.Source, at time.Time, dur string, q float64) Value {
	res, err := src.PromInstant(ctx, fmt.Sprintf(`histogram_quantile(%g, sum by (le) (increase(http_server_requests_seconds_bucket{%s}[%s])))`, q, vehicleAPI, dur), at)
	if err != nil {
		return failed("지표를 읽지 못함: %v", err)
	}
	if len(res) == 0 || math.IsNaN(res[0].Value) {
		return failed("차량 API 요청 없음")
	}
	if math.IsInf(res[0].Value, 1) {
		// 분위수가 가장 큰 bucket 경계(le) 위에 있다. 값은 모르지만 기준을 넘은 것으로 본다.
		return Value{Open: true, Note: "가장 큰 histogram bucket을 넘음"}
	}
	return Value{V: res[0].Value, Note: "차량 API 구간 전체"}
}

// promSum은 결과 값을 모두 더한다. 결과가 없으면 0이다.
func promSum(ctx context.Context, src rangereport.Source, q string, at time.Time) (float64, error) {
	res, err := src.PromInstant(ctx, q, at)
	if err != nil {
		return 0, err
	}
	sum := 0.0
	for _, s := range res {
		sum += s.Value
	}
	return sum, nil
}
