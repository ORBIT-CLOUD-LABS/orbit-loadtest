package fleet

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestVerifyFaultValidate(t *testing.T) {
	ok := VerifyFault{Kind: VerifySignature, CampaignID: 3, TargetVersion: "1.0.1", KeyID: "v1"}
	require.NoError(t, ok.Validate())
	bad := []VerifyFault{
		{Kind: "x", CampaignID: 3, TargetVersion: "1.0.1", KeyID: "v1"},
		{Kind: VerifySignature, CampaignID: 0, TargetVersion: "1.0.1", KeyID: "v1"},
		{Kind: VerifySignature, CampaignID: 3, TargetVersion: "1.0", KeyID: "v1"},
		{Kind: VerifySignature, CampaignID: 3, TargetVersion: "1.0.1", KeyID: "1"},
		{Kind: VerifyHash, CampaignID: 3, TargetVersion: "1.0.1';x", KeyID: "v1"},
	}
	for _, f := range bad {
		assert.Error(t, f.Validate(), "%+v", f)
	}
	assert.NoError(t, VerifyFault{Kind: VerifyUnknownKey, CampaignID: 3, TargetVersion: "1.0.1"}.Validate())
}

func TestVerifyFaultScriptOrder(t *testing.T) {
	s := VerifyFaultScript("docker:29-cli", []string{"v1", "v2"}, VerifyFault{Kind: VerifySignature, CampaignID: 7, TargetVersion: "1.0.1", KeyID: "v1"})
	assert.Less(t, indexOf(s, "docker stop"), indexOf(s, "docker run --rm"), "켜진 차량은 바꾸기 전에 멈춘다")
	assert.Less(t, indexOf(s, "docker run --rm"), indexOf(s, "docker start"))
	assert.Contains(t, s, "INSTALLING")
}

func TestParseVerifyFault(t *testing.T) {
	r := ParseVerifyFault("ok v1\nbusy v2\nnone v3\nok v4\nrestarted 2\n")
	assert.Equal(t, VerifyFaultResult{Applied: 2, Busy: 1, Missing: 1, Restarted: 2}, r)
}

type faultState struct {
	VehicleID      string `json:"vehicle_id"`
	Status         string `json:"status"`
	CurrentVersion string `json:"current_version"`
	PendingUpdate  struct {
		CampaignID    int64  `json:"campaign_id"`
		TargetVersion string `json:"target_version"`
		Verification  struct {
			Size      int64  `json:"size"`
			SHA256    string `json:"sha256"`
			Signature string `json:"signature"`
			KeyID     string `json:"key_id"`
		} `json:"verification"`
	} `json:"pending_update"`
}

// 명령을 실제 셸로 돌려 에이전트가 읽을 수 있는 상태 파일이 나오는지 본다.
func TestVerifyFaultCmdWritesState(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh 없음")
	}
	for _, kind := range []string{VerifySignature, VerifyUnknownKey, VerifyHash} {
		t.Run(kind, func(t *testing.T) {
			base := t.TempDir()
			write := func(id, status string) string {
				d := filepath.Join(base, VolumePrefix+id, "_data")
				require.NoError(t, os.MkdirAll(d, 0o755))
				body := fmt.Sprintf("{\n  \"vehicle_id\": \"VIN-%s\",\n  \"status\": \"%s\",\n  \"current_version\": \"1.0.0\",\n  \"last_update\": {\"campaign_id\": 1}\n}\n", id, status)
				require.NoError(t, os.WriteFile(filepath.Join(d, "state.json"), []byte(body), 0o644))
				return d
			}
			idle := write("a", "IDLE")
			write("b", "DOWNLOADING")
			f := VerifyFault{Kind: kind, CampaignID: 42, TargetVersion: "1.0.1", KeyID: "v1"}
			out, err := exec.Command("sh", "-c", verifyFaultCmd(base, []string{"a", "b", "c"}, f)).CombinedOutput()
			require.NoError(t, err, string(out))
			assert.Equal(t, VerifyFaultResult{Applied: 1, Busy: 1, Missing: 1}, ParseVerifyFault(string(out)))

			raw, err := os.ReadFile(filepath.Join(idle, "state.json"))
			require.NoError(t, err)
			var st faultState
			require.NoError(t, json.Unmarshal(raw, &st), string(raw))
			assert.Equal(t, "VIN-a", st.VehicleID)
			assert.Equal(t, "INSTALLING", st.Status)
			assert.Equal(t, "1.0.0", st.CurrentVersion)
			assert.Equal(t, int64(42), st.PendingUpdate.CampaignID)
			assert.Equal(t, "1.0.1", st.PendingUpdate.TargetVersion)
			assert.Equal(t, int64(verifyFaultSize), st.PendingUpdate.Verification.Size)
			assert.NotEmpty(t, st.PendingUpdate.Verification.Signature)

			bin, err := os.ReadFile(filepath.Join(idle, "downloads", "42.bin"))
			require.NoError(t, err)
			assert.Len(t, bin, verifyFaultSize)
			sum := fmt.Sprintf("%x", sha256.Sum256(bin))
			if kind == VerifyHash {
				assert.NotEqual(t, sum, st.PendingUpdate.Verification.SHA256)
			} else {
				assert.Equal(t, sum, st.PendingUpdate.Verification.SHA256)
			}
			if kind == VerifyUnknownKey {
				assert.Equal(t, unknownKeyID, st.PendingUpdate.Verification.KeyID)
			} else {
				assert.Equal(t, "v1", st.PendingUpdate.Verification.KeyID)
			}
		})
	}
}
