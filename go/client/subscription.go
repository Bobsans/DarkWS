package client

import (
	"encoding/json"
	"errors"

	"github.com/Bobsans/DarkWS/go/v5/internal/payload"
)

// TypedSubscription delivers successfully decoded notifications in wire order.
// Close it when leaving the receive loop so the decoder can stop.
type TypedSubscription[T any] struct {
	C   <-chan T
	raw *Subscription
}

// Close unsubscribes and stops the decoder, discarding unconsumed values.
func (s *TypedSubscription[T]) Close() { s.raw.Close() }

// Err reports why delivery stopped. Individual decode failures go to OnError.
func (s *TypedSubscription[T]) Err() error { return s.raw.Err() }

// NotificationError identifies the action whose payload could not be decoded.
// Error omits the payload and untrusted decoder text.
type NotificationError struct {
	Action string
	Err    error
}

func (e *NotificationError) Error() string { return "darkws: cannot decode notification" }
func (e *NotificationError) Unwrap() error { return e.Err }

// Subscribe delivers typed notifications. Missing data or a type mismatch
// reports a NotificationError and skips only that message. Use c.Subscribe
// for notifications that do not carry data.
func Subscribe[T any](c *Client, action string) (*TypedSubscription[T], error) {
	raw, err := c.Subscribe(action)
	if err != nil {
		return nil, err
	}
	out := make(chan T)
	// Decode off the reader: application unmarshallers must not stall replies,
	// heartbeats or other subscriptions. The raw queue supplies the buffer.
	go func() {
		defer close(out)
		for data := range raw.C {
			select {
			case <-raw.done:
				return
			default:
			}
			value, err := decodeNotification[T](data)
			if err != nil {
				c.mu.Lock()
				if _, active := c.subscriptions[raw]; active {
					c.reportLocked(&NotificationError{Action: action, Err: err})
				}
				c.mu.Unlock()
				continue
			}
			select {
			case out <- value:
			case <-raw.done:
				return
			}
		}
	}()
	return &TypedSubscription[T]{C: out, raw: raw}, nil
}

func decodeNotification[T any](data json.RawMessage) (value T, err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("darkws: notification decoder panicked")
		}
	}()
	if data == nil {
		return value, ErrNoData
	}
	err = payload.Decode(data, &value)
	return value, err
}
