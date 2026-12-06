package search

import (
	"context"
	"fmt"
)

type EncryptedChats interface {
	EncryptedChatIDs(ctx context.Context, afterID int64, limit int) ([]int64, error)
}

type Marker interface {
	IsSet(ctx context.Context) (bool, error)
	Set(ctx context.Context) error
}

const encryptedDropPage = 500

func (in *Indexer) DropEncryptedChats(ctx context.Context, chats EncryptedChats, marker Marker) (int, error) {
	done, err := marker.IsSet(ctx)
	if err != nil || done {
		return 0, err
	}
	dropped := 0
	after := int64(0)
	for {
		page, err := chats.EncryptedChatIDs(ctx, after, encryptedDropPage)
		if err != nil {
			return dropped, fmt.Errorf("encrypted chats: %w", err)
		}
		for _, chatID := range page {
			for _, target := range in.targets(ctx) {
				if err := in.dropChat(ctx, target, chatID); err != nil {
					return dropped, fmt.Errorf("drop chat %d: %w", chatID, err)
				}
			}
			dropped++
		}
		if len(page) < encryptedDropPage {
			break
		}
		after = page[len(page)-1]
	}
	return dropped, marker.Set(ctx)
}
