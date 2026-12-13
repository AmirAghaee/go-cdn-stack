package application

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/AmirAghaee/go-cdn-stack/edge/internal/cachepurge/domain"
)

type Panel interface {
	Outstanding(context.Context) ([]domain.Operation, error)
	Acknowledge(ctx context.Context, id, state string) error
}

type Receipts interface {
	PurgeReceipt() (domain.Operation, bool, error)
	ClearPurgeReceipt() error
}

type Apply func(context.Context, domain.Operation) error

type Worker struct {
	panel    Panel
	receipts Receipts
	apply    Apply
	wake     chan struct{}
}

func New(panel Panel, receipts Receipts, apply Apply) *Worker {
	return &Worker{panel: panel, receipts: receipts, apply: apply, wake: make(chan struct{}, 1)}
}

func (w *Worker) Notice(payload string) {
	if payload == "{}" {
		w.requestReconciliation()
	}
}

func (w *Worker) requestReconciliation() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

func (w *Worker) Run(ctx context.Context, interval time.Duration, connections <-chan struct{}, onError func(error)) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	backoff := time.Second
	for ctx.Err() == nil {
		if err := w.reconcile(ctx); err != nil {
			if ctx.Err() != nil {
				return
			}
			onError(err)
			delay := time.NewTimer(backoff + rand.N(backoff/2))
			select {
			case <-ctx.Done():
				delay.Stop()
				return
			case <-delay.C:
			}
			backoff = min(backoff*2, 20*time.Second)
			continue
		}
		backoff = time.Second
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-w.wake:
		case <-connections:
		}
	}
}

func (w *Worker) reconcile(ctx context.Context) error {
	previous, applied, err := w.receipts.PurgeReceipt()
	if err != nil {
		return err
	}
	if previous.ID != "" {
		if err := w.complete(ctx, previous, applied); err != nil {
			return err
		}
	}

	operations, err := w.panel.Outstanding(ctx)
	if err != nil {
		return err
	}
	for _, op := range operations {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := w.complete(ctx, op, false); err != nil {
			return err
		}
	}
	if len(operations) > 0 {
		w.requestReconciliation()
	}
	return nil
}

func (w *Worker) complete(ctx context.Context, op domain.Operation, applied bool) error {
	if !applied {
		if err := w.apply(ctx, op); err != nil {
			if ctx.Err() != nil {
				return err
			}
			return errors.Join(err, w.panel.Acknowledge(ctx, op.ID, "failed"))
		}
	}
	if err := w.panel.Acknowledge(ctx, op.ID, "applied"); err != nil {
		return err
	}
	return w.receipts.ClearPurgeReceipt()
}
