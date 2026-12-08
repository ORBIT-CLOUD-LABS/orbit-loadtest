package firmware

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGenerate(t *testing.T) {
	dir := t.TempDir()
	r := Request{Models: Split("SONATA, AVANTE"), Versions: Split("1.1.0 1.2.0,1.1.0"), SizeMB: 1, Dir: dir}
	var seen []int
	files, err := Generate(r, func(done, total int, _ File) { seen = append(seen, done*10+total) })
	require.NoError(t, err)
	require.Len(t, files, 4)
	assert.Equal(t, []int{14, 24, 34, 44}, seen)

	f := files[0]
	assert.Equal(t, "SONATA-1.1.0.bin", f.Name)
	data, err := os.ReadFile(f.Path)
	require.NoError(t, err)
	assert.Len(t, data, 1<<20)
	sum := sha256.Sum256(data)
	assert.Equal(t, hex.EncodeToString(sum[:]), f.SHA256)

	// 같은 옵션이면 같은 내용, 다른 버전이면 다른 내용
	again, err := Generate(Request{Models: []string{"SONATA"}, Versions: []string{"1.1.0"}, SizeMB: 1, Dir: t.TempDir()}, nil)
	require.NoError(t, err)
	assert.Equal(t, f.SHA256, again[0].SHA256)
	assert.NotEqual(t, files[0].SHA256, files[1].SHA256)

	csv, err := os.ReadFile(filepath.Join(dir, "firmware.csv"))
	require.NoError(t, err)
	assert.Contains(t, string(csv), "SONATA,1.1.0,SONATA-1.1.0.bin,1048576,"+f.SHA256)
	_, err = os.Stat(f.Path + ".tmp")
	assert.True(t, os.IsNotExist(err))
}

func TestValidate(t *testing.T) {
	ok := Request{Models: []string{"SONATA"}, Versions: []string{"1.1.0"}, SizeMB: 10, Dir: "/tmp"}
	require.NoError(t, ok.Validate())
	for name, r := range map[string]Request{
		"no model":    {Versions: []string{"1.1.0"}, SizeMB: 1, Dir: "/tmp"},
		"bad model":   {Models: []string{"../x"}, Versions: []string{"1.1.0"}, SizeMB: 1, Dir: "/tmp"},
		"bad version": {Models: []string{"A"}, Versions: []string{"v1"}, SizeMB: 1, Dir: "/tmp"},
		"too big":     {Models: []string{"A"}, Versions: []string{"1.0.0"}, SizeMB: MaxSizeMB + 1, Dir: "/tmp"},
		"no dir":      {Models: []string{"A"}, Versions: []string{"1.0.0"}, SizeMB: 1},
	} {
		assert.Error(t, r.Validate(), name)
	}
}

func TestGenerateSign(t *testing.T) {
	dir := t.TempDir()
	r := Request{Models: []string{"SONATA"}, Versions: []string{"1.1.0", "1.2.0"}, SizeMB: 1, Dir: dir,
		Sign: func(f File) (string, string, error) { return "v1", "sig-" + f.Version, nil }}
	files, err := Generate(r, nil)
	require.NoError(t, err)
	assert.Equal(t, "v1", files[1].KeyID)
	assert.Equal(t, "sig-1.2.0", files[1].Signature)
	csv, err := os.ReadFile(filepath.Join(dir, "firmware.csv"))
	require.NoError(t, err)
	assert.Contains(t, string(csv), "model,version,file,size,sha256,keyId,signature\n")
	assert.Contains(t, string(csv), ","+files[0].SHA256+",v1,sig-1.1.0\n")

	// 서명이 실패하면 거기서 멈추고, 만든 파일까지 CSV에 남긴다
	r.Dir = t.TempDir()
	r.Sign = func(File) (string, string, error) { return "", "", assert.AnError }
	files, err = Generate(r, nil)
	require.ErrorIs(t, err, assert.AnError)
	require.Len(t, files, 1)
	csv, err = os.ReadFile(filepath.Join(r.Dir, "firmware.csv"))
	require.NoError(t, err)
	assert.Contains(t, string(csv), "SONATA-1.1.0.bin")
}

func TestReadCSV(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "firmware.csv")
	require.NoError(t, os.WriteFile(path, []byte("model,version,file,size,sha256,keyId,signature\r\nSONATA,1.1.0,SONATA-1.1.0.bin,10485760,abc,v1,sig==\r\nVENUE,1.2.0,VENUE-1.2.0.bin,5,def\r\n"), 0o644))
	files, err := ReadCSV(path)
	require.NoError(t, err)
	require.Len(t, files, 2)
	assert.Equal(t, File{Model: "SONATA", Version: "1.1.0", Name: "SONATA-1.1.0.bin", Path: filepath.Join(dir, "SONATA-1.1.0.bin"), Size: 10485760, SHA256: "abc", KeyID: "v1", Signature: "sig=="}, files[0])
	assert.Empty(t, files[1].Signature)

	require.NoError(t, os.WriteFile(path, []byte("a,b\n1,2\n"), 0o644))
	_, err = ReadCSV(path)
	assert.Error(t, err)
}
