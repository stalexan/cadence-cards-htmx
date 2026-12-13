// Package config loads application configuration from environment variables.
package config

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"time"
)

// dotEnvPath is read at startup when present. It is absent from the container
// image (.containerignore), so this is effectively local-development only.
const dotEnvPath = ".env"

// Config holds all runtime configuration.
type Config struct {
	Port   int    // PORT, default 3000
	DBPath string // DB_PATH, default /data/cadence.db

	// AI provider. The AI_* names are canonical; the CLAUDE_* names they
	// replaced are still read as fallbacks, so older env files keep working.
	AIProvider      string // AI_PROVIDER: anthropic (default) | mistral | openai | openai-compatible
	AIBaseURL       string // AI_BASE_URL: preset per provider; required for openai-compatible
	AIAPIKey        string // AI_API_KEY, else CLAUDE_API_KEY
	AIModel         string // AI_MODEL, else CLAUDE_MODEL; default per provider
	AIMaxTokens     int    // AI_MAX_TOKENS, else CLAUDE_MAX_TOKENS; fallback 16000 (caps thinking + reply)
	AIAssistantName string // AI_ASSISTANT_NAME: what the UI calls the assistant; default per provider

	// Reasoning effort is an Anthropic API parameter: other providers ignore it.
	ClaudeEffort string // CLAUDE_EFFORT, default high (low|medium|high|xhigh|max)

	// Question generation is a small extraction task; these route it to a
	// cheaper model / lower effort than the tutoring chat. Empty means "same
	// as AI_MODEL / CLAUDE_EFFORT".
	AIQuestionModel      string // AI_QUESTION_MODEL, else CLAUDE_QUESTION_MODEL
	ClaudeQuestionEffort string // CLAUDE_QUESTION_EFFORT

	// AIPregenInterval paces the nightly pre-generation on providers without
	// a native batch API, where it runs as one live request after another.
	AIPregenInterval time.Duration // AI_PREGEN_INTERVAL, default 1s

	// Nightly question pre-generation (Message Batches on Anthropic, paced
	// live requests elsewhere). Runs at the first
	// hourly tick at or after QUESTION_PREGEN_HOUR local time — local because
	// SM-2 due dates already make TZ load-bearing.
	DisableQuestionPregen bool // DISABLE_QUESTION_PREGEN
	QuestionPregenHour    int  // QUESTION_PREGEN_HOUR, default 3 (0-23)

	EnablePublicRegistration bool // ENABLE_PUBLIC_REGISTRATION
	DisableRateLimiting      bool // DISABLE_RATE_LIMITING
	CookieSecure             bool // COOKIE_SECURE, default true (TLS terminates at tailscale serve)
}

// Load reads configuration from the environment, first exporting any variables
// found in .env that are not already set (see loadDotEnv).
func Load() (Config, error) {
	set, skipped, err := loadDotEnv(dotEnvPath)
	if err != nil {
		return Config{}, err
	}
	if set+skipped > 0 {
		// Counts only — this file holds the API key.
		slog.Info("loaded .env", "path", dotEnvPath, "set", set, "skippedAlreadySet", skipped)
	}

	cfg := Config{
		Port:               3000,
		DBPath:             "/data/cadence.db",
		AIProvider:         ProviderAnthropic,
		AIAPIKey:           env("AI_API_KEY", "CLAUDE_API_KEY"),
		AIMaxTokens:        16000,
		ClaudeEffort:       "high",
		AIQuestionModel:    env("AI_QUESTION_MODEL", "CLAUDE_QUESTION_MODEL"),
		AIPregenInterval:   time.Second,
		QuestionPregenHour: 3,
		CookieSecure:       true,
	}

	// Booleans parse strictly (true/false/1/0/t/f, per strconv.ParseBool):
	// a typo like COOKIE_SECURE="True " must fail loudly, not silently flip
	// a security setting to its zero value.
	for _, b := range []struct {
		name string
		dst  *bool
	}{
		{"ENABLE_PUBLIC_REGISTRATION", &cfg.EnablePublicRegistration},
		{"DISABLE_RATE_LIMITING", &cfg.DisableRateLimiting},
		{"DISABLE_QUESTION_PREGEN", &cfg.DisableQuestionPregen},
		{"COOKIE_SECURE", &cfg.CookieSecure},
	} {
		v := os.Getenv(b.name)
		if v == "" {
			continue
		}
		val, err := strconv.ParseBool(v)
		if err != nil {
			return cfg, fmt.Errorf("invalid %s %q (want true or false)", b.name, v)
		}
		*b.dst = val
	}

	if v := os.Getenv("PORT"); v != "" {
		p, err := strconv.Atoi(v)
		if err != nil || p < 1 || p > 65535 {
			return cfg, fmt.Errorf("invalid PORT %q", v)
		}
		cfg.Port = p
	}
	if v := os.Getenv("DB_PATH"); v != "" {
		cfg.DBPath = v
	}
	if err := loadProvider(&cfg); err != nil {
		return cfg, err
	}
	// Effort strings validate strictly, same rationale as the booleans: a typo
	// must fail loudly, not silently fall back to a default effort.
	for _, e := range []struct {
		name string
		dst  *string
	}{
		{"CLAUDE_EFFORT", &cfg.ClaudeEffort},
		{"CLAUDE_QUESTION_EFFORT", &cfg.ClaudeQuestionEffort},
	} {
		v := os.Getenv(e.name)
		if v == "" {
			continue
		}
		if !validEffort(v) {
			return cfg, fmt.Errorf("invalid %s %q (want low, medium, high, xhigh, or max)", e.name, v)
		}
		*e.dst = v
	}
	if cfg.AIProvider != ProviderAnthropic && (os.Getenv("CLAUDE_EFFORT") != "" || os.Getenv("CLAUDE_QUESTION_EFFORT") != "") {
		slog.Warn("CLAUDE_EFFORT and CLAUDE_QUESTION_EFFORT apply only to AI_PROVIDER=anthropic; ignoring them",
			"provider", cfg.AIProvider)
	}
	if name, v := envName("AI_MAX_TOKENS", "CLAUDE_MAX_TOKENS"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return cfg, fmt.Errorf("invalid %s %q", name, v)
		}
		cfg.AIMaxTokens = n
	}
	if v := os.Getenv("AI_PREGEN_INTERVAL"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d < 0 {
			return cfg, fmt.Errorf("invalid AI_PREGEN_INTERVAL %q (want a duration such as 1s or 500ms)", v)
		}
		cfg.AIPregenInterval = d
	}
	if v := os.Getenv("QUESTION_PREGEN_HOUR"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 || n > 23 {
			return cfg, fmt.Errorf("invalid QUESTION_PREGEN_HOUR %q (want 0-23)", v)
		}
		cfg.QuestionPregenHour = n
	}
	return cfg, nil
}

