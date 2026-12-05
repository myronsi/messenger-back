package config

import (
	"strings"
	"testing"
)

func TestE2EEServerName(t *testing.T) {
	env := map[string]string{
		"JWT_SECRET": strings.Repeat("j", 32), "RECOVERY_PEPPER": strings.Repeat("p", 32),
		"ENCRYPTION_KEY": testKey, "DATABASE_URL": "postgres://u:p@localhost/db",
		"REDIS_URL": "redis://localhost:6379", "SCYLLA_HOSTS": "localhost", "ELASTICSEARCH_URL": "http://localhost:9200",
	}
	cfg, err := LoadFrom(env)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.E2EE.ServerName != "" || cfg.E2EE.Enabled() {
		t.Fatalf("without E2EE_SERVER_NAME the key server must be off, got %q", cfg.E2EE.ServerName)
	}
	for _, name := range []string{"messenger", "messenger-staging", "messenger-dev"} {
		env["E2EE_SERVER_NAME"] = name
		if cfg, err = LoadFrom(env); err != nil || cfg.E2EE.ServerName != name || !cfg.E2EE.Enabled() {
			t.Fatalf("%s: %+v %v", name, cfg.E2EE, err)
		}
	}
	for _, name := range []string{"Messenger", "messenger.example.com:8448", "-x", strings.Repeat("a", 64)} {
		env["E2EE_SERVER_NAME"] = name
		if _, err = LoadFrom(env); err == nil || !strings.Contains(err.Error(), "E2EE_SERVER_NAME") {
			t.Fatalf("%q accepted: %v", name, err)
		}
	}
}
