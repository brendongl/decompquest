package main

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Config is everything the user chose in the wizard. Stored as JSON in the app data folder.
type Config struct {
	SetupDone  bool   `json:"setupDone"`
	ConsentAt  string `json:"consentAt"`  // when the player ticked the notice before the first shift
	TimeFormat string `json:"timeFormat"` // "12h" or "24h"

	// AI
	Provider    string  `json:"provider"` // "claude" | "codex" | "api"
	ClaudeModel string  `json:"claudeModel"`
	CodexModel  string  `json:"codexModel"`
	APIVendor   string  `json:"apiVendor"` // openrouter | anthropic | openai | google | deepseek | custom
	APIKey      string  `json:"apiKey,omitempty"`
	APIBase     string  `json:"apiBase,omitempty"` // custom OpenAI-compatible URL
	APIModel    string  `json:"apiModel"`
	MoneyCap    float64 `json:"moneyCap"` // USD per week, API keys only

	// Leftover rules
	IdleMinutes int  `json:"idleMinutes"` // legacy setting; ignored, shifts are manually controlled
	ReservePct  int  `json:"reservePct"`  // keep this % of the week for the user
	PaceWeek    bool `json:"paceWeek"`    // spread the allowed share over the week instead of using it at once
	Workers     int  `json:"workers"`     // functions worked on at once (decompdecomp projects); 0 = one

	// Computer
	WorkDir string `json:"workDir"`
	CPUPct  int    `json:"cpuPct"`
	RAMPct  int    `json:"ramPct"`
	DiskGB  int    `json:"diskGB"`

	// Shift timer: 0 = until paused / out of usage
	ShiftHours  float64 `json:"shiftHours"`
	AutoStart   bool    `json:"autoStart"`
	ShiftActive bool    `json:"shiftActive"`

	// Games
	Projects []ProjectChoice `json:"projects"`

	// Hand-in
	HandIn      string `json:"handIn"` // "" = not chosen yet | "github"; sending also needs a yes per game (handin_choice.go)
	Nickname    string `json:"nickname"`
	GitHubToken string `json:"githubToken,omitempty"`
	GitHubUser  string `json:"githubUser,omitempty"`

	// Stats + remote link
	StatsOptIn bool   `json:"statsOptIn"`
	InstallID  string `json:"installId"`
	LinkCode   string `json:"linkCode"`
	LinkSecret string `json:"linkSecret"`
	RelayURL   string `json:"relayUrl"`
	RemoteMode string `json:"remoteMode"` // "relay" | "tunnel" | "off"
}

type ProjectChoice struct {
	ID       string `json:"id"`
	Enabled  bool   `json:"enabled"`
	GameFile string `json:"gameFile"` // path to the user's verified game file
	GameOK   bool   `json:"gameOk"`
}

var (
	cfgMu   sync.Mutex
	cfg     Config
	dataDir string
)

func defaultConfig() Config {
	hw := scanHardware("")
	disk := 20
	return Config{
		TimeFormat:  "24h",
		ClaudeModel: "auto",
		CodexModel:  "auto",
		Provider:    "claude",
		APIVendor:   "openrouter",
		APIModel:    "anthropic/claude-sonnet-4.5",
		MoneyCap:    5,
		IdleMinutes: 0,
		ReservePct:  25,
		WorkDir:     defaultWorkDir(hw.Home),
		CPUPct:      50,
		RAMPct:      25,
		DiskGB:      disk,
		ShiftHours:  0,
		Nickname:    "NightOwl_" + randCode(4),
		StatsOptIn:  false,
		InstallID:   randCode(16),
		LinkCode:    "owl-" + strings.ToUpper(randCode(8)),
		LinkSecret:  randCode(32),
		RelayURL:    defaultRelay,
		RemoteMode:  "off",
	}
}

func loadConfig() {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	cfg = defaultConfig()
	b, err := os.ReadFile(filepath.Join(dataDir, "config.json"))
	if err == nil {
		_ = json.Unmarshal(b, &cfg)
	}
	// Opening/restarting the app must never spend AI usage without pressing Start.
	// Migrate the old idle gate even for existing installs that saved 30 minutes.
	cfg.IdleMinutes = 0
	cfg.ShiftActive = false
	cfg.TimeFormat = normalizeTimeFormat(cfg.TimeFormat)
	if !cfg.SetupDone && cfg.HandIn == "bot" {
		cfg.HandIn = "" // the old default was saved before anybody chose it
	}
	if a, err := filepath.Abs(cfg.WorkDir); err == nil && cfg.WorkDir != "" {
		cfg.WorkDir = a
	}
	// older installs had short, guessable link codes
	if len(cfg.LinkCode) < 12 || len(cfg.LinkSecret) < 32 {
		cfg.LinkCode, cfg.LinkSecret = "owl-"+strings.ToUpper(randCode(8)), randCode(32)
		_ = saveConfigLocked()
	}
}

func normalizeTimeFormat(value string) string {
	if value == "12h" {
		return "12h"
	}
	return "24h"
}

func saveConfigLocked() error {
	b, _ := json.MarshalIndent(cfg, "", "  ")
	tmp := filepath.Join(dataDir, "config.json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return renameRetry(tmp, filepath.Join(dataDir, "config.json"))
}

func withConfig(f func(c *Config)) {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	f(&cfg)
	_ = saveConfigLocked()
}

func getConfig() Config {
	cfgMu.Lock()
	defer cfgMu.Unlock()
	c := cfg
	c.Projects = append([]ProjectChoice(nil), cfg.Projects...)
	return c
}

const alphabet = "abcdefghjkmnpqrstuvwxyz23456789"

func randCode(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}
