package fleet

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

func TestParseSharedScenario(t *testing.T) {
	got := ParseSharedScenario("1700000000\t{\"owner\":\"a@mac\"}")
	if got == nil || got.ModTime != 1700000000 || string(got.Doc) != `{"owner":"a@mac"}` {
		t.Fatalf("got %+v", got)
	}
	for _, bad := range []string{"", "x\t{}", "1700000000\t{", "1700000000"} {
		if ParseSharedScenario(bad) != nil {
			t.Errorf("%q: want nil", bad)
		}
	}
}

// 쓴 진행을 현황 스크립트와 같은 방식으로 다시 읽어 ParseStatus가 꺼내는지 본다.
func TestShareScenarioRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash 없음")
	}
	home := t.TempDir()
	run := func(script string) string {
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = append(os.Environ(), "HOME="+home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	run(ShareScenarioScript([]byte("{\"owner\":\"a@mac\",\n\"title\":\"it's 1209\"}")))
	out := run(ReadSharedScenarioScript())
	if !strings.HasPrefix(out, sectionScenario+"\n") {
		t.Fatalf("out = %q", out)
	}
	snap := ParseStatus(out)
	if snap.SharedScenario == nil || !strings.Contains(string(snap.SharedScenario.Doc), "it's 1209") {
		t.Fatalf("snap = %+v", snap.SharedScenario)
	}
}

// 앱 두 개가 알린 뒤 하나가 나가면 현황에 남은 하나만 보이는지 본다.
func TestHeartbeatRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("bash 없음")
	}
	home := t.TempDir()
	run := func(script string) string {
		cmd := exec.Command("bash", "-c", script)
		cmd.Env = append(os.Environ(), "HOME="+home)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	run(HeartbeatScript("a@mac 1", []byte(`{"owner":"a@mac 1"}`)))
	run(HeartbeatScript(`b@win\pc`, []byte(`{"owner":"b@win"}`)))
	read := "echo '" + sectionClients + "'\n" + `for f in "$HOME/` + ClientsDir + `"/*.json; do [ -f "$f" ] && printf '%s\t' "$(stat -c %Y "$f")" && tr -d '\n' < "$f" && echo; done` + "\n"
	if got := ParseStatus(run(read)).Clients; len(got) != 2 {
		t.Fatalf("clients = %d", len(got))
	}
	run(LeaveScript("a@mac 1"))
	got := ParseStatus(run(read)).Clients
	if len(got) != 1 || !strings.Contains(string(got[0].Doc), "b@win") {
		t.Fatalf("after leave = %+v", got)
	}
}
