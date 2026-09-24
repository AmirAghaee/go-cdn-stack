package natshandler

import (
	"context"
	"log"
	"time"
)

type Synchronizer interface {
	Sync(context.Context) error
}

type subscriber interface {
	Subscribe(subject string, handler func(message string)) error
}

type Handler struct {
	broker       subscriber
	synchronizer Synchronizer
}

func New(broker subscriber, synchronizer Synchronizer) *Handler {
	return &Handler{broker: broker, synchronizer: synchronizer}
}

func (h *Handler) Register(ctx context.Context) error {
	return h.broker.Subscribe("cdn.snapshot", func(_ string) {
		syncCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if err := h.synchronizer.Sync(syncCtx); err != nil {
			log.Printf("event-driven CDN synchronization failed: %v", err)
		}
	})
}
