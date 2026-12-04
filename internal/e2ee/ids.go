package e2ee

import (
	"regexp"
	"strconv"
	"strings"

	"github.com/google/uuid"
)

var serverNamePattern = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]{0,62}$`)

func ValidServerName(name string) bool {
	return serverNamePattern.MatchString(name)
}

func (s *Service) mxid(userID int64) string {
	return "@" + strconv.FormatInt(userID, 10) + ":" + s.cfg.ServerName
}

func (s *Service) userID(mxid string) (int64, bool) {
	local, server, ok := strings.Cut(strings.TrimPrefix(mxid, "@"), ":")
	if !ok || !strings.HasPrefix(mxid, "@") || server != s.cfg.ServerName || local == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(local, 10, 64)
	if err != nil || id <= 0 || strconv.FormatInt(id, 10) != local {
		return 0, false
	}
	return id, true
}

func deviceID(session uuid.UUID) string {
	return session.String()
}

func parseDeviceID(id string) (uuid.UUID, bool) {
	u, err := uuid.Parse(id)
	if err != nil || u.String() != id {
		return uuid.Nil, false
	}
	return u, true
}