// validEffort reports whether s is one of the Claude API effort levels.
func validEffort(s string) bool {
	switch s {
	case "low", "medium", "high", "xhigh", "max":
		return true
	}
	return false
}

// Provider names accepted by AI_PROVIDER.
const (
	ProviderAnthropic        = "anthropic"
	ProviderMistral          = "mistral"
	ProviderOpenAI           = "openai"
	ProviderOpenAICompatible = "openai-compatible"
)

// providerPreset is what choosing a provider fills in when the matching
// AI_* variable is unset.
type providerPreset struct {
	baseURL   string
	model     string
	assistant string
}

var providerPresets = map[string]providerPreset{
	ProviderAnthropic: {model: "claude-opus-5", assistant: "Claude"},
	ProviderMistral:   {baseURL: "https://api.mistral.ai/v1", model: "mistral-medium-latest", assistant: "Mistral"},
	ProviderOpenAI:    {baseURL: "https://api.openai.com/v1", model: "gpt-5", assistant: "ChatGPT"},
	// No defaults to offer: the server and its models are the operator's.
	ProviderOpenAICompatible: {assistant: "the assistant"},
}

// loadProvider resolves AI_PROVIDER and the settings whose defaults depend
// on it, failing loudly on anything that would otherwise surface only as an
// error bubble at the first AI request.
func loadProvider(cfg *Config) error {
	if v := os.Getenv("AI_PROVIDER"); v != "" {
		if _, ok := providerPresets[v]; !ok {
			return fmt.Errorf("invalid AI_PROVIDER %q (want anthropic, mistral, openai, or openai-compatible)", v)
		}
		cfg.AIProvider = v
	}
	preset := providerPresets[cfg.AIProvider]

	cfg.AIModel = env("AI_MODEL", "CLAUDE_MODEL")
	if cfg.AIModel == "" {
		cfg.AIModel = preset.model
	}
	cfg.AIAssistantName = os.Getenv("AI_ASSISTANT_NAME")
	if cfg.AIAssistantName == "" {
		cfg.AIAssistantName = preset.assistant
	}

	cfg.AIBaseURL = os.Getenv("AI_BASE_URL")
	if cfg.AIProvider == ProviderAnthropic {
		if cfg.AIBaseURL != "" {
			return fmt.Errorf("AI_BASE_URL is not used with AI_PROVIDER=anthropic")
		}
		return nil
	}
	if cfg.AIBaseURL == "" {
		cfg.AIBaseURL = preset.baseURL
	}
	if cfg.AIBaseURL == "" {
		return fmt.Errorf("AI_PROVIDER=%s needs AI_BASE_URL (e.g. http://localhost:11434/v1)", cfg.AIProvider)
	}
	if u, err := url.Parse(cfg.AIBaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid AI_BASE_URL %q (want an http:// or https:// URL)", cfg.AIBaseURL)
	}
	if cfg.AIModel == "" {
		return fmt.Errorf("AI_PROVIDER=%s needs AI_MODEL", cfg.AIProvider)
	}
	return nil
}

// env returns the first non-empty variable among names: the canonical AI_*
// name first, then the CLAUDE_* alias it replaced.
func env(names ...string) string {
	_, v := envName(names...)
	return v
}

// envName is env that also reports which variable supplied the value, so
// parse errors name the variable the operator actually set.
func envName(names ...string) (string, string) {
	for _, n := range names {
		if v := os.Getenv(n); v != "" {
			return n, v
		}
	}
	return names[0], ""
}
