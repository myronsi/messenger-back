package config

import "github.com/myronsi/messenger-back/internal/e2ee"

type E2EE struct {
	ServerName string `env:"E2EE_SERVER_NAME"`
}

func (c E2EE) Enabled() bool { return c.ServerName != "" }

func (c E2EE) validate() []string {
	if c.Enabled() && !e2ee.ValidServerName(c.ServerName) {
		return []string{"E2EE_SERVER_NAME must be 1 to 63 lowercase letters, digits, dots or hyphens and never change once keys exist"}
	}
	return nil
}
