package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// BroadcastTargetType values are fixed by Redis Protocol 1.0.
type BroadcastTargetType int

const (
	TargetInvalid    BroadcastTargetType = -1
	TargetAll        BroadcastTargetType = 0
	TargetConnection BroadcastTargetType = 1
	TargetSession    BroadcastTargetType = 2
	TargetGroup      BroadcastTargetType = 3
	TargetGroups     BroadcastTargetType = 4
)

// BroadcastExclusion holds the optional selectors of a group union.
type BroadcastExclusion struct {
	ConnectionID string `json:"connectionId,omitempty"`
	SessionID    string `json:"sessionId,omitempty"`
}

// Type returns the wire selector. A single group with exclusions uses TargetGroups.
func (t BroadcastTarget) Type() BroadcastTargetType {
	switch {
	case t.all:
		return TargetAll
	case t.connection != "":
		return TargetConnection
	case t.session != "":
		return TargetSession
	case !t.union && t.exceptConnection == "" && t.exceptSession == "" && len(t.groups) == 1:
		return TargetGroup
	case t.groups != nil:
		return TargetGroups
	default:
		return TargetInvalid
	}
}

// ID returns the connection, session or single group ID, otherwise empty.
func (t BroadcastTarget) ID() string {
	switch t.Type() {
	case TargetConnection:
		return t.connection
	case TargetSession:
		return t.session
	case TargetGroup:
		return t.groups[0]
	default:
		return ""
	}
}

// Groups returns a copy of the group names for either group selector.
func (t BroadcastTarget) Groups() []string { return slices.Clone(t.groups) }

// Exclusions returns the group exclusions. Empty fields mean no exclusion.
func (t BroadcastTarget) Exclusions() BroadcastExclusion {
	return BroadcastExclusion{ConnectionID: t.exceptConnection, SessionID: t.exceptSession}
}

// BroadcastMessage is a Redis Protocol 1.0 notification. Use the same target
// constructors as Server.Publish. Data is nil for an omitted field. Use
// json.RawMessage("null") for explicit null. Treat Data as read-only.
type BroadcastMessage struct {
	Target BroadcastTarget
	Action string
	Data   json.RawMessage
}

// ErrInvalidBroadcast identifies malformed envelopes without embedding their contents.
var ErrInvalidBroadcast = errors.New("darkws: invalid backplane envelope")

func validName(s string) bool { return utf8.ValidString(s) && strings.TrimSpace(s) != "" }

// Validate checks routing and JSON without sending the message.
func (m BroadcastMessage) Validate() error {
	if !validName(m.Action) || !m.Target.valid() {
		return ErrInvalidBroadcast
	}
	if m.Data != nil && (!utf8.Valid(m.Data) || !json.Valid(m.Data)) {
		return ErrInvalidBroadcast
	}
	return nil
}

func (t BroadcastTarget) valid() bool {
	switch t.Type() {
	case TargetAll:
		return true
	case TargetConnection, TargetSession, TargetGroup:
		return validName(t.ID())
	case TargetGroups:
		for _, name := range t.groups {
			if !validName(name) {
				return false
			}
		}
		return utf8.ValidString(t.exceptConnection) && utf8.ValidString(t.exceptSession)
	default:
		return false
	}
}

// MarshalJSON emits the same envelope as the .NET Redis backplane.
func (m BroadcastMessage) MarshalJSON() ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return marshalBroadcast(m.Target, m.Action, m.Data)
}

// UnmarshalJSON replaces the receiver only after validating the entire envelope.
func (m *BroadcastMessage) UnmarshalJSON(wire []byte) error {
	target, action, data, err := unmarshalBroadcast(wire)
	if err != nil {
		return err
	}
	*m = BroadcastMessage{Target: target, Action: action, Data: data}
	return nil
}

// MessageBackplane transports typed messages, including delivery to the
// publisher's local subscriber. Subscribe must wait for readiness. Close the
// returned handle to stop delivery. The context governs setup only.
type MessageBackplane interface {
	Publish(context.Context, BroadcastMessage) error
	Subscribe(context.Context, func(context.Context, BroadcastMessage) error) (io.Closer, error)
}

// AsMessageBackplane exposes a byte transport, including the Go Redis adapter,
// as a typed transport using the protocol's validated JSON codec.
func AsMessageBackplane(b Backplane) MessageBackplane {
	if b == nil {
		return nil
	}
	return messageAdapter{raw: b}
}

type messageAdapter struct {
	raw     Backplane
	invalid func()
}

func (a messageAdapter) Publish(ctx context.Context, m BroadcastMessage) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	wire, err := m.MarshalJSON()
	if err != nil {
		return err
	}
	return a.raw.Publish(ctx, wire)
}

func (a messageAdapter) Subscribe(ctx context.Context, deliver func(context.Context, BroadcastMessage) error) (io.Closer, error) {
	if deliver == nil {
		return nil, errors.New("darkws: missing message listener")
	}
	return a.raw.Subscribe(ctx, func(ctx context.Context, wire []byte) error {
		var msg BroadcastMessage
		if err := msg.UnmarshalJSON(wire); err != nil {
			if a.invalid != nil {
				a.invalid()
			}
			return err
		}
		return deliver(ctx, msg)
	})
}
