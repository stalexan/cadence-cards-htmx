package config

import (
	"strings"
	"testing"
	"time"
)

// clearClaudeEnv blanks the AI keys so ambient developer environment
// variables can't leak into assertions (Load treats "" as unset).
func clearClaudeEnv(t *testing.T) {
	t.Helper()
	for _, k := range []string{
		"CLAUDE_API_KEY", "CLAUDE_MODEL", "CLAUDE_EFFORT", "CLAUDE_QUESTION_MODEL", "CLAUDE_QUESTION_EFFORT", "CLAUDE_MAX_TOKENS",
		"AI_PROVIDER", "AI_BASE_URL", "AI_API_KEY", "AI_MODEL", "AI_QUESTION_MODEL", "AI_MAX_TOKENS",
		"AI_ASSISTANT_NAME", "AI_PREGEN_INTERVAL",
	} {
		t.Setenv(k, "")
	}
}

func TestLoadClaudeDefaults(t *testing.T) {
	clearClaudeEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AIProvider != ProviderAnthropic || cfg.AIModel != "claude-opus-5" || cfg.ClaudeEffort != "high" {
		t.Errorf("defaults = provider %q model %q effort %q", cfg.AIProvider, cfg.AIModel, cfg.ClaudeEffort)
	}
	if cfg.AIAssistantName != "Claude" || cfg.AIBaseURL != "" || cfg.AIMaxTokens != 16000 || cfg.AIPregenInterval != time.Second {
		t.Errorf("defaults = assistant %q base %q maxTokens %d pregen %v",
			cfg.AIAssistantName, cfg.AIBaseURL, cfg.AIMaxTokens, cfg.AIPregenInterval)
	}
	if cfg.AIQuestionModel != "" || cfg.ClaudeQuestionEffort != "" {
		t.Errorf("question routing should default to empty (= main model/effort), got %q/%q",
			cfg.AIQuestionModel, cfg.ClaudeQuestionEffort)
	}
}

func TestLoadClaudeQuestionRouting(t *testing.T) {
	clearClaudeEnv(t)
	t.Setenv("CLAUDE_EFFORT", "xhigh")
	t.Setenv("CLAUDE_QUESTION_MODEL", "claude-haiku-4-5")
	t.Setenv("CLAUDE_QUESTION_EFFORT", "low")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.ClaudeEffort != "xhigh" || cfg.AIQuestionModel != "claude-haiku-4-5" || cfg.ClaudeQuestionEffort != "low" {
		t.Errorf("routing = %q/%q/%q", cfg.ClaudeEffort, cfg.AIQuestionModel, cfg.ClaudeQuestionEffort)
	}
}

func TestLoadRejectsInvalidEffort(t *testing.T) {
	for _, key := range []string{"CLAUDE_EFFORT", "CLAUDE_QUESTION_EFFORT"} {
		t.Run(key, func(t *testing.T) {
			clearClaudeEnv(t)
			t.Setenv(key, "extreme")
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("err = %v, want mention of %s", err, key)
			}
		})
	}
}

// Env files written before AI_* existed must keep working, and the new names
// win when both are set.
func TestLoadClaudeAliases(t *testing.T) {
	clearClaudeEnv(t)
	t.Setenv("CLAUDE_API_KEY", "sk-old")
	t.Setenv("CLAUDE_MODEL", "claude-old")
	t.Setenv("CLAUDE_QUESTION_MODEL", "claude-q-old")
	t.Setenv("CLAUDE_MAX_TOKENS", "900")
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AIAPIKey != "sk-old" || cfg.AIModel != "claude-old" || cfg.AIQuestionModel != "claude-q-old" || cfg.AIMaxTokens != 900 {
		t.Errorf("aliases not read: %+v", cfg)
	}

	t.Setenv("AI_API_KEY", "sk-new")
	t.Setenv("AI_MODEL", "claude-new")
	t.Setenv("AI_QUESTION_MODEL", "claude-q-new")
	t.Setenv("AI_MAX_TOKENS", "1000")
	cfg, err = Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AIAPIKey != "sk-new" || cfg.AIModel != "claude-new" || cfg.AIQuestionModel != "claude-q-new" || cfg.AIMaxTokens != 1000 {
		t.Errorf("AI_* should win over CLAUDE_*: %+v", cfg)
	}

	// A parse error names the variable that was actually set.
	t.Setenv("AI_MAX_TOKENS", "")
	t.Setenv("CLAUDE_MAX_TOKENS", "lots")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), "CLAUDE_MAX_TOKENS") {
		t.Errorf("err = %v, want mention of CLAUDE_MAX_TOKENS", err)
	}
}

func TestLoadProviderPresets(t *testing.T) {
	cases := []struct {
		provider, baseURL, model, assistant string
	}{
		{"mistral", "https://api.mistral.ai/v1", "mistral-medium-latest", "Mistral"},
		{"openai", "https://api.openai.com/v1", "gpt-5", "ChatGPT"},
	}
	for _, c := range cases {
		t.Run(c.provider, func(t *testing.T) {
			clearClaudeEnv(t)
			t.Setenv("AI_PROVIDER", c.provider)
			cfg, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if cfg.AIBaseURL != c.baseURL || cfg.AIModel != c.model || cfg.AIAssistantName != c.assistant {
				t.Errorf("preset = %q %q %q", cfg.AIBaseURL, cfg.AIModel, cfg.AIAssistantName)
			}
		})
	}

	t.Run("overrides", func(t *testing.T) {
		clearClaudeEnv(t)
		t.Setenv("AI_PROVIDER", "openai-compatible")
		t.Setenv("AI_BASE_URL", "http://localhost:11434/v1")
		t.Setenv("AI_MODEL", "qwen3")
		t.Setenv("AI_ASSISTANT_NAME", "Qwen")
		t.Setenv("AI_PREGEN_INTERVAL", "250ms")
		cfg, err := Load()
		if err != nil {
			t.Fatal(err)
		}
		if cfg.AIBaseURL != "http://localhost:11434/v1" || cfg.AIModel != "qwen3" ||
			cfg.AIAssistantName != "Qwen" || cfg.AIPregenInterval != 250*time.Millisecond {
			t.Errorf("overrides = %+v", cfg)
		}
	})
}

func TestLoadRejectsBadProviderConfig(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"unknown provider", map[string]string{"AI_PROVIDER": "gemini"}, "AI_PROVIDER"},
		{"generic without base URL", map[string]string{"AI_PROVIDER": "openai-compatible", "AI_MODEL": "m"}, "AI_BASE_URL"},
		{"generic without model", map[string]string{"AI_PROVIDER": "openai-compatible", "AI_BASE_URL": "http://h/v1"}, "AI_MODEL"},
		{"base URL scheme", map[string]string{"AI_PROVIDER": "mistral", "AI_BASE_URL": "api.mistral.ai/v1"}, "AI_BASE_URL"},
		{"base URL with anthropic", map[string]string{"AI_BASE_URL": "https://example.com"}, "AI_BASE_URL"},
		{"pregen interval", map[string]string{"AI_PREGEN_INTERVAL": "1"}, "AI_PREGEN_INTERVAL"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clearClaudeEnv(t)
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want mention of %s", err, c.want)
			}
		})
	}
}
