package main

import (
	"context"
	"errors"
	"time"

	"github.com/kitsunium/sdk/pkg/v1/data/queue"
)

func exercise(ctx context.Context) error {
	broker, err := queue.NewMemory(queue.MemoryConfig{Policy: queue.Policy{VisibilityTimeout: 30 * time.Second, MaxDeliveries: 3}})
	if err != nil {
		return err
	}
	sent, err := broker.Publish(ctx, []byte("job"))
	if err != nil {
		return err
	}
	batch, err := broker.Receive(ctx, 1)
	if err != nil {
		return err
	}
	if len(batch) != 1 || batch[0].Deliveries != 1 || batch[0].Message.ID != sent.ID || string(batch[0].Message.Payload) != "job" {
		return errors.New("delivery mismatch")
	}
	if err = broker.Ack(ctx, batch[0].Lease.Receipt); err != nil {
		return err
	}
	batch, err = broker.Receive(ctx, 1)
	if err != nil {
		return err
	}
	if len(batch) != 0 {
		return errors.New("acknowledged job redelivered")
	}
	return nil
}
