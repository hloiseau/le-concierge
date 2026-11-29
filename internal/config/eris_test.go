package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestErisMediaRequestDelegationConfig(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("PUBLIC_ORIGIN", "http://localhost:3000")
	t.Setenv("ADMIN_DISCORD_IDS", "33333")
	t.Setenv("ERIS_MEDIA_REQUEST_DELEGATION", "")
	c, err := Load()
	if err != nil || c.ErisMediaRequestDelegation != nil {
		t.Fatal("empty configuration must leave delegation disabled", err)
	}
	t.Setenv("ERIS_MEDIA_REQUEST_DELEGATION", "11111:22222")
	c, err = Load()
	want := MediaRequestDelegation{ActorDiscordID: "11111", OwnerDiscordID: "22222"}
	if err != nil || c.ErisMediaRequestDelegation == nil || *c.ErisMediaRequestDelegation != want {
		t.Fatal("wrong media request delegation", err)
	}
	if c.Admin("11111") || c.Admin("22222") || !c.Admin("33333") {
		t.Fatal("media request delegation changed the administrators")
	}
	for _, invalid := range []string{"alice:bob", "11111", ":22222", "11111:", "*:22222", "11111:*", "11111:11111", "11111:22222,33333:44444"} {
		t.Setenv("ERIS_MEDIA_REQUEST_DELEGATION", invalid)
		if _, err := Load(); err == nil {
			t.Errorf("invalid media request delegation accepted: %q", invalid)
		}
	}
}

func TestErisConfigurationRequiresExplicitEndpointAndKey(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("PUBLIC_ORIGIN", "http://localhost:3000")
	t.Setenv("ERIS_API_URL", "")
	t.Setenv("ERIS_API_KEY", "")
	t.Setenv("ERIS_API_KEY_FILE", "")
	if c, err := Load(); err != nil || c.ErisAPIURL != "" || c.DiscordBotName != "Eris" {
		t.Fatal("optional chat changed default startup", err)
	}
	t.Setenv("ERIS_API_URL", "http://eris-runtime:8090/v1")
	if _, err := Load(); err == nil {
		t.Fatal("chat accepted without shared key")
	}
	file := filepath.Join(t.TempDir(), "key")
	_ = os.WriteFile(file, []byte(strings.Repeat("s", 32)), 0600)
	t.Setenv("ERIS_API_KEY_FILE", file)
	if c, err := Load(); err != nil || len(c.ErisAPIKey) != 32 {
		t.Fatal("file secret failed", err)
	}
	t.Setenv("ERIS_API_URL", "https://secret@model.example/v1")
	if _, err := Load(); err == nil {
		t.Fatal("URL credentials accepted")
	}
	t.Setenv("ERIS_API_URL", "")
	t.Setenv("DISCORD_BOT_NAME", "disabled")
	if c, err := Load(); err != nil || c.DiscordBotName != "" {
		t.Fatal("identity opt-out failed", err)
	}
}

func TestErisV2RequiresResponsesAndKeepsActivationExplicit(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("PUBLIC_ORIGIN", "http://localhost:3000")
	t.Setenv("ERIS_PROFILE", "v2")
	t.Setenv("ERIS_PROTOCOL", "responses")
	t.Setenv("ERIS_API_URL", "https://api.openai.com/v1")
	t.Setenv("ERIS_API_KEY", strings.Repeat("s", 32))
	t.Setenv("ERIS_API_KEY_FILE", "")
	t.Setenv("ERIS_MODEL", "")
	t.Setenv("ERIS_MEMORY_PATH", "data/character.db")
	if c, err := Load(); err != nil || c.ErisModel != "gpt-6-luna" || c.ErisProfile != "v2" {
		t.Fatal(c.ErisModel, err)
	}
	t.Setenv("ERIS_PROTOCOL", "chat-completions")
	if _, err := Load(); err == nil {
		t.Fatal("oversized v2 prompt allowed on legacy protocol")
	}
	t.Setenv("ERIS_PROTOCOL", "responses")
	t.Setenv("ERIS_API_URL", "http://remote.example/v1")
	if _, err := Load(); err == nil {
		t.Fatal("cloud token allowed over clear HTTP")
	}
}

func TestErisWebEndpointIsExplicitOperatorConfiguration(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("PUBLIC_ORIGIN", "http://localhost:3000")
	for _, raw := range []string{"", "http://searxng:8080", "https://search.example/private"} {
		t.Setenv("ERIS_WEB_URL", raw)
		if c, err := Load(); err != nil || c.ErisWebURL != raw {
			t.Fatal("valid optional web configuration rejected", err)
		}
	}
	for _, raw := range []string{"https://user:secret@search.example", "https://search.example?token=secret", "file:///private", "https://search.example/#fragment"} {
		t.Setenv("ERIS_WEB_URL", raw)
		if _, err := Load(); err == nil || strings.Contains(err.Error(), "secret@") {
			t.Fatal("invalid web configuration accepted or credential disclosed")
		}
	}
}

func TestDollyConfigurationRequiresTokenFileAndPinnedEndpoint(t *testing.T) {
	t.Setenv("APP_ENV", "development")
	t.Setenv("PUBLIC_ORIGIN", "http://localhost:3000")
	t.Setenv("ERIS_PROFILE", "v2")
	t.Setenv("ERIS_PROTOCOL", "chat-completions")
	t.Setenv("ERIS_MODEL", "dolly2-security")
	t.Setenv("ERIS_API_URL", "https://zro.moonmath.ai/v1")
	t.Setenv("ERIS_API_KEY", strings.Repeat("a", 32))
	t.Setenv("ERIS_API_KEY_FILE", "")
	if _, err := Load(); err == nil {
		t.Fatal("Dolly accepted a credential from the environment")
	}
	file := filepath.Join(t.TempDir(), "eris.key")
	if err := os.WriteFile(file, []byte("sk-"+strings.Repeat("a", 22)), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ERIS_API_KEY", "")
	t.Setenv("ERIS_API_KEY_FILE", file)
	if _, err := Load(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("sk-proj-"+strings.Repeat("b", 50)), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(); err == nil {
		t.Fatal("Dolly accepted an OpenAI project key")
	}
	t.Setenv("ERIS_API_URL", "https://other.example/v1")
	if _, err := Load(); err == nil {
		t.Fatal("Dolly accepted a different endpoint")
	}
	t.Setenv("ERIS_API_URL", "https://zro.moonmath.ai/v1")
	t.Setenv("ERIS_PROTOCOL", "responses")
	if _, err := Load(); err == nil {
		t.Fatal("Dolly accepted Responses")
	}
}
