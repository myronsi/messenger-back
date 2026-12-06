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
