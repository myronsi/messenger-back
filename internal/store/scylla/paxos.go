package scylla

import (
	"fmt"

	"github.com/gocql/gocql"
)

var paxosWarmUps = []string{
	`DELETE FROM messages WHERE chat_id = 0 AND bucket = 0 AND message_id = 0 IF EXISTS`,
	`DELETE FROM thread_messages WHERE chat_id = 0 AND lane_id = 0 AND bucket = 0 AND message_id = 0 IF EXISTS`,
	`DELETE FROM hidden_messages WHERE user_id = 0 AND chat_id = 0 AND message_id = 0 IF EXISTS`,
}

const paxosAttempts = 10

func CreatePaxosTables(sess *gocql.Session) error {
	for _, stmt := range paxosWarmUps {
		var err error
		for range paxosAttempts {
			if _, err = sess.Query(stmt).SerialConsistency(gocql.LocalSerial).MapScanCAS(map[string]any{}); err == nil {
				break
			}
		}
		if err != nil {
			return fmt.Errorf("create paxos table: %w", err)
		}
	}
	return nil
}
