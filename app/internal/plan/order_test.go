package plan

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/catalog"
)

func TestOrderRunsHumanPlansFirst(t *testing.T) {
	at := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	subs := []Submission{
		{File: "claude-1.json", Author: catalog.AuthorClaude, SubmittedAt: at},
		{File: "human-late.json", Author: catalog.AuthorHuman, SubmittedAt: at.Add(time.Hour)},
		{File: "claude-0.json", Author: catalog.AuthorClaude, SubmittedAt: at},
		{File: "human-early.json", Author: catalog.AuthorHuman, SubmittedAt: at.Add(time.Minute)},
		{File: "claude-old.json", Author: catalog.AuthorClaude, SubmittedAt: at.Add(-time.Hour)},
	}
	Order(subs)

	var got []string
	for _, s := range subs {
		got = append(got, s.File)
	}
	assert.Equal(t, []string{"human-early.json", "human-late.json", "claude-old.json", "claude-0.json", "claude-1.json"}, got)
}
