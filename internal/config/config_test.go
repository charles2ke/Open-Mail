package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadEnvironment(t *testing.T) {
	t.Setenv("TITOMAIL_RELAY_PORT", "2525")
	t.Setenv("TITOMAIL_QUEUE_MAX_AGE", "48h")
	t.Setenv("TITOMAIL_TRUST_PROXY", "true")
	t.Setenv("TITOMAIL_LOG_LEVEL", "debug")
	cfg, err := Load([]string{"-log-level", "warn"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.RelayPort != 2525 || cfg.QueueMaxAge != 48*time.Hour || !cfg.TrustProxy {
		t.Errorf("environment not applied: relay port %d, queue max age %v, trust proxy %v",
			cfg.RelayPort, cfg.QueueMaxAge, cfg.TrustProxy)
	}
	if cfg.LogLevel != "warn" {
		t.Errorf("log level %q: the flag should take precedence over the environment", cfg.LogLevel)
	}
}

func TestLoadInvalidEnvironment(t *testing.T) {
	invalid := map[string]string{
		"TITOMAIL_ACME":              "yes",
		"TITOMAIL_RELAY_PORT":        "587/tcp",
		"TITOMAIL_MAX_MESSAGE_BYTES": "50MB",
		"TITOMAIL_QUEUE_MAX_AGE":     "5d",
	}
	for env, v := range invalid {
		t.Setenv(env, v)
	}
	_, err := Load(nil)
	if err == nil {
		t.Fatal("Load accepted invalid environment variables")
	}
	for env := range invalid {
		if !strings.Contains(err.Error(), env) {
			t.Errorf("the error does not mention %s: %v", env, err)
		}
	}
}

func TestLoadSecretFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	t.Setenv("TITOMAIL_ADMIN_PASSWORD_FILE", write("admin", "admin secret\n"))
	t.Setenv("TITOMAIL_SPAM_AI_API_KEY_FILE", write("spam-ai", "classifier secret\n"))
	t.Setenv("TITOMAIL_SPAM_AI_ENDPOINT", "https://ai.example.test/v1/chat/completions")
	t.Setenv("TITOMAIL_SPAM_AI_MODEL", "mail-filter")
	cfg, err := Load([]string{"-relay-password-file", write("relay", "relay secret\r\n")})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.AdminPassword != "admin secret" || cfg.RelayPassword != "relay secret" || cfg.SpamAIAPIKey != "classifier secret" {
		t.Errorf("loaded passwords %q, %q and %q, want file contents without the final newline",
			cfg.AdminPassword, cfg.RelayPassword, cfg.SpamAIAPIKey)
	}
	if err := cfg.Validate(); err != nil {
		t.Errorf("validating again: %v", err)
	}

	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-admin-password", "inline"}, "mutually exclusive"},
		{[]string{"-relay-password-file", filepath.Join(dir, "missing")}, "relay-password-file"},
		{[]string{"-relay-password-file", write("empty", "\n")}, "is empty"},
	} {
		if _, err := Load(tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Load(%q) = %v, want an error containing %q", tc.args, err, tc.want)
		}
	}
}

func TestLoadSpamAIConfiguration(t *testing.T) {
	cfg, err := Load([]string{"-spam-ai-endpoint", "https://ai.example.test/v1/chat/completions", "-spam-ai-model", "mail-filter"})
	if err != nil || cfg.SpamAIEndpoint == "" || cfg.SpamAIModel != "mail-filter" {
		t.Fatalf("valid AI spam configuration: %+v, %v", cfg, err)
	}
	if _, err := Load([]string{"-spam-ai-endpoint", "http://ai.example.test/v1/chat/completions", "-spam-ai-model", "mail-filter"}); err == nil {
		t.Fatal("accepted a non-loopback HTTP AI endpoint")
	}
	if _, err := Load([]string{"-spam-ai-endpoint", "http://127.0.0.1:11434/v1/chat/completions", "-spam-ai-model", "mail-filter"}); err != nil {
		t.Fatalf("rejected loopback HTTP endpoint: %v", err)
	}
	if _, err := Load([]string{"-spam-ai-endpoint", "http://[::1]:11434/v1/chat/completions", "-spam-ai-model", "mail-filter"}); err != nil {
		t.Fatalf("rejected IPv6 loopback HTTP endpoint: %v", err)
	}
	if _, err := Load([]string{"-spam-ai-endpoint", "https://user@ai.example.test/v1/chat/completions", "-spam-ai-model", "mail-filter"}); err == nil {
		t.Fatal("accepted credentials in the AI endpoint URL")
	}
	if _, err := Load([]string{"-spam-ai-endpoint", "https://ai.example.test/v1/chat/completions"}); err == nil {
		t.Fatal("accepted an AI endpoint without a model")
	}
	if _, err := Load([]string{"-spam-ai-model", "mail-filter"}); err == nil {
		t.Fatal("accepted a model without an AI endpoint")
	}
	keyFile := filepath.Join(t.TempDir(), "spam-ai-key")
	if err := os.WriteFile(keyFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load([]string{"-spam-ai-endpoint", "https://ai.example.test", "-spam-ai-model", "m",
		"-spam-ai-api-key", "key", "-spam-ai-api-key-file", keyFile}); err == nil {
		t.Fatal("accepted both AI API key options")
	}
	if _, err := Load([]string{"-spam-ai-endpoint", "https://ai.example.test", "-spam-ai-model", "m",
		"-spam-ai-api-key-file", filepath.Join(t.TempDir(), "missing")}); err == nil {
		t.Fatal("accepted a missing AI API key file")
	}
}

func TestValidateSessionAndLogOptions(t *testing.T) {
	cfg, err := Load([]string{"-log-format", "json", "-session-lifetime", "12h", "-session-idle-timeout", "30m", "-audit-retention", "0"})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.LogFormat != "json" || cfg.SessionLifetime != 12*time.Hour || cfg.SessionIdleTimeout != 30*time.Minute || cfg.AuditRetention != 0 {
		t.Errorf("options not applied: %+v", cfg)
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-log-format", "xml"}, "log-format"},
		{[]string{"-session-lifetime", "1m"}, "session-lifetime"},
		{[]string{"-session-lifetime", "24h", "-session-idle-timeout", "48h"}, "session-idle-timeout"},
		{[]string{"-audit-retention", "-1h"}, "audit-retention"},
	} {
		if _, err := Load(tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("Load(%q) = %v, want an error containing %q", tc.args, err, tc.want)
		}
	}
}
