package catalog

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedCatalog(t *testing.T) *Catalog {
	t.Helper()
	c, err := Seed()
	require.NoError(t, err)
	return c
}

func TestSeedIsValidAndCoversIssueItems(t *testing.T) {
	c := seedCatalog(t)
	assert.Empty(t, c.Validate())

	kinds := map[ItemKind]int{}
	scenarioTypes := map[string]bool{}
	faultParts := map[string]bool{}
	for _, it := range c.Items {
		kinds[it.Kind]++
		assert.Equal(t, AuthorHuman, it.Author, it.ID)
		switch it.Kind {
		case KindScenario:
			scenarioTypes[it.Scenario.Type] = true
		case KindFleet:
			assert.Equal(t, 2000, it.Fleet.Total(), it.ID)
		case KindFault:
			faultParts[it.Fault.Part] = true
		}
	}
	assert.Equal(t, 5, kinds[KindScenario])
	assert.Equal(t, 2, kinds[KindFleet])
	assert.Len(t, scenarioTypes, len(ScenarioTypes))
	for _, p := range Parts() {
		if p.Kind == PartInfraFault {
			assert.True(t, faultParts[p.ID], "인프라 장애 %s 항목이 없다", p.ID)
		}
	}
	canary, ok := c.Find("scenario-canary-phased")
	require.True(t, ok)
	assert.Equal(t, "fleet-porter", canary.Scenario.Fleet)
}

func TestSaveLoadRoundTrip(t *testing.T) {
	c := seedCatalog(t)
	path := filepath.Join(t.TempDir(), "catalog.json")
	require.NoError(t, c.Save(path))
	got, err := Load(path)
	require.NoError(t, err)
	assert.Equal(t, c, got)
}

func TestLoadRejectsNewerVersion(t *testing.T) {
	_, err := decode([]byte(`{"version": 99, "items": []}`), "x")
	assert.ErrorContains(t, err, "더 새 형식")
}

func TestLoadRejectsInvalidCatalog(t *testing.T) {
	_, err := decode([]byte(`{"version": 1, "items": [
	  {"id": "s", "kind": "scenario", "scenario": {"type": "full-rollout", "fleet": "s"}, "status": "new", "author": "human", "reason": "x"}]}`), "x")
	assert.ErrorContains(t, err, `목록에 없는 차량 묶음 "s"`)
}

func TestUsable(t *testing.T) {
	c := seedCatalog(t)
	_, err := c.Usable("scenario-full-rollout")
	assert.NoError(t, err)

	_, err = c.Usable("nope")
	assert.ErrorContains(t, err, "목록에 없는")

	it, _ := c.Find("fault-nginx-stop")
	it.Status = StatusDisabled
	_, err = c.Usable("fault-nginx-stop")
	assert.ErrorContains(t, err, "사용 안 함")

	fleet, _ := c.Find("fleet-porter")
	fleet.Status = StatusDisabled
	_, err = c.Usable("scenario-canary-phased")
	assert.ErrorContains(t, err, "차량 묶음")
}

func TestValidateFindsBrokenItems(t *testing.T) {
	c := seedCatalog(t)
	dup := c.Items[0]
	dup.Status = "maybe"
	c.Items = append(c.Items, dup)
	p := c.Validate()
	assert.Contains(t, p, "항목 ID fleet-five-models가 두 번 있습니다")
	assert.Contains(t, p, `fleet-five-models: 모르는 상태 "maybe"`)
}
