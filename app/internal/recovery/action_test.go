package recovery

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recorder는 실행 수단 호출을 적는다.
type recorder struct{ calls []string }

func (rec *recorder) actions() Actions {
	return Actions{
		Infra: func(_ context.Context, cmd string) error { rec.calls = append(rec.calls, "infra "+cmd); return nil },
		Vehicle: func(_ context.Context, action string, r Round) error {
			rec.calls = append(rec.calls, "vehicle "+action+" "+r.RunID)
			return nil
		},
		DeactivateCampaign: func(_ context.Context, name string) error {
			rec.calls = append(rec.calls, "campaign "+name)
			return nil
		},
	}
}

func TestExecuteDispatchesByKind(t *testing.T) {
	ctx := context.Background()
	rec := &recorder{}
	a := rec.actions()

	r := nginxRound()
	require.NoError(t, a.Execute(ctx, r, Check(r, []string{"c-1"}, submit("recovery.service-start", "rp-cdn-2:nginx"))))
	require.NoError(t, a.Execute(ctx, r, Check(r, []string{"c-1"}, submit(CampaignDeactivate, "c-1"))))
	vr := Round{RunID: "run-2", FaultPart: "vehicle.mass-reboot"}
	require.NoError(t, a.Execute(ctx, vr, Check(vr, nil, submit("recovery.vehicle-start", ""))))

	assert.Equal(t, []string{
		"infra recovery.service-start rp-cdn-2:nginx",
		"campaign c-1",
		"vehicle recovery.vehicle-start run-2",
	}, rec.calls)
}

func TestExecuteRefusesRejectedDecision(t *testing.T) {
	rec := &recorder{}
	r := nginxRound()
	err := rec.actions().Execute(context.Background(), r, Check(r, nil, submit("recovery.vm-start", "rp-cdn-2")))
	assert.Error(t, err)
	assert.Empty(t, rec.calls)
}

func TestExecuteNotWired(t *testing.T) {
	r := nginxRound()
	err := Actions{}.Execute(context.Background(), r, Check(r, nil, submit("recovery.service-start", "rp-cdn-2:nginx")))
	assert.ErrorIs(t, err, errNotWired)
}

func TestInfraCommand(t *testing.T) {
	cmd, err := InfraCommand("recovery.pod-ready", "ota-main/orbit-server")
	require.NoError(t, err)
	assert.Equal(t, "recovery.pod-ready ota-main/orbit-server", cmd)

	for _, target := range []string{"", "rp-cdn-2:nginx; rm -rf /", "RP-CDN-2", "rp cdn"} {
		_, err := InfraCommand("recovery.service-start", target)
		assert.Error(t, err, target)
	}
}
