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
}

func (c E2EE) Enabled() bool { return c.ServerName != "" }

func (c E2EE) Franking() (*franking.Keys, error) {
	if !c.Enabled() {
		return nil, nil
	}
	return franking.Parse(c.FrankingKey.Reveal(), strings.Split(c.FrankingOldKeys.Reveal(), ","))
}

func (c E2EE) validate() []string {
	var problems []string
	if c.Enabled() && !e2ee.ValidServerName(c.ServerName) {
		problems = append(problems, "E2EE_SERVER_NAME must be 1 to 63 lowercase letters, digits, dots or hyphens and never change once keys exist")
	}
	if c.FrankingKey == "" && c.FrankingOldKeys != "" {
		problems = append(problems, "E2EE_FRANKING_OLD_KEYS needs E2EE_FRANKING_KEY")
	}
	if _, err := franking.Parse(c.FrankingKey.Reveal(), strings.Split(c.FrankingOldKeys.Reveal(), ",")); err != nil {
		problems = append(problems, "E2EE_FRANKING_KEY / E2EE_FRANKING_OLD_KEYS: "+err.Error())
	}
	return problems
}
