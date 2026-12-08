// Package firmware는 부하 시험용 가짜 펌웨어(.bin)를 만든다. 내용은 차종·버전·
// 크기로 정해지는 의사 난수라, 같은 옵션으로 다시 만들면 같은 sha256이 나온다.
// 0으로 채우지 않는 것은 압축·중복 제거로 전송량이 줄어 시험이 가벼워지지 않게
// 하려는 것이다.
package firmware

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// MaxSizeMB는 한 파일의 최대 크기다.
const MaxSizeMB = 2048

var (
	modelRe   = regexp.MustCompile(`^[A-Za-z0-9-]{1,64}$`)
	versionRe = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+$`)
)

// Request는 만들 펌웨어 옵션이다. 차종과 버전을 여러 개 주면 모든 짝을 만든다.
type Request struct {
	Models   []string `json:"models"`
	Versions []string `json:"versions"`
	SizeMB   int      `json:"sizeMb"`
	Dir      string   `json:"dir"`
	// Sign이 있으면 파일마다 불러 서명을 File에 넣는다. 실패하면 거기서 멈춘다.
	Sign func(File) (keyID, signature string, err error) `json:"-"`
}

// File은 만든 펌웨어 한 개다.
type File struct {
	Model   string `json:"model"`
	Version string `json:"version"`
	Name    string `json:"name"`
	Path    string `json:"path"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	// KeyID와 Signature는 Vault 서명 키 버전(v1)과 서명(base64)이다. 서명하지 않으면 빈 값이다.
	KeyID     string `json:"keyId"`
	Signature string `json:"signature"`
}

// Split은 쉼표·공백·줄바꿈으로 나누고 빈 값과 겹치는 값을 뺀다.
func Split(s string) []string {
	var out []string
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' }) {
		if !seen[f] {
			seen[f] = true
			out = append(out, f)
		}
	}
	return out
}

// Validate는 옵션을 확인한다.
func (r Request) Validate() error {
	if len(r.Models) == 0 || len(r.Versions) == 0 {
		return fmt.Errorf("차종과 버전을 하나 이상 넣는다")
	}
	for _, m := range r.Models {
		if !modelRe.MatchString(m) {
			return fmt.Errorf("차종 %q: 영문·숫자·- 1~64자", m)
		}
	}
	for _, v := range r.Versions {
		if !versionRe.MatchString(v) {
			return fmt.Errorf("버전 %q: 1.2.3 형식", v)
		}
	}
	if r.SizeMB < 1 || r.SizeMB > MaxSizeMB {
		return fmt.Errorf("크기는 1~%d MB", MaxSizeMB)
	}
	if r.Dir == "" {
		return fmt.Errorf("저장 폴더가 비어 있다")
	}
	return nil
}

// FileName은 <차종>-<버전>.bin이다.
func FileName(model, version string) string { return model + "-" + version + ".bin" }

// Generate는 차종×버전마다 파일을 Dir에 만들고, 같은 폴더에 목록 CSV
// (firmware.csv: 차종, 버전, 파일, 크기, sha256, 키 버전, 서명)를 쓴다. 같은 이름이
// 있으면 덮어쓴다. onFile은 파일 하나가 끝날 때마다 불린다. 서명이 실패해도 그때까지
// 만든 파일로 CSV를 쓰고 서명 오류를 돌려준다.
func Generate(r Request, onFile func(done, total int, f File)) ([]File, error) {
	if err := r.Validate(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(r.Dir, 0o755); err != nil {
		return nil, err
	}
	total := len(r.Models) * len(r.Versions)
	var files []File
	for _, m := range r.Models {
		for _, v := range r.Versions {
			f, err := write(r.Dir, m, v, int64(r.SizeMB)<<20)
			if err != nil {
				return files, err
			}
			if r.Sign != nil {
				if f.KeyID, f.Signature, err = r.Sign(f); err != nil {
					files = append(files, f)
					if werr := WriteCSV(r.Dir, files); werr != nil {
						return files, werr
					}
					return files, fmt.Errorf("%s 서명: %w", f.Name, err)
				}
			}
			files = append(files, f)
			if onFile != nil {
				onFile(len(files), total, f)
			}
		}
	}
	return files, WriteCSV(r.Dir, files)
}

// WriteCSV는 dir/firmware.csv에 목록을 쓴다. 서명(base64)에는 쉼표가 없다.
func WriteCSV(dir string, files []File) error {
	var b strings.Builder
	b.WriteString("model,version,file,size,sha256,keyId,signature\n")
	for _, f := range files {
		fmt.Fprintf(&b, "%s,%s,%s,%d,%s,%s,%s\n", f.Model, f.Version, f.Name, f.Size, f.SHA256, f.KeyID, f.Signature)
	}
	return os.WriteFile(filepath.Join(dir, "firmware.csv"), []byte(b.String()), 0o644)
}

// ReadCSV는 firmware.csv를 읽는다. 파일 경로는 CSV가 있는 폴더 기준이다.
func ReadCSV(path string) ([]File, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(string(b), "\r\n", "\n")), "\n")
	if len(lines) == 0 || !strings.HasPrefix(lines[0], "model,version,file,size,sha256") {
		return nil, fmt.Errorf("%s: firmware.csv 형식이 아닙니다(첫 줄 model,version,file,size,sha256,keyId,signature)", filepath.Base(path))
	}
	dir := filepath.Dir(path)
	var out []File
	for i, l := range lines[1:] {
		c := strings.Split(l, ",")
		if len(c) < 5 {
			return nil, fmt.Errorf("%d번째 줄 칸이 모자랍니다", i+2)
		}
		for len(c) < 7 {
			c = append(c, "")
		}
		size, err := strconv.ParseInt(c[3], 10, 64)
		if err != nil {
			return nil, fmt.Errorf("%d번째 줄 크기 %q: %w", i+2, c[3], err)
		}
		out = append(out, File{Model: c[0], Version: c[1], Name: c[2], Path: filepath.Join(dir, c[2]), Size: size, SHA256: c[4], KeyID: c[5], Signature: c[6]})
	}
	return out, nil
}

func write(dir, model, version string, size int64) (File, error) {
	name := FileName(model, version)
	path := filepath.Join(dir, name)
	tmp := path + ".tmp"
	out, err := os.Create(tmp)
	if err != nil {
		return File{}, err
	}
	h := sha256.New()
	w := bufio.NewWriterSize(io.MultiWriter(out, h), 1<<20)
	if _, err := io.CopyN(w, Content(model, version, size), size); err != nil {
		out.Close()
		os.Remove(tmp)
		return File{}, err
	}
	if err := w.Flush(); err != nil {
		out.Close()
		os.Remove(tmp)
		return File{}, err
	}
	if err := out.Close(); err != nil {
		os.Remove(tmp)
		return File{}, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return File{}, err
	}
	return File{Model: model, Version: version, Name: name, Path: path, Size: size, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

// Content는 차종·버전·크기로 정해지는 의사 난수 내용을 읽는 Reader다.
func Content(model, version string, size int64) io.Reader {
	seed := sha256.Sum256([]byte(fmt.Sprintf("orbit-loadtest-firmware\n%s\n%s\n%d", model, version, size)))
	return rand.NewChaCha8(seed)
}
