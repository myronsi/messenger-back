package config

import (
	"strings"

	"github.com/myronsi/messenger-back/internal/e2ee"
	"github.com/myronsi/messenger-back/internal/franking"
)

type E2EE struct {
	ServerName      string `env:"E2EE_SERVER_NAME"`
	FrankingKey     Secret `env:"E2EE_FRANKING_KEY"`
	FrankingOldKeys Secret `env:"E2EE_FRANKING_OLD_KEYS"`
	Onboarding      string `env:"E2EE_ONBOARDING"`
}

const (
	OnboardingOpen    = "open"
	OnboardingStopped = "stopped"
)

func (c E2EE) Enabled() bool { return c.ServerName != "" }

func (c E2EE) OnboardingStopped() bool { return c.Onboarding == OnboardingStopped }

func (c E2EE) Warnings() []string {
	if c.Enabled() {
		return nil
	}
	var warnings []string
	if c.FrankingKey != "" {
		warnings = append(warnings, "E2EE_FRANKING_KEY is set but E2EE_SERVER_NAME is empty: end-to-end encryption stays off and the key is not used")
	}
	if c.Onboarding != "" {
		warnings = append(warnings, "E2EE_ONBOARDING is set but E2EE_SERVER_NAME is empty: end-to-end encryption stays off and the setting is not used")
	}
	return warnings
}

func (c E2EE) Franking() (*franking.Keys, error) {
	if !c.Enabled() {
		return nil, nil
	}
	return franking.Parse(c.FrankingKey.Reveal(), strings.Split(c.FrankingOldKeys.Reveal(), ","))
}

func (c E2EE) validate(production bool) []string {
	var problems []string
	if production && c.Enabled() && c.FrankingKey == "" {
		problems = append(problems, "E2EE_FRANKING_KEY is required in production when E2EE_SERVER_NAME is set: without it reports of encrypted messages carry no verified text")
	}
	if c.Enabled() && !e2ee.ValidServerName(c.ServerName) {
		problems = append(problems, "E2EE_SERVER_NAME must be 1 to 63 lowercase letters, digits, dots or hyphens and never change once keys exist")
	}
	if c.Onboarding != "" && c.Onboarding != OnboardingOpen && c.Onboarding != OnboardingStopped {
		problems = append(problems, "E2EE_ONBOARDING must be open or stopped")
	}
	if c.FrankingKey == "" && c.FrankingOldKeys != "" {
		problems = append(problems, "E2EE_FRANKING_OLD_KEYS needs E2EE_FRANKING_KEY")
	}
	if _, err := franking.Parse(c.FrankingKey.Reveal(), strings.Split(c.FrankingOldKeys.Reveal(), ",")); err != nil {
		problems = append(problems, "E2EE_FRANKING_KEY / E2EE_FRANKING_OLD_KEYS: "+err.Error())
	}
	return problems
}
