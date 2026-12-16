package recovery

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/plan"
)

func nginxRound() Round {
	return Round{
		RunID:     "run-1",
		Combo:     plan.Combo{Scenario: "scenario-constant-load", Fault: "fault-nginx-stop"},
		FaultPart: "infra.service-stop", FaultTargets: []string{"rp-cdn-2:nginx"},
	}
}

func submit(action, target string) Submission {
	return Submission{File: "r.json", Author: catalog.AuthorClaude, Request: Request{Action: action, Target: target, Reason: "원인"}}
}

func TestCheckRunsListedRecoveryForRoundFault(t *testing.T) {
	d := Check(nginxRound(), nil, submit("recovery.service-start", "rp-cdn-2:nginx"))
	require.True(t, d.OK(), d.Problems)
	assert.Equal(t, "recovery.service-start", d.Entry.Action)
	assert.Contains(t, d.Message(), "복구 요청 통과")
}

func TestCheckRejectsOutsideList(t *testing.T) {
	r := nginxRound()
	for name, tc := range map[string]struct {
		s    Submission
		want string
	}{
		"목록 밖 동작":   {submit("shell", "rp-cdn-2:nginx"), "복구 목록에 없는 복구 shell"},
		"장애 부품":     {submit("infra.service-stop", "rp-cdn-2:nginx"), "복구 목록에 없는 복구"},
		"다른 장애 짝":   {submit("recovery.vm-start", "rp-cdn-2"), "복구 짝이 아닙니다"},
		"다른 대상":     {submit("recovery.service-start", "rp-cdn-1:nginx"), "이번 회차 장애 대상"},
		"손대지 않는 대상": {submit("recovery.service-start", "vault-1:nginx"), "이번 회차 장애 대상"},
		"남은 캠페인 없음": {submit(CampaignDeactivate, "c-1"), "남아 있지 않습니다"},
		"차량 복구":     {submit("recovery.vehicle-start", ""), "복구 짝이 아닙니다"},
		"이유 없음": {Submission{File: "r.json", Request: Request{Action: "recovery.service-start", Target: "rp-cdn-2:nginx"}},
			"고른 이유가 없습니다"},
	} {
		d := Check(r, nil, tc.s)
		assert.Equal(t, VerdictRejected, d.Verdict, name)
		assert.Contains(t, d.Message(), tc.want, name)
		assert.Contains(t, d.Message(), "실행 안 함", name)
	}
}

func TestCheckCampaignAndVehicle(t *testing.T) {
	r := Round{RunID: "run-2", FaultPart: "vehicle.netem"}
	assert.True(t, Check(r, []string{"c-1"}, submit(CampaignDeactivate, "c-1")).OK())
	assert.False(t, Check(r, []string{"c-1"}, submit(CampaignDeactivate, "c-2")).OK())
	assert.True(t, Check(r, nil, submit("recovery.netem-clear", "")).OK())
	assert.False(t, Check(r, nil, submit("recovery.netem-clear", "rp-cdn-2")).OK(), "차량 복구는 대상을 받지 않는다")
}

func TestCheckNoMatch(t *testing.T) {
	d := Check(nginxRound(), nil, submit("", ""))
	assert.Equal(t, VerdictNoMatch, d.Verdict)
	assert.False(t, d.OK())
	assert.Contains(t, d.Message(), "맞는 복구가 목록에 없음")
}

func TestCandidates(t *testing.T) {
	got := Candidates(nginxRound(), []string{"c-1"})
	require.Len(t, got, 2)
	assert.Equal(t, "recovery.service-start", got[0].Entry.Action)
	assert.Equal(t, "rp-cdn-2:nginx", got[0].Target)
	assert.Equal(t, CampaignDeactivate, got[1].Entry.Action)

	assert.Empty(t, Candidates(Round{RunID: "run-3"}, nil), "장애도 남은 캠페인도 없으면 맞는 복구가 없다")
}

func TestNewRound(t *testing.T) {
	c, err := catalog.Seed()
	require.NoError(t, err)
	run := &plan.Run{Combo: plan.Combo{Scenario: "scenario-constant-load", Fault: "fault-nginx-stop"},
		Fault: &plan.FaultChoice{Item: "fault-nginx-stop", Targets: []string{"rp-cdn-2:nginx"}}}
	r, err := NewRound("run-1", run, c)
	require.NoError(t, err)
	assert.Equal(t, nginxRound(), r)

	r, err = NewRound("run-2", &plan.Run{Combo: plan.Combo{Scenario: "scenario-constant-load"}}, c)
	require.NoError(t, err)
	assert.Empty(t, r.FaultPart)

	_, err = NewRound("run-3", &plan.Run{Fault: &plan.FaultChoice{Item: "nope"}}, c)
	assert.Error(t, err)
}
