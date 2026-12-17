package runqueue

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// 작업 폴더 안의 파일 이름이다.
const (
	jobFile   = "job.json"
	stateFile = "state.json"
	logFile   = "log.txt"
)

// fileMode는 작업 폴더에 남기는 파일 권한이다. 분석 계정(orbit-analysis, 실행 서버 그룹)이 보고서를
// 읽게 그룹 읽기까지 연다(#107). 비밀값은 작업 폴더에 남기지 않는다(보고서는 redact 필터를 거침).
const fileMode fs.FileMode = 0o640

// store는 dir/<작업 ID>/ 폴더에 작업 정보·실행 상태·로그·보고서를 둔다.
type store struct {
	dir string
}

func (s store) jobDir(id int64) string { return filepath.Join(s.dir, strconv.FormatInt(id, 10)) }

// loadJobs는 dir 아래 작업 폴더를 모두 읽는다. job.json이 없는 폴더는 건너뛴다.
func (s store) loadJobs() ([]Job, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	var jobs []Job
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		if _, err := strconv.ParseInt(e.Name(), 10, 64); err != nil {
			continue
		}
		b, err := os.ReadFile(filepath.Join(s.dir, e.Name(), jobFile))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		var j Job
		if err := json.Unmarshal(b, &j); err != nil {
			return nil, fmt.Errorf("%s/%s: %w", e.Name(), jobFile, err)
		}
		jobs = append(jobs, j)
	}
	return jobs, nil
}

func (s store) saveJob(j Job) error {
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return err
	}
	return s.writeFile(j.ID, jobFile, b)
}

// writeFile은 임시 파일에 쓴 뒤 이름을 바꿔, 쓰는 도중 서버가 죽어도 앞 내용이 남게 한다. name이 하위 폴더
// 안(첨부/사진.png)이면 그 폴더를 만든다.
func (s store) writeFile(id int64, name string, data []byte) error {
	path := filepath.Join(s.jobDir(id), name)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(name)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	// 임시 파일은 0600으로 만들어지므로 바꿔 넣기 전에 권한을 연다
	if err := tmp.Chmod(fileMode); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

func (s store) readFile(id int64, name string) ([]byte, error) {
	return os.ReadFile(filepath.Join(s.jobDir(id), name))
}

// appendLog는 작업 로그에 시각과 글 한 줄을 붙인다.
func (s store) appendLog(id int64, at time.Time, text string) error {
	f, err := os.OpenFile(filepath.Join(s.jobDir(id), logFile), os.O_CREATE|os.O_APPEND|os.O_WRONLY, fileMode)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%s %s\n", at.Format(time.RFC3339), text)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
