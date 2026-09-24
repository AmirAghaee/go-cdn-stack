package natspublisher

import "context"

const snapshotSubject = "cdn.snapshot"

type publisher interface {
	Publish(subject, message string) error
}

type Publisher struct {
	broker publisher
}

func New(broker publisher) *Publisher {
	return &Publisher{broker: broker}
}

func (p *Publisher) NotifyRefresh(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return p.broker.Publish(snapshotSubject, `{"event":"snapshot"}`)
}
