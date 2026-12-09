package main

import (
	"encoding/json"
	"testing"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/scenario"
)

func snapWith(t *testing.T, r SharedRun, mod, now int64) fleet.Snapshot {
	t.Helper()
	doc, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return fleet.Snapshot{Host: fleet.Host{Time: now}, SharedScenario: &fleet.SharedScenario{ModTime: mod, Doc: doc}}
}

func TestOthersRun(t *testing.T) {
	running := SharedRun{Owner: "a@mac1", State: scenario.State{Running: true, Scenario: scenario.Scenario{Title: "1209"}}}
	cases := []struct {
		name  string
		snap  fleet.Snapshot
		owner string
		busy  bool
	}{
		{"없음", fleet.Snapshot{}, "b@mac2", false},
		{"남이 실행 중", snapWith(t, running, 1000, 1030), "b@mac2", true},
		{"내 것", snapWith(t, running, 1000, 1030), "a@mac1", false},
		{"오래 안 바뀜", snapWith(t, running, 1000, 1000+shareStale), "b@mac2", false},
		{"끝남", snapWith(t, SharedRun{Owner: "a@mac1", State: scenario.State{Finished: true}}, 1000, 1010), "b@mac2", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r, busy := othersRun(c.snap, c.owner)
			if busy != c.busy {
				t.Fatalf("busy = %v, want %v (%+v)", busy, c.busy, r)
			}
		})
	}
}

func TestSharedRunAge(t *testing.T) {
	r, ok := sharedRun(snapWith(t, SharedRun{Owner: "a@mac1"}, 1000, 1045))
	if !ok || r.AgeSeconds != 45 || r.Title() != "" {
		t.Fatalf("got %+v ok=%v", r, ok)
	}
}
