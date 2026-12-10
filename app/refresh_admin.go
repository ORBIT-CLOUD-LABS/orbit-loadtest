package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/fleet"
	"github.com/ORBIT-CLOUD-LABS/orbit-loadtest/app/internal/keychain"
)

// refreshAdmin은 다른 앱의 새로고침 주기를 정할 수 있는 GitHub 계정이다.
const refreshAdmin = "hyn128"

// githubAPI는 GitHub REST 주소다. 테스트에서 바꾼다.
var githubAPI = "https://api.github.com"

// GitHubLogin은 키체인 GitHub PAT(orbit-github-pat)의 계정 이름이다. PAT가 없으면 빈 값이다.
// 한 번 확인하면 앱을 끌 때까지 기억한다.
func (a *App) GitHubLogin() (string, error) {
	a.mu.Lock()
	login := a.ghLogin
	a.mu.Unlock()
	if login != "" {
		return login, nil
	}
	pat, err := keychain.GitHubPAT.Get()
	if err != nil || pat == "" {
		return "", nil
	}
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	login, err = githubLogin(ctx, http.DefaultClient, pat)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	a.ghLogin = login
	a.mu.Unlock()
	return login, nil
}

func githubLogin(ctx context.Context, hc *http.Client, pat string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, githubAPI+"/user", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+pat)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("GitHub 계정 확인: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub 계정 확인: HTTP %d (PAT 만료 여부 확인)", resp.StatusCode)
	}
	var u struct {
		Login string `json:"login"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&u); err != nil {
		return "", err
	}
	return u.Login, nil
}

// IsRefreshAdmin은 이 앱의 GitHub 계정이 다른 앱의 새로고침 주기를 정할 수 있는지다.
func (a *App) IsRefreshAdmin() bool {
	login, err := a.GitHubLogin()
	return err == nil && strings.EqualFold(login, refreshAdmin)
}

// SetClientRefresh는 앱 하나(owner, 계정@컴퓨터)의 새로고침 주기를 정한다. seconds가
// 0이면 지정을 풀어 그 앱이 자기 설정을 쓰게 한다. hyn128 계정만 할 수 있다.
func (a *App) SetClientRefresh(owner string, seconds int) error {
	if !a.IsRefreshAdmin() {
		return fmt.Errorf("다른 앱의 새로고침 주기는 %s 계정만 바꿀 수 있습니다", refreshAdmin)
	}
	if owner == "" {
		return fmt.Errorf("앱을 고르지 않았습니다")
	}
	if seconds != 0 && seconds < 5 {
		return fmt.Errorf("새로고침 주기는 5초 이상입니다")
	}
	// 바꾸기 직전 io의 지정을 다시 읽어 그사이 바뀐 다른 앱 몫을 덮지 않는다.
	snap, err := a.StatusFor([]string{fleet.PartIO})
	if err != nil {
		return err
	}
	rule := fleet.RefreshRule{Clients: map[string]int{}}
	if snap.Refresh != nil {
		for k, v := range snap.Refresh.Clients {
			rule.Clients[k] = v
		}
	}
	if seconds == 0 {
		delete(rule.Clients, owner)
	} else {
		rule.Clients[owner] = seconds
	}
	rule.By, rule.At = refreshAdmin, time.Now().Unix()
	script, err := fleet.SetRefreshRuleScript(rule)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
	defer cancel()
	_, err = a.runner().Run(ctx, script)
	return err
}
