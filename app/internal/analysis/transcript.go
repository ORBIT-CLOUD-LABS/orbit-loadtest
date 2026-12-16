package analysis

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
)

// doneType은 분석 계정 쪽(cmd/orbit-analysis)이 Claude 기록 뒤에 쓰는 마지막 줄의 type이다.
const doneType = "orbit-analysis"

// Done은 분석 계정 쪽이 마지막에 쓰는 줄이다. 이 줄이 없으면 제한 시간·중단으로 끊긴 것이다.
type Done struct {
	Type  string `json:"type"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// WriteDone은 마지막 줄을 쓴다. err가 nil이면 성공이다.
func WriteDone(w io.Writer, err error) error {
	d := Done{Type: doneType, OK: err == nil}
	if err != nil {
		d.Error = err.Error()
	}
	b, merr := json.Marshal(d)
	if merr != nil {
		return merr
	}
	_, werr := w.Write(append(b, '\n'))
	return werr
}

// ToolUse는 Claude가 부른 도구 하나다.
type ToolUse struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// Result는 Claude Code stream-json의 마지막 결과 줄(type result)이다.
type Result struct {
	Subtype           string `json:"subtype"`
	IsError           bool   `json:"is_error"`
	Result            string `json:"result"`
	NumTurns          int    `json:"num_turns"`
	PermissionDenials []struct {
		ToolName  string `json:"tool_name"`
		ToolUseID string `json:"tool_use_id"`
	} `json:"permission_denials"`
}

// Transcript는 한 번 부른 기록이다.
type Transcript struct {
	Uses   []ToolUse
	Result *Result
	Done   *Done
}

// event는 stream-json 한 줄에서 읽는 부분이다.
type event struct {
	Type    string `json:"type"`
	Message struct {
		Content []struct {
			Type string `json:"type"`
			ToolUse
		} `json:"content"`
	} `json:"message"`
}

// ReadTranscript는 소켓에서 온 기록을 끝까지 읽어 log에 그대로 남기고 도구 사용·결과를 모은다.
// 읽지 못하는 줄은 남기기만 한다.
func ReadTranscript(r io.Reader, log io.Writer) (Transcript, error) {
	var t Transcript
	br := bufio.NewReader(r)
	for {
		line, err := br.ReadBytes('\n')
		if len(line) > 0 {
			if _, werr := log.Write(line); werr != nil {
				return t, fmt.Errorf("기록 남기기: %w", werr)
			}
			t.add(line)
		}
		if errors.Is(err, io.EOF) {
			return t, nil
		}
		if err != nil {
			return t, err
		}
	}
}

func (t *Transcript) add(line []byte) {
	var ev event
	if json.Unmarshal(line, &ev) != nil {
		return
	}
	switch ev.Type {
	case "assistant":
		for _, c := range ev.Message.Content {
			if c.Type == "tool_use" {
				t.Uses = append(t.Uses, c.ToolUse)
			}
		}
	case "result":
		var res Result
		if json.Unmarshal(line, &res) == nil {
			t.Result = &res
		}
	case doneType:
		var d Done
		if json.Unmarshal(line, &d) == nil {
			t.Done = &d
		}
	}
}

// Err는 부르기가 끝까지 성공했는지다.
func (t Transcript) Err() error {
	switch {
	case t.Done == nil:
		return errors.New("분석 계정 쪽이 끝을 알리지 않았습니다(제한 시간 초과 또는 중단)")
	case !t.Done.OK:
		return errors.New(t.Done.Error)
	case t.Result == nil:
		return errors.New("Claude 결과 줄이 없습니다")
	case t.Result.IsError:
		return fmt.Errorf("Claude 실패(%s): %s", t.Result.Subtype, oneLine(t.Result.Result))
	}
	return nil
}

// Denied는 권한 설정이 막아 실행되지 않은 도구 사용 수다.
func (t Transcript) Denied() int {
	if t.Result == nil {
		return 0
	}
	return len(t.Result.PermissionDenials)
}

// readOnlyTools는 파일을 읽기만 하거나 Claude 안에서만 도는 도구다(할 일 목록, 하위 에이전트, 도구 찾기).
// 하위 에이전트의 도구 사용도 같은 기록에 나오므로 따로 검사된다.
var readOnlyTools = []string{"Read", "Glob", "Grep", "LS", "TodoWrite", "Task", "Agent", "ToolSearch",
	"TaskCreate", "TaskUpdate", "TaskList", "TaskGet"}

// Violations는 실행된 도구 사용 가운데 허용 밖인 것이다. 권한 설정(analysis/settings.json)이 막은 시도는
// 실행되지 않았으므로 빼고, 실행된 것만 본다. 허용은 조회 명령(QueryCommand)과 분석 쓰기 경로(Dirs.Writable)
// 쓰기, 읽기 도구다. 그 밖의 도구(웹 요청, MCP, 모르는 도구)는 모두 허용 밖이다.
func (t Transcript) Violations(d Dirs) []string {
	denied := map[string]bool{}
	if t.Result != nil {
		for _, p := range t.Result.PermissionDenials {
			denied[p.ToolUseID] = true
		}
	}
	var out []string
	for _, u := range t.Uses {
		if denied[u.ID] {
			continue
		}
		var in struct {
			Command  string `json:"command"`
			FilePath string `json:"file_path"`
		}
		_ = json.Unmarshal(u.Input, &in)
		switch {
		case u.Name == "Bash":
			if err := QueryCommand(in.Command); err != nil {
				out = append(out, fmt.Sprintf("Bash %q: %v", oneLine(in.Command), err))
			}
		case u.Name == "Edit" || u.Name == "Write" || u.Name == "MultiEdit":
			if !d.Writable(in.FilePath) {
				out = append(out, fmt.Sprintf("%s %s: 분석 쓰기 폴더 밖", u.Name, in.FilePath))
			}
		case slices.Contains(readOnlyTools, u.Name):
		default:
			out = append(out, fmt.Sprintf("%s: 허용하지 않는 도구", u.Name))
		}
	}
	return out
}

// queryPrefix는 분석 계정이 실행할 수 있는 단 하나의 명령이다(sudoers와 같다).
const queryPrefix = "sudo -u orbit-query /usr/local/bin/orbit-query "

// queryKinds는 조회 래퍼의 조회 종류다(internal/query). 그 안의 허용 목록은 래퍼가 다시 본다.
var queryKinds = []string{"prom", "grafana", "search", "kubectl", "journal"}

// QueryCommand는 Bash 명령이 조회 래퍼 하나만 부르는지 본다. 따옴표 밖의 명령 잇기·파이프·방향 바꾸기와
// 따옴표 밖·큰따옴표 안의 명령 치환은 받지 않는다(PromQL의 `a|b`처럼 따옴표 안 문자는 그대로 둔다).
// 작은따옴표 밖의 \는 셸처럼 다음 글자 하나를 문자 그대로로 보고 건너뛴다(`\'`·`"\\"`로 따옴표 구분을 속이지 못하게).
func QueryCommand(cmd string) error {
	cmd = strings.TrimSpace(cmd)
	rest, ok := strings.CutPrefix(cmd, queryPrefix)
	if !ok {
		return errors.New("조회 래퍼(sudo -u orbit-query /usr/local/bin/orbit-query)가 아님")
	}
	kind, _, _ := strings.Cut(rest, " ")
	if !slices.Contains(queryKinds, kind) {
		return fmt.Errorf("모르는 조회 %q", kind)
	}
	var quote rune
	prev, escaped := rune(0), false
	for _, c := range rest {
		if escaped {
			if c == '\n' {
				return errors.New("줄바꿈·명령 치환은 받지 않음")
			}
			escaped, prev = false, 0
			continue
		}
		switch {
		case quote == '\'':
			if c == '\'' {
				quote = 0
			}
		case c == '\n' || c == '`' || (c == '(' && prev == '$'):
			return errors.New("줄바꿈·명령 치환은 받지 않음")
		case c == '\\':
			escaped = true
		case quote == '"':
			if c == '"' {
				quote = 0
			}
		case c == '\'' || c == '"':
			quote = c
		case strings.ContainsRune(";&|<>", c):
			return fmt.Errorf("따옴표 밖 %q는 받지 않음(명령 잇기·파이프·방향 바꾸기)", c)
		}
		prev = c
	}
	if quote != 0 || escaped {
		return errors.New("닫히지 않은 따옴표")
	}
	return nil
}

func oneLine(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > 200 {
		return string(r[:200]) + "…"
	}
	return s
}
