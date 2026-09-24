package natsbroker

import (
	"fmt"

	"github.com/nats-io/nats.go"
)

type Broker struct {
	connection *nats.Conn
}

func New(url string) (*Broker, error) {
	connection, err := nats.Connect(url)
	if err != nil {
		return nil, fmt.Errorf("connect to NATS: %w", err)
	}
	return &Broker{connection: connection}, nil
}

func (b *Broker) Publish(subject, message string) error {
	if err := b.connection.Publish(subject, []byte(message)); err != nil {
		return fmt.Errorf("publish to NATS subject %q: %w", subject, err)
	}
	return nil
}

func (b *Broker) Subscribe(subject string, handler func(message string)) error {
	_, err := b.connection.Subscribe(subject, func(message *nats.Msg) {
		handler(string(message.Data))
	})
	if err != nil {
		return fmt.Errorf("subscribe to NATS subject %q: %w", subject, err)
	}
	return nil
}

func (b *Broker) Close() { b.connection.Close() }
