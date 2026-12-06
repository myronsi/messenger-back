package config

import (
	"encoding/base64"
	"strings"
	"testing"
)

func TestE2EEOnboardingAndWarnings(t *testing.T) {
	env := validEnv()
	env["E2EE_ONBOARDING"] = "paused"
	if _, err := LoadFrom(env); err == nil || !strings.Contains(err.Error(), "E2EE_ONBOARDING must be open or stopped") {
		t.Fatalf("unknown value: %v", err)
	}

	env["E2EE_ONBOARDING"] = "stopped"
	cfg, err := LoadFrom(env)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.E2EE.OnboardingStopped() {
		t.Fatal("stopped is not read")
	}
	if w := cfg.E2EE.Warnings(); len(w) != 1 || !strings.Contains(w[0], "E2EE_ONBOARDING") {
		t.Fatalf("onboarding without a server name: %v", w)
	}

	env["E2EE_FRANKING_KEY"] = "k1:" + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("f", 32)))
	if cfg, err = LoadFrom(env); err != nil {
		t.Fatal(err)
	}
	if w := cfg.E2EE.Warnings(); len(w) != 2 || !strings.Contains(w[0], "E2EE_FRANKING_KEY") {
		t.Fatalf("franking key without a server name: %v", w)
	}

	env["E2EE_SERVER_NAME"] = "messenger"
	if cfg, err = LoadFrom(env); err != nil {
		t.Fatal(err)
	}
	if w := cfg.E2EE.Warnings(); len(w) != 0 {
		t.Fatalf("with a server name: %v", w)
	}

	delete(env, "E2EE_ONBOARDING")
	if cfg, err = LoadFrom(env); err != nil || cfg.E2EE.OnboardingStopped() {
		t.Fatalf("default is open: %v %v", cfg.E2EE.Onboarding, err)
	}
}

func TestE2EEFrankingKeyRequiredInProduction(t *testing.T) {
	env := validEnv()
	env["APP_ENV"] = "production"
	env["E2EE_SERVER_NAME"] = "messenger"
	_, err := LoadFrom(env)
	if err == nil || !strings.Contains(err.Error(), "E2EE_FRANKING_KEY is required in production") {
		t.Fatalf("production without a franking key: %v", err)
	}

	env["E2EE_FRANKING_KEY"] = "k1:" + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("f", 32)))
	if _, err = LoadFrom(env); err != nil && strings.Contains(err.Error(), "E2EE_FRANKING_KEY") {
		t.Fatalf("production with a franking key: %v", err)
	}

	delete(env, "E2EE_FRANKING_KEY")
	delete(env, "E2EE_SERVER_NAME")
	if _, err = LoadFrom(env); err != nil && strings.Contains(err.Error(), "E2EE_FRANKING_KEY") {
		t.Fatalf("production with E2EE off: %v", err)
	}

	for _, appEnv := range []string{"development", "test"} {
		env := validEnv()
		env["APP_ENV"] = appEnv
		env["E2EE_SERVER_NAME"] = "messenger"
		if _, err := LoadFrom(env); err != nil {
			t.Fatalf("%s without a franking key: %v", appEnv, err)
		}
	}
}
